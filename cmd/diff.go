package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/devenock/specyl/pkg/analyzer"
	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/diff"
	"github.com/devenock/specyl/pkg/generator"
	"github.com/devenock/specyl/pkg/overlay"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

const maxSpecFileSize = 64 << 20

var diffCmd = &cobra.Command{
	Use:   "diff [path]",
	Short: "Show how the API changed and flag breaking changes",
	Long: `Compare the API your code describes now with an earlier version and
classify every change:

  breaking  requests that used to work fail, or responses no longer parse
  warning   the wire format still works, but generated SDKs or strict
            clients may break (renamed operationId or schema, new enum
            value in a response, removed response header)
  info      additive or loosening changes

The earlier version comes from a git ref (--base), a spec file (--old), or,
by default, the openapi.json/yaml already in your output directory. Both
sides use the same .specyl.yaml settings, and overlays are applied to each.`,
	Example: `  specyl diff --base origin/main
  specyl diff --base origin/main --format markdown > api-changes.md
  specyl diff --old v1/openapi.yaml --new v2/openapi.yaml
  specyl diff                      # code vs the docs in ./docs`,
	Args: cobra.MaximumNArgs(1),
	RunE: runDiff,
}

func init() {
	diffCmd.Flags().String("base", "", "git ref to compare against, e.g. origin/main")
	diffCmd.Flags().String("old", "", "OpenAPI file to compare against (instead of --base)")
	diffCmd.Flags().String("new", "", "OpenAPI file to compare (instead of the current code)")
	diffCmd.Flags().String("format", "text", "output format: text, markdown or json")
	diffCmd.Flags().String("fail-on", "breaking", "exit with code 3 if any change is at least this severe: breaking, warning, info or none")
	diffCmd.Flags().StringSlice("overlay", nil, "OpenAPI Overlay file to apply to both sides (replaces overlays: from the config)")
	rootCmd.AddCommand(diffCmd)
}

func runDiff(cmd *cobra.Command, args []string) error {
	projectPath := "."
	if len(args) > 0 {
		projectPath = args[0]
	}
	base, _ := cmd.Flags().GetString("base")
	oldFile, _ := cmd.Flags().GetString("old")
	newFile, _ := cmd.Flags().GetString("new")
	format, _ := cmd.Flags().GetString("format")
	failOn, _ := cmd.Flags().GetString("fail-on")

	var write func(io.Writer, []diff.Change) error
	switch format {
	case "text":
		write = diff.WriteText
	case "markdown", "md":
		write = diff.WriteMarkdown
	case "json":
		write = diff.WriteJSON
	default:
		return &exitCodeError{fmt.Errorf("unknown --format %q: use text, markdown or json", format), ExitUsageError}
	}
	threshold := diff.Severity(-1)
	if failOn != "none" {
		sev, err := diff.ParseSeverity(failOn)
		if err != nil {
			return &exitCodeError{fmt.Errorf("--fail-on: %w", err), ExitUsageError}
		}
		threshold = sev
	}
	if base != "" && oldFile != "" {
		return &exitCodeError{errors.New("use either --base or --old, not both"), ExitUsageError}
	}

	cfg, err := configFor(cmd, projectPath)
	if err != nil {
		return err
	}
	cfg.DocType = "swagger"
	cfg.Quiet = true

	var newDoc map[string]any
	if newFile != "" {
		newDoc, err = loadSpecFile(newFile)
	} else {
		newDoc, err = documentFor(cfg)
	}
	if err != nil {
		return err
	}

	var oldDoc map[string]any
	switch {
	case oldFile != "":
		oldDoc, err = loadSpecFile(oldFile)
	case base != "":
		oldDoc, err = documentAtRef(cmd, cfg, base)
	default:
		oldFile = existingSpec(cfg.Output)
		if oldFile == "" {
			return &exitCodeError{fmt.Errorf("nothing to compare against: pass --base <git ref> or --old <file> (no openapi.json or openapi.yaml in %s)", cfg.Output), ExitUsageError}
		}
		fmt.Fprintf(os.Stderr, "Comparing the code with %s\n", oldFile)
		oldDoc, err = loadSpecFile(oldFile)
	}
	if err != nil {
		return err
	}

	changes := diff.Compare(oldDoc, newDoc)
	if err := write(os.Stdout, changes); err != nil {
		return &exitCodeError{err, ExitRuntimeError}
	}
	for _, ch := range changes {
		if threshold >= 0 && ch.Severity >= threshold {
			b, w, _ := diff.Counts(changes)
			return &exitCodeError{fmt.Errorf("diff: %d breaking and %d warning change(s) (failing on %s)", b, w, failOn), ExitCheckFailed}
		}
	}
	return nil
}

