package generator

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/devenock/specyl/pkg/analyzer"
	"github.com/devenock/specyl/pkg/config"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/golden from the current output")

// TestGolden_Examples runs the full pipeline over every project in examples/ and compares the
// output with testdata/golden. These examples reproduce the registration, binding and response
// patterns of real-world APIs, so any change in what specyl infers shows up as a reviewable diff.
// Run `go test ./pkg/generator -run Golden -update` after an intended change.
func TestGolden_Examples(t *testing.T) {
	examples, err := filepath.Glob(filepath.Join("..", "..", "examples", "*", "go.mod"))
	if err != nil || len(examples) == 0 {
		t.Fatalf("no example projects found (err=%v)", err)
	}
	for _, mod := range examples {
		projectPath := filepath.Dir(mod)
		name := filepath.Base(projectPath)
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{ProjectPath: projectPath, Title: name, Version: "1.0.0", Quiet: true}
			spec, err := analyzer.NewAnalyzer(cfg).Analyze()
			if err != nil {
				t.Fatalf("Analyze: %v", err)
			}
			if len(spec.Endpoints) == 0 {
				t.Fatal("no endpoints found")
			}

			swagger, err := NewSwaggerGenerator(cfg).Render(spec)
			if err != nil {
				t.Fatalf("render swagger: %v", err)
			}
			postman, err := NewPostmanGenerator(cfg).Render(spec)
			if err != nil {
				t.Fatalf("render postman: %v", err)
			}

			jsonPath := filepath.Join(t.TempDir(), "openapi.json")
			if err := os.WriteFile(jsonPath, swagger["openapi.json"], 0o600); err != nil {
				t.Fatal(err)
			}
			validateOpenAPI(t, jsonPath)

			compareGolden(t, filepath.Join("testdata", "golden", name, "openapi.yaml"), swagger["openapi.yaml"])
			compareGolden(t, filepath.Join("testdata", "golden", name, "collection.json"), postman["collection.json"])
		})
	}
}

func compareGolden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden file (run with -update to create it): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the current output; inspect with `go test ./pkg/generator -run Golden -update && git diff %s`", path, path)
	}
}
