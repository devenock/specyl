package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devenock/specyl/pkg/analyzer"
	"github.com/devenock/specyl/pkg/config"
	"github.com/spf13/viper"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func explain(t *testing.T, cfg *config.Config) string {
	t.Helper()
	cfg.DocType, cfg.Title, cfg.Version = "swagger", "T", "1"
	a := analyzer.NewAnalyzer(cfg)
	if _, err := a.Analyze(); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	var buf bytes.Buffer
	explainNoEndpoints(&buf, cfg, a)
	return buf.String()
}

func TestExplainNoEndpoints_NamesTheCause(t *testing.T) {
	gin := "package main\n\nimport \"github.com/gin-gonic/gin\"\n\nfunc main() {\n\tr := gin.New()\n\tr.GET(\"/x\", func(c *gin.Context) {})\n}\n"

	t.Run("only nested modules", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"svc/go.mod": "module svc\n", "svc/main.go": gin})
		if out := explain(t, &config.Config{ProjectPath: dir}); !strings.Contains(out, "only separate modules: svc") {
			t.Errorf("got:\n%s", out)
		}
	})
	t.Run("no Go files", func(t *testing.T) {
		if out := explain(t, &config.Config{ProjectPath: t.TempDir()}); !strings.Contains(out, "No Go files were found") {
			t.Errorf("got:\n%s", out)
		}
	})
	t.Run("all removed by tags", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"go.mod": "module m\n", "main.go": gin})
		out := explain(t, &config.Config{ProjectPath: dir, Tags: []string{"nope"}})
		if !strings.Contains(out, "removed by --tags nope") || !strings.Contains(out, "Tags in this project:") {
			t.Errorf("got:\n%s", out)
		}
	})
	t.Run("subfolder of a module", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"go.mod": "module m\n", "main.go": gin, "internal/util/util.go": "package util\n"})
		out := explain(t, &config.Config{ProjectPath: filepath.Join(dir, "internal", "util")})
		if !strings.Contains(out, "subfolder of a Go module") || !strings.Contains(out, "specyl generate "+dir) {
			t.Errorf("got:\n%s", out)
		}
	})
}

func TestEnclosingModule_KeepsRelativePathsRelative(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"go.mod": "module m\n", "a/b/x.go": "package b\n"})
	t.Chdir(filepath.Join(dir, "a"))
	if got := enclosingModule("b"); got != ".." {
		t.Errorf("enclosingModule(\"b\") = %q, want \"..\"", got)
	}
	if got := enclosingModule(dir); got != "" {
		t.Errorf("enclosingModule(module root) = %q, want empty", got)
	}
}

func TestStrictCheck_FailsWhenNothingWasFound(t *testing.T) {
	viper.Set("strict", true)
	t.Cleanup(func() { viper.Set("strict", false) })
	err := strictCheck(coverage{})
	var ec *exitCodeError
	if !errors.As(err, &ec) || ec.code != ExitCheckFailed {
		t.Fatalf("strictCheck(0 endpoints) = %v, want exit %d", err, ExitCheckFailed)
	}
}
