package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/devenock/specyl/internal/projectfs"
)

// Config represent application configuration
type Config struct {
	ProjectPath       string
	Output            string
	DocType           string
	Framework         string
	Exclude           []string
	BasePath          string
	Title             string
	Version           string
	Description       string
	Servers           []ServerConfig
	Verbose           bool
	Quiet             bool
	WriteAnnotations  bool
	OutputFromFlag    bool
	SkipBuildCheck    bool
	RequiredByDefault bool
	AuthMiddleware    []string
	Tags              []string
}

// ServerConfig represent a server configuration
type ServerConfig struct {
	URL         string `yaml:"url"`
	Description string `yaml:"description"`
}

func detectProjectName(projectPath string) string {
	data, err := projectfs.ReadFile(projectPath, "go.mod")
	if err != nil {
		return "API Documentation"
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "module ") {
			continue
		}
		mod := strings.TrimSpace(strings.TrimPrefix(line, "module "))
		if idx := strings.LastIndex(mod, "/"); idx >= 0 {
			mod = mod[idx+1:]
		}
		mod = strings.ReplaceAll(mod, "-", " ")
		mod = strings.ReplaceAll(mod, "_", " ")
		words := strings.Fields(mod)
		for i, w := range words {
			if len(w) > 0 {
				words[i] = strings.ToUpper(w[:1]) + strings.ToLower(w[1:])
			}
		}
		if result := strings.Join(words, " "); result != "" {
			return result
		}
	}
	return "API Documentation"
}

func (c *Config) Validate() error {
	// check if project path exists
	if _, err := os.Stat(c.ProjectPath); os.IsNotExist(err) {
		return errors.New("project path does not exist: " + c.ProjectPath + " (check the path or run from the project root)")
	}

	// validate documentation type
	validTypes := map[string]bool{
		"swagger": true,
		"postman": true,
	}

	if !validTypes[c.DocType] {
		return errors.New("invalid documentation type \"" + c.DocType + "\": use swagger or postman (set --type or run with interactive mode)")
	}

	// set defaults
	if c.Output == "" {
		c.Output = "./docs"
	}

	if !c.OutputFromFlag {
		if err := checkOutputWithinWorkingDir(c.Output); err != nil {
			return err
		}
	}

	if c.Title == "" {
		c.Title = detectProjectName(c.ProjectPath)
	}

	if c.Version == "" {
		c.Version = "1.0.0"
	}

	if len(c.Exclude) == 0 {
		c.Exclude = []string{"vendor", "node_modules", ".git", "test", "tests"}
	}
	return nil
}

func checkOutputWithinWorkingDir(output string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	if cwd, err = filepath.EvalSymlinks(cwd); err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	absOutput, err := filepath.Abs(output)
	if err != nil {
		return fmt.Errorf("resolve output path %q: %w", output, err)
	}
	// Resolve symlinks too: a lexically in-tree path like ./docs can still point
	// anywhere if docs is a symlink shipped by the project being scanned.
	if absOutput, err = evalExistingSymlinks(absOutput); err != nil {
		return fmt.Errorf("resolve output path %q: %w", output, err)
	}
	rel, err := filepath.Rel(cwd, absOutput)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf(
			"output directory %q resolves outside the current directory (%s) — "+
				"this came from a config file, env var, or the default, not something typed on the command line. "+
				"Pass --output explicitly to confirm this is intentional",
			output, cwd,
		)
	}
	return nil
}

// evalExistingSymlinks resolves symlinks in the longest existing prefix of the
// absolute path p and re-appends the part that doesn't exist yet.
func evalExistingSymlinks(p string) (string, error) {
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(append([]string{resolved}, missing...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", err
		}
		missing = append([]string{filepath.Base(p)}, missing...)
		p = parent
	}
}

// ShouldExclude checks if a path should be excluded
func (c *Config) ShouldExclude(path string) bool {
	for _, exclude := range c.Exclude {
		if path == exclude {
			return true
		}
	}
	return false
}
