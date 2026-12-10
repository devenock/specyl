package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/devenock/specyl/pkg/analyzer"
	"github.com/spf13/cobra"
)

var initCmd = &cobra.Command{
	Use:   "init [path]",
	Short: "Create a .specyl.yaml config file",
	Long: `Create a commented .specyl.yaml in the given project directory (default: the
current directory), with the framework filled in from go.mod. An existing
file is never overwritten.`,
	Args:         cobra.MaximumNArgs(1),
	RunE:         runInit,
	Example:      "  specyl init\n  specyl init ./services/billing",
	SilenceUsage: true,
}

func init() {
	rootCmd.AddCommand(initCmd)
}

func runInit(cmd *cobra.Command, args []string) error {
	projectPath := "."
	if len(args) > 0 {
		projectPath = args[0]
	}
	if info, err := os.Stat(projectPath); err != nil || !info.IsDir() {
		return &exitCodeError{fmt.Errorf("%s is not a directory", projectPath), ExitUsageError}
	}
	configPath := filepath.Join(projectPath, ".specyl.yaml")

	detectedFrameworks := analyzer.DetectFrameworks(projectPath)
	detectedFramework := ""
	if len(detectedFrameworks) == 1 {
		detectedFramework = detectedFrameworks[0]
	}
	frameworkLine := `framework: ""`
	if detectedFramework != "" {
		frameworkLine = fmt.Sprintf(`framework: %q`, detectedFramework)
	}

	defaultConfig := `# Specyl configuration. Flags and SPECYL_* environment variables override
# these values. Full reference:
# https://github.com/devenock/specyl/blob/main/docs/CONFIGURATION.md

# swagger or postman
type: swagger

output: ./docs

# gin, echo, fiber, gorilla or chi. Leave empty to detect it from go.mod.
` + frameworkLine + `

# Leave title empty to use the go.mod module name.
title: ""
version: "1.0.0"
description: ""

# Prefix added to every path, e.g. /api/v1
base_path: ""

# Directories to skip: a name matches anywhere, a path such as internal/legacy
# matches from the project root. Setting this replaces the defaults below.
exclude:
  - vendor
  - node_modules
  - .git
  - test
  - tests

# Without servers, the spec points at localhost on the port your code listens on.
# servers:
#   - url: https://api.example.com
#     description: Production

# Exact middleware names that mark a route as authenticated, replacing the
# built-in check for names containing "auth", "jwt" or "apikey".
# auth_middleware:
#   - requireSession
`

	// O_EXCL makes the existence check and the create one atomic step, and refuses to
	// follow a pre-existing (even dangling) symlink at configPath.
	//
	// 0644 is intentional: .specyl.yaml is a project file meant to be committed and read by
	// teammates, editors and CI, and it holds no secrets (credentials never go in it).
	f, err := os.OpenFile(configPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644) // #nosec G302 -- shared, secret-free project config; see above
	if errors.Is(err, fs.ErrExist) {
		fmt.Printf("Configuration file already exists at %s\n", configPath)
		return nil
	}
	if err != nil {
		return &exitCodeError{fmt.Errorf("failed to create config file: %w", err), ExitRuntimeError}
	}
	_, err = f.WriteString(defaultConfig)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return &exitCodeError{fmt.Errorf("failed to write config file: %w", err), ExitRuntimeError}
	}

	fmt.Printf("✅ Configuration file created: %s\n", configPath)
	if detectedFramework != "" {
		fmt.Printf("   Detected framework: %s (from go.mod)\n", detectedFramework)
	} else if len(detectedFrameworks) > 1 {
		fmt.Printf("   ⚠️  Multiple frameworks detected in go.mod (%s) — set \"framework\" in %s explicitly.\n",
			strings.Join(detectedFrameworks, ", "), configPath)
	}
	if projectPath == "." {
		fmt.Println("Edit it if needed, then run: specyl generate")
	} else {
		fmt.Printf("Edit it if needed, then run: specyl generate %s\n", projectPath)
	}
	return nil
}
