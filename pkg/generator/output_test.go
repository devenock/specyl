package generator

import (
	"errors"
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
	if err := writeFiles(dir, files, false); err != nil {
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

func TestWriteFiles_RefusesForeignFiles(t *testing.T) {
	cases := map[string]struct {
		existing map[string]string
		foreign  bool
	}{
		"project site index.html":         {map[string]string{"index.html": "<h1>Our site</h1>"}, true},
		"hand-written openapi.yaml":       {map[string]string{"openapi.yaml": "openapi: 3.1.0\n"}, true},
		"exported Postman collection":     {map[string]string{"collection.json": `{"info":{"_postman_id":"x"}}`}, true},
		"older Specyl Swagger UI page":    {map[string]string{"index.html": "<script>SwaggerUIBundle({})</script>"}, false},
		"older Specyl spec next to UI":    {map[string]string{"openapi.yaml": "old\n", "swagger-ui-bundle.js": "x"}, false},
		"older Specyl Postman collection": {map[string]string{"collection.json": `{"info":{"name":"x"}}`}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for f, content := range tc.existing {
				if err := os.WriteFile(filepath.Join(dir, f), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			files := map[string][]byte{"index.html": []byte("new"), "openapi.yaml": []byte("new"), "collection.json": []byte("new")}
			err := writeFiles(dir, files, false)
			var foreignErr *ForeignFilesError
			if got := errors.As(err, &foreignErr); got != tc.foreign {
				t.Fatalf("foreign = %v, want %v (err: %v)", got, tc.foreign, err)
			}
			if tc.foreign {
				if err := writeFiles(dir, files, true); err != nil {
					t.Fatalf("force should overwrite: %v", err)
				}
			}
		})
	}
}
