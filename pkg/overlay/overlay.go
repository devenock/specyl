// Package overlay applies OpenAPI Overlay documents (https://spec.openapis.org/overlay/v1.0.0)
// to a generated spec, so corrections to inferred output live in a file next
// to the code and survive every regeneration.
package overlay

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// maxOverlaySize caps how much of an overlay file is read.
const maxOverlaySize = 8 << 20

// Document is a parsed overlay file.
type Document struct {
	Overlay string `yaml:"overlay"`
	Info    struct {
		Title   string `yaml:"title"`
		Version string `yaml:"version"`
	} `yaml:"info"`
	Extends string   `yaml:"extends,omitempty"`
	Actions []Action `yaml:"actions"`

	// Path is the file the overlay was read from, for messages.
	Path string `yaml:"-"`
}

// Action is one change: Update merges a value into every node Target selects,
// Remove deletes them.
type Action struct {
	Target      string    `yaml:"target"`
	Description string    `yaml:"description,omitempty"`
	Update      yaml.Node `yaml:"update,omitempty"`
	Remove      bool      `yaml:"remove,omitempty"`
}

// Unmatched describes an action whose target selected nothing. That usually
// means the route or schema it fixed was renamed, so the fix no longer applies.
type Unmatched struct {
	File   string
	Index  int // 1-based position in the file's actions
	Target string
}

func (u Unmatched) String() string {
	return fmt.Sprintf("%s: action %d (%s) matched nothing", u.File, u.Index, u.Target)
}

// Load reads and validates an overlay file. YAML and JSON both work.
func Load(path string) (*Document, error) {
	f, err := os.Open(path) // #nosec G304 -- the path comes from the user's flags or config, checked by the caller
	if err != nil {
		return nil, fmt.Errorf("open overlay: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxOverlaySize+1))
	if err != nil {
		return nil, fmt.Errorf("read overlay %s: %w", path, err)
	}
	if len(data) > maxOverlaySize {
		return nil, fmt.Errorf("overlay %s is larger than %d MB", path, maxOverlaySize>>20)
	}
	doc, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("overlay %s: %w", path, err)
	}
	doc.Path = path
	return doc, nil
}

// Parse decodes and validates overlay content.
func Parse(data []byte) (*Document, error) {
	var doc Document
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}
	if !strings.HasPrefix(doc.Overlay, "1.") {
		return nil, fmt.Errorf(`missing or unsupported "overlay" version %q (expected 1.0.0)`, doc.Overlay)
	}
	if len(doc.Actions) == 0 {
		return nil, errors.New("no actions")
	}
	for i, a := range doc.Actions {
		if a.Target == "" {
			return nil, fmt.Errorf("action %d has no target", i+1)
		}
		if _, err := parsePath(a.Target); err != nil {
			return nil, fmt.Errorf("action %d: %w", i+1, err)
		}
		if !a.Remove && a.Update.Kind == 0 {
			return nil, fmt.Errorf("action %d (%s) has neither update nor remove", i+1, a.Target)
		}
	}
	return &doc, nil
}

// Apply runs every action of every overlay in order against doc, which must
// be a generic tree (see Normalize). It returns the new root and the actions
// that matched nothing.
func Apply(doc any, overlays []*Document) (any, []Unmatched, error) {
	root := doc
	var unmatched []Unmatched
	for _, ov := range overlays {
		for i, a := range ov.Actions {
			steps, err := parsePath(a.Target)
			if err != nil {
				return nil, nil, err
			}
			nodes := []node{{
				value:  root,
				set:    func(v any) { root = v },
				remove: func() { root = nil },
			}}
			for _, st := range steps {
				nodes = st.apply(nodes)
			}
			if len(nodes) == 0 {
				unmatched = append(unmatched, Unmatched{File: ov.Path, Index: i + 1, Target: a.Target})
				continue
			}
			if a.Remove {
				if len(steps) == 0 {
					return nil, nil, fmt.Errorf("%s: action %d can't remove the whole document", ov.Path, i+1)
				}
				for _, n := range nodes {
					n.remove()
				}
				root = compact(root)
				continue
			}
			var update any
			if err := a.Update.Decode(&update); err != nil {
				return nil, nil, fmt.Errorf("%s: action %d: %w", ov.Path, i+1, err)
			}
			update = Normalize(update)
			for _, n := range nodes {
				switch target := n.value.(type) {
				case map[string]any:
					src, ok := update.(map[string]any)
					if !ok {
						return nil, nil, fmt.Errorf("%s: action %d: %s is an object, so update must be an object too", ov.Path, i+1, a.Target)
					}
					merge(target, src)
				case []any:
					n.set(append(target, clone(update)))
				default:
					n.set(clone(update))
				}
			}
		}
	}
	return root, unmatched, nil
}

// merge copies src into dst: nested objects merge, everything else replaces.
func merge(dst, src map[string]any) {
	for k, v := range src {
		if sv, ok := v.(map[string]any); ok {
			if dv, ok := dst[k].(map[string]any); ok {
				merge(dv, sv)
				continue
			}
		}
		dst[k] = clone(v)
	}
}

func clone(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = clone(e)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = clone(e)
		}
		return out
	}
	return v
}

// compact drops array elements marked as removed.
func compact(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			t[k] = compact(e)
		}
		return t
	case []any:
		out := t[:0]
		for _, e := range t {
			if _, gone := e.(removed); !gone {
				out = append(out, compact(e))
			}
		}
		return out
	}
	return v
}

// Normalize converts decoded YAML or JSON into the tree Apply works on:
// map[string]any, []any, string, bool, nil, int64 and float64.
func Normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = Normalize(e)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[fmt.Sprint(k)] = Normalize(e)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = Normalize(e)
		}
		return out
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		f, _ := t.Float64()
		return f
	case int:
		return int64(t)
	case int32:
		return int64(t)
	case uint64:
		if t <= 1<<63-1 {
			return int64(t)
		}
		return float64(t)
	case float32:
		return float64(t)
	}
	return v
}
