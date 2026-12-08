package generator

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
)

// A project can ship a symlink inside its output directory (e.g. docs/openapi.yaml
// -> ~/.bashrc). Generating docs must fail rather than overwrite the link target.
func TestGenerate_RefusesSymlinkEscapingOutputDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires elevated privileges on Windows")
	}
	tests := []struct {
		docType  string
		fileName string
	}{
		{"swagger", "openapi.yaml"},
		{"swagger", "openapi.json"},
		{"swagger", "index.html"},
		{"swagger", "swagger-ui-bundle.js"},
		{"postman", "collection.json"},
	}
	for _, tt := range tests {
		t.Run(tt.docType+"/"+tt.fileName, func(t *testing.T) {
			outside := filepath.Join(t.TempDir(), "victim.txt")
			if err := os.WriteFile(outside, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			out := t.TempDir()
			if err := os.Symlink(outside, filepath.Join(out, tt.fileName)); err != nil {
				t.Fatal(err)
			}

			cfg := &config.Config{Output: out, Title: "T", Version: "1", Quiet: true}
			gen, err := NewGenerator(tt.docType, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := gen.Generate(&models.APISpec{Title: "T", Version: "1"}); err == nil {
				t.Error("Generate succeeded; want an error for a symlink escaping the output directory")
			}

			got, err := os.ReadFile(outside)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != "original" {
				t.Fatalf("file outside the output directory was overwritten: %q", got)
			}
		})
	}
}

func TestDiff(t *testing.T) {
	files := map[string][]byte{"a.json": []byte("A"), "b.json": []byte("B")}
	missingDir := filepath.Join(t.TempDir(), "nope")
	if stale, err := Diff(missingDir, files); err != nil || len(stale) != 2 {
		t.Fatalf("missing dir: stale=%v err=%v, want both files", stale, err)
	}
	if _, err := os.Stat(missingDir); err == nil {
		t.Fatal("Diff created the output directory; it must not write")
	}

	dir := t.TempDir()
	if err := writeFiles(dir, files); err != nil {
		t.Fatal(err)
	}
	if stale, err := Diff(dir, files); err != nil || len(stale) != 0 {
		t.Fatalf("fresh output: stale=%v err=%v, want none", stale, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.json"), []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if stale, _ := Diff(dir, files); len(stale) != 1 || stale[0] != "b.json" {
		t.Fatalf("edited output: stale=%v, want [b.json]", stale)
	}
}
