package generator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"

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

// NewGenerator creates a new generator based on the documentation type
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

// writeFiles writes rendered files into dir through an os.Root.
func writeFiles(dir string, files map[string][]byte) error {
	root, err := openOutputRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range sortedNames(files) {
		if err := root.WriteFile(name, files[name], 0644); err != nil {
			return fmt.Errorf("failed to write %s: %w", name, err)
		}
	}
	return nil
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
	return stale, nil
}
