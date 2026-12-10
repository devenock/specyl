package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRunInit_CreatesConfigWithDetectedFramework(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	goMod := "module testapi\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.9.1\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := runInit(initCmd, nil); err != nil {
		t.Fatalf("runInit: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, ".specyl.yaml"))
	if err != nil {
		t.Fatalf("expected .specyl.yaml to be created: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, `framework: "gin"`) {
		t.Errorf("expected detected framework \"gin\" in config, got:\n%s", content)
	}
	if !strings.Contains(content, "output: ./docs") {
		t.Errorf("expected default output dir in config, got:\n%s", content)
	}
}

func TestRunInit_DoesNotOverwriteExisting(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	configPath := filepath.Join(dir, ".specyl.yaml")
	sentinel := "# hand-edited, do not touch\n"
	if err := os.WriteFile(configPath, []byte(sentinel), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := runInit(initCmd, nil); err != nil {
		t.Fatalf("runInit: %v", err)
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != sentinel {
		t.Errorf("expected existing config to be left untouched, got:\n%s", string(data))
	}
}

func TestRunInit_NoFrameworkDetected(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	goMod := "module testapi\n\ngo 1.24\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := runInit(initCmd, nil); err != nil {
		t.Fatalf("runInit: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, ".specyl.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `framework: ""`) {
		t.Errorf("expected empty framework when none detected, got:\n%s", string(data))
	}
}

func TestRunInit_DoesNotFollowDanglingSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires elevated privileges on Windows")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	target := filepath.Join(t.TempDir(), "created-outside")
	if err := os.Symlink(target, filepath.Join(dir, ".specyl.yaml")); err != nil {
		t.Fatal(err)
	}

	if err := runInit(initCmd, nil); err != nil {
		t.Fatalf("runInit: %v", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("runInit followed the .specyl.yaml symlink and created %s", target)
	}
}

func TestRunInit_WritesIntoGivenPath(t *testing.T) {
	cwd := t.TempDir()
	project := t.TempDir()
	t.Chdir(cwd)
	if err := os.WriteFile(filepath.Join(project, "go.mod"), []byte("module x\n\ngo 1.24\n\nrequire github.com/go-chi/chi/v5 v5.2.2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runInit(initCmd, []string{project}); err != nil {
		t.Fatalf("runInit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ".specyl.yaml")); err != nil {
		t.Errorf("config was not written into the given path: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cwd, ".specyl.yaml")); err == nil {
		t.Error("config was written into the current directory instead of the given path")
	}
}

// An active servers entry would override the port detected from the code.
func TestRunInit_TemplateIsValidYAMLWithoutServers(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := runInit(initCmd, nil); err != nil {
		t.Fatalf("runInit: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".specyl.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]interface{}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("template is not valid YAML: %v", err)
	}
	if _, ok := cfg["servers"]; ok {
		t.Error("template sets servers; it should leave them commented out")
	}
	if cfg["type"] != "swagger" || cfg["output"] != "./docs" {
		t.Errorf("unexpected defaults: %v", cfg)
	}
}