// documentFor analyzes cfg.ProjectPath and returns its OpenAPI document with overlays applied.
func documentFor(cfg *config.Config) (map[string]any, error) {
	if err := cfg.Validate(); err != nil {
		return nil, &exitCodeError{fmt.Errorf("invalid configuration: %w", err), ExitUsageError}
	}
	spec, err := analyzer.NewAnalyzer(cfg).Analyze()
	if err != nil {
		return nil, &exitCodeError{fmt.Errorf("failed to analyze %s: %w", cfg.ProjectPath, err), analyzeExitCode(err)}
	}
	doc, _, err := generator.Document(spec, cfg)
	if err != nil {
		return nil, &exitCodeError{fmt.Errorf("invalid overlay: %w", err), ExitUsageError}
	}
	tree, err := generator.ToTree(doc)
	if err != nil {
		return nil, &exitCodeError{err, ExitRuntimeError}
	}
	return tree.(map[string]any), nil
}

// documentAtRef generates the document for the project as it was at ref,
// with the overlays as they were at ref.
func documentAtRef(cmd *cobra.Command, cfg *config.Config, ref string) (map[string]any, error) {
	snap, err := snapshotRef(cmd.Context(), cfg.ProjectPath, ref, cfg.Overlays)
	if err != nil {
		return nil, &exitCodeError{err, ExitUsageError}
	}
	defer snap.cleanup()
	baseCfg := *cfg
	baseCfg.ProjectPath = snap.project
	baseCfg.OutputFromFlag = true // output isn't written; skip the working-directory guard
	baseCfg.Overlays = nil
	for _, ov := range cfg.Overlays {
		if p := snap.mapPath(ov); p != "" {
			if _, err := os.Stat(p); err == nil {
				baseCfg.Overlays = append(baseCfg.Overlays, p)
			}
		}
	}
	return documentFor(&baseCfg)
}

// existingSpec returns the generated spec in dir, preferring JSON.
func existingSpec(dir string) string {
	for _, name := range []string{"openapi.json", "openapi.yaml"} {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

// loadSpecFile reads an OpenAPI 3 document in YAML or JSON.
func loadSpecFile(p string) (map[string]any, error) {
	f, err := os.Open(p) // #nosec G304 -- a spec file the user named
	if err != nil {
		return nil, &exitCodeError{err, ExitUsageError}
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSpecFileSize+1))
	if err != nil {
		return nil, &exitCodeError{err, ExitRuntimeError}
	}
	if len(data) > maxSpecFileSize {
		return nil, &exitCodeError{fmt.Errorf("%s is larger than %d MB", p, maxSpecFileSize>>20), ExitUsageError}
	}
	var v any
	if err := yaml.Unmarshal(data, &v); err != nil {
		return nil, &exitCodeError{fmt.Errorf("%s: %w", p, err), ExitUsageError}
	}
	doc, ok := overlay.Normalize(v).(map[string]any)
	if !ok {
		return nil, &exitCodeError{fmt.Errorf("%s is not an OpenAPI document", p), ExitUsageError}
	}
	version, _ := doc["openapi"].(string)
	if !strings.HasPrefix(version, "3.") {
		return nil, &exitCodeError{fmt.Errorf("%s: only OpenAPI 3.x documents can be compared (found openapi: %q)", p, version), ExitUsageError}
	}
	return doc, nil
}
