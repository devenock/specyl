package generator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"

	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
)

// Generator defines the interface for documentation generators.
type Generator interface {
	// Render produces every output file in memory, keyed by name relative to the output directory.
	Render(spec *models.APISpec) (map[string][]byte, error)
	// Generate renders and writes the files to the configured output directory.
	Generate(spec *models.APISpec) error
}

// NewGenerator returns the generator for cfg.DocType.
func NewGenerator(docType string, cfg *config.Config) (Generator, error) {
	switch docType {
	case "swagger":
		return NewSwaggerGenerator(cfg), nil
	case "postman":
		return NewPostmanGenerator(cfg), nil
	default:
		return nil, fmt.Errorf("unsupported documentation type: %s", docType)
	}
}

// openOutputRoot creates dir if needed and opens it as an os.Root. Every generated
// file is written through the root, so a symlink already sitting in the output
// directory (e.g. a cloned repo shipping docs/openapi.yaml -> ~/.bashrc) can't
// redirect a write to a file outside it.
func openOutputRoot(dir string) (*os.Root, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create output directory: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to open output directory: %w", err)
	}
	return root, nil
}

// marshalJSON encodes v as indented JSON with a trailing newline.
func marshalJSON(v interface{}) ([]byte, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func sortedNames(files map[string][]byte) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ForeignFilesError reports existing files in the output directory that don't
// look like earlier Specyl output, so overwriting them could lose someone's work.
type ForeignFilesError struct {
	Dir   string
	Files []string
}

func (e *ForeignFilesError) Error() string {
	return fmt.Sprintf("%s already contains %s, which Specyl didn't generate. "+
		"Choose another directory with -o, or pass --force to overwrite", e.Dir, strings.Join(e.Files, ", "))
}

// writeFiles writes rendered files into dir through an os.Root. Unless force
// is set, it refuses to replace files that weren't written by Specyl.
func writeFiles(dir string, files map[string][]byte, force bool) error {
	root, err := openOutputRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if !force {
		if foreign := foreignFiles(root, files); len(foreign) > 0 {
			return &ForeignFilesError{Dir: dir, Files: foreign}
		}
	}
	for _, name := range sortedNames(files) {
		if err := root.WriteFile(name, files[name], 0644); err != nil {
			return fmt.Errorf("failed to write %s: %w", name, err)
		}
	}
	for _, name := range obsoleteFiles(root, files) {
		if err := root.Remove(name); err != nil {
			return fmt.Errorf("failed to remove %s: %w", name, err)
		}
	}
	return nil
}

// foreignFiles lists the files that would be replaced but don't look like
// Specyl output. Specyl output from any version passes: a Swagger UI index.html,
// a spec next to the Swagger UI bundle, or a collection without the
// _postman_id that Postman adds on export.
func foreignFiles(root *os.Root, files map[string][]byte) []string {
	_, err := root.Stat("swagger-ui-bundle.js")
	hasBundle := err == nil
	var foreign []string
	for _, name := range sortedNames(files) {
		onDisk, err := root.ReadFile(name)
		if err != nil || bytes.Equal(onDisk, files[name]) {
			continue
		}
		ours := true
		switch name {
		case "index.html":
			ours = bytes.Contains(onDisk, []byte("SwaggerUIBundle"))
		case "openapi.yaml", "openapi.json":
			ours = hasBundle
		case "collection.json":
			ours = !bytes.Contains(onDisk, []byte(`"_postman_id"`))
		}
		if !ours {
			foreign = append(foreign, name)
		}
	}
	return foreign
}

// Diff lists the rendered files that are missing from dir or differ from what is on disk.
// It never writes; a missing output directory means every file is out of date.
func Diff(dir string, files map[string][]byte) ([]string, error) {
	var stale []string
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return sortedNames(files), nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to open output directory: %w", err)
	}
	defer root.Close()
	for _, name := range sortedNames(files) {
		onDisk, err := root.ReadFile(name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("failed to read %s: %w", name, err)
		}
		if err != nil || !bytes.Equal(onDisk, files[name]) {
			stale = append(stale, name)
		}
	}
	stale = append(stale, obsoleteFiles(root, files)...)
	sort.Strings(stale)
	return stale, nil
}

// obsoleteFiles lists files an earlier Swagger render wrote that this one
// doesn't (the OAuth2 redirect page once its flow is gone). Only exact copies
// of what Specyl writes count, so a file the user put there is never touched.
func obsoleteFiles(root *os.Root, files map[string][]byte) []string {
	if _, swagger := files["index.html"]; !swagger {
		return nil
	}
	var out []string
	for _, name := range oauthRedirectFiles {
		if _, written := files[name]; written {
			continue
		}
		onDisk, err := root.ReadFile(name)
		if err != nil {
			continue
		}
		if ours, _ := fs.ReadFile(swaggerUIAssets, swaggerUIAssetsDir+"/"+name); bytes.Equal(onDisk, ours) {
			out = append(out, name)
		}
	}
	return out
}
