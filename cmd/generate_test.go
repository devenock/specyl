package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devenock/specyl/pkg/config"
)

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	fn()
	_ = w.Close()
	os.Stdout = old

	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func ginFixtureProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module testapi\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.9.1\n",
		"main.go": `package main

import "github.com/gin-gonic/gin"

func main() {
	r := gin.Default()
	r.GET("/ping", pingHandler)
	r.Run()
}

func pingHandler(c *gin.Context) {
	c.JSON(200, gin.H{"message": "pong"})
}
`,
	}
	for rel, content := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPrintShowConfig(t *testing.T) {
	cfg := &config.Config{
		ProjectPath:      "/tmp/proj",
		Output:           "./docs",
		DocType:          "swagger",
		Framework:        "gin",
		Title:            "My API",
		Version:          "1.2.3",
		Servers:          []config.ServerConfig{{URL: "http://localhost:8080", Description: "dev"}},
		Tags:             []string{"users"},
		AuthMiddleware:   []string{"requireSession"},
		WriteAnnotations: true,
	}

	out := captureStdout(t, func() { printShowConfig(cfg) })

	for _, want := range []string{
		`project_path: "/tmp/proj"`,
		`type: "swagger"`,
		`framework: "gin"`,
		`title: "My API"`,
		`version: "1.2.3"`,
		"servers: 1",
		`url="http://localhost:8080"`,
		"tags: [users]",
		"auth_middleware: [requireSession]",
		"write_annotations: true",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("printShowConfig output missing %q; got:\n%s", want, out)
		}
	}
}

func TestRunDryRun_ReportsEndpointsWithoutWriting(t *testing.T) {
	dir := ginFixtureProject(t)
	outDir := filepath.Join(t.TempDir(), "docs")

	cfg := &config.Config{
		ProjectPath: dir,
		Output:      outDir,
		DocType:     "swagger",
		Title:       "Test API",
		Version:     "1.0.0",
	}

	out := captureStdout(t, func() {
		if err := runDryRun(cfg, false); err != nil {
			t.Fatalf("runDryRun: %v", err)
		}
	})

	if !strings.Contains(out, "GET /ping") {
		t.Errorf("expected dry-run output to list GET /ping; got:\n%s", out)
	}
	if _, err := os.Stat(outDir); !os.IsNotExist(err) {
		t.Errorf("dry-run must not create the output directory; stat err=%v", err)
	}
}

func TestRunGenerate_NoTypeNonInteractiveStdin_FailsFastWithClearError(t *testing.T) {
	dir := ginFixtureProject(t)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	oldStdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = oldStdin; _ = r.Close() }()

	rootCmd.SetArgs([]string{"generate", dir, "-o", t.TempDir()})
	err = rootCmd.ExecuteContext(context.Background())
	if err == nil {
		t.Fatal("expected an error when stdin is not a terminal and no --type/--no-interactive was given")
	}
	if !strings.Contains(err.Error(), "not an interactive terminal") {
		t.Errorf("error = %v, want a message about stdin not being an interactive terminal", err)
	}
}

func TestRunGenerate_SwaggerNoInteractive(t *testing.T) {
	dir := ginFixtureProject(t)
	outDir := t.TempDir()

	rootCmd.SetArgs([]string{
		"generate", dir,
		"--no-interactive",
		"--type", "swagger",
		"-o", outDir,
		"--quiet",
		"--skip-build-check",
	})
	if err := rootCmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("generate: %v", err)
	}

	for _, name := range []string{"openapi.json", "openapi.yaml", "index.html"} {
		if _, err := os.Stat(filepath.Join(outDir, name)); err != nil {
			t.Errorf("expected %s to be generated: %v", name, err)
		}
	}
}

func TestRunGenerate_ServeFalseReturnsWithoutBlocking(t *testing.T) {
	dir := ginFixtureProject(t)
	outDir := t.TempDir()

	rootCmd.SetArgs([]string{
		"generate", dir,
		"--no-interactive",
		"--type", "swagger",
		"-o", outDir,
		"--skip-build-check",
		"--serve=false",
	})
	done := make(chan error, 1)
	go func() { done <- rootCmd.ExecuteContext(context.Background()) }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("generate: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("generate did not return within 5s - --serve=false is not skipping runServeDocs")
	}
}

func TestListenForPreview_PrefersDetectedPort(t *testing.T) {
	ln, port, err := listenForPreview("18080")
	if err != nil {
		t.Fatalf("listenForPreview: %v", err)
	}
	defer ln.Close()
	if port != "18080" {
		t.Errorf("port = %q, want 18080 (the preferred port was free, should have been used)", port)
	}
}

func TestListenForPreview_FallsBackWhenPreferredPortIsTaken(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:18081")
	if err != nil {
		t.Fatalf("failed to occupy test port: %v", err)
	}
	defer occupied.Close()

	ln, port, err := listenForPreview("18081")
	if err != nil {
		t.Fatalf("listenForPreview: %v", err)
	}
	defer ln.Close()
	if port != "8765" {
		t.Errorf("port = %q, want 8765 (preferred port 18081 was occupied)", port)
	}
}

func TestListenForPreview_NoPreferredPortUsesFallback(t *testing.T) {
	ln, port, err := listenForPreview("")
	if err != nil {
		t.Fatalf("listenForPreview: %v", err)
	}
	defer ln.Close()
	if port != "8765" {
		t.Errorf("port = %q, want 8765", port)
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost:8765":        true,
		"127.0.0.1:8765":        true,
		"localhost":             true,
		"evil.example.com:8765": false,
		"evil.example.com":      false,
		"localhost.evil.com":    false,
		"":                      false,
	} {
		if got := isLoopbackHost(host); got != want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestRunGenerate_CheckDetectsDrift(t *testing.T) {
	dir := ginFixtureProject(t)
	outDir := t.TempDir()
	t.Cleanup(func() { _ = generateCmd.Flags().Set("check", "false") })

	run := func(extra ...string) error {
		args := append([]string{"generate", dir, "--no-interactive", "--type", "postman", "-o", outDir, "--quiet", "--skip-build-check"}, extra...)
		rootCmd.SetArgs(args)
		return rootCmd.ExecuteContext(context.Background())
	}
	exitCode := func(err error) int {
		var ec *exitCodeError
		if errors.As(err, &ec) {
			return ec.code
		}
		return -1
	}

	if err := run("--check"); exitCode(err) != ExitCheckFailed {
		t.Fatalf("--check before generating: err = %v, want exit code %d", err, ExitCheckFailed)
	}
	if _, err := os.Stat(filepath.Join(outDir, "collection.json")); err == nil {
		t.Fatal("--check wrote files; it must be read-only")
	}
	if err := run("--check=false"); err != nil {
		t.Fatalf("generate: %v", err)
	}
	if err := run("--check"); err != nil {
		t.Fatalf("--check right after generating: %v, want up to date", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "collection.json"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run("--check"); exitCode(err) != ExitCheckFailed {
		t.Fatalf("--check after a manual edit: err = %v, want exit code %d", err, ExitCheckFailed)
	}
}

// -y with no type anywhere (pre-commit hooks, the GitHub Action) writes OpenAPI.
func TestRunGenerate_NoInteractiveWithoutTypeDefaultsToSwagger(t *testing.T) {
	dir := ginFixtureProject(t)
	outDir := t.TempDir()
	rootCmd.SetArgs([]string{"generate", dir, "-y", "--type=", "-o", outDir, "--quiet", "--skip-build-check"})
	if err := rootCmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("generate: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "openapi.json")); err != nil {
		t.Errorf("expected openapi.json: %v", err)
	}
}
