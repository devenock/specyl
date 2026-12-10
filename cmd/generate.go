package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/devenock/specyl/internal/annotations"
	"github.com/devenock/specyl/internal/prompt"
	"github.com/devenock/specyl/pkg/analyzer"
	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/generator"
	"github.com/devenock/specyl/pkg/models"
	"github.com/manifoldco/promptui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var generateCmd = &cobra.Command{
	Use:   "generate [path]",
	Short: "Generate API documentation",
	Long:  `Scan a codebase and generate API documentation in the format of your choice. Use --no-interactive (or set --type) for CI/scripts.`,
	Args:  cobra.MaximumNArgs(1),
	RunE:  runGenerate,
	Example: `  specyl generate
  specyl generate .
  specyl generate --type swagger -o ./docs
  specyl generate --no-interactive --type postman --title "My API"
  specyl generate -y --type swagger --check     # CI: fail if committed docs are out of date
  specyl generate -y --type swagger --strict    # CI: fail if any endpoint is only partly documented`,
	SilenceUsage: true,
}

func init() {
	generateCmd.Flags().StringP("output", "o", "./docs", "output directory for generated documentation")
	generateCmd.Flags().StringP("type", "t", "", "documentation type (swagger|postman)")
	generateCmd.Flags().StringP("framework", "f", "", "backend framework (gin|echo|fiber|gorilla|chi)")
	generateCmd.Flags().Bool("interactive", true, "use interactive mode when type is not set")
	generateCmd.Flags().BoolP("no-interactive", "y", false, "disable interactive mode (use config/flags only; good for CI)")
	generateCmd.Flags().StringSlice("exclude", []string{}, "directories to exclude from scanning")
	generateCmd.Flags().StringSlice("tags", []string{}, "filter endpoints by tag: plain name to include, !name to exclude (comma-separated)")
	generateCmd.Flags().String("base-path", "", "base path for API endpoints")
	generateCmd.Flags().String("title", "", "API title (default: project name from go.mod)")
	generateCmd.Flags().String("version", "1.0.0", "API version")
	generateCmd.Flags().String("description", "", "API description")
	generateCmd.Flags().Bool("dry-run", false, "analyze and show what would be generated without writing files")
	generateCmd.Flags().Bool("show-config", false, "print effective config (file + env + flags) and exit")
	generateCmd.Flags().Bool("serve", true, "after generating (swagger only, interactive terminals only), serve docs locally and open them in your browser; pass --serve=false to skip")
	generateCmd.Flags().Bool("write-annotations", false, "one-way migration to swag: write swag-style comment blocks above handler functions (same-file handlers only; Specyl itself never reads them)")
	generateCmd.Flags().Bool("skip-build-check", false, "skip the 'go vet ./...' pre-flight check against the target project")
	generateCmd.Flags().Bool("force", false, "overwrite files in --output even if Specyl didn't create them")
	generateCmd.Flags().Bool("check", false, "don't write anything; exit with code 3 if the files in --output are missing or out of date")
	generateCmd.Flags().String("openapi-version", "", "OpenAPI version to write: 3.0 (default) or 3.1")
	generateCmd.Flags().StringSlice("overlay", nil, "OpenAPI Overlay file to apply to the output (repeatable; replaces overlays: from the config)")
	generateCmd.Flags().Bool("strict", false, "exit with code 3 if any endpoint's handler or success response could not be inferred, or an overlay action, schema_names or security_schemes entry matches nothing")
	generateCmd.Flags().Bool("source-locations", false, "add x-specyl-source (route and handler file:line) to every operation, so reviewers can see what each was inferred from")
	generateCmd.Flags().Bool("required-by-default", false, "mark every struct field required unless it has json:\",omitempty\" (default: only binding/validate:\"required\" tags count)")

	_ = viper.BindPFlag("output", generateCmd.Flags().Lookup("output"))
	_ = viper.BindPFlag("type", generateCmd.Flags().Lookup("type"))
	_ = viper.BindPFlag("framework", generateCmd.Flags().Lookup("framework"))
	_ = viper.BindPFlag("interactive", generateCmd.Flags().Lookup("interactive"))
	_ = viper.BindPFlag("no-interactive", generateCmd.Flags().Lookup("no-interactive"))
	_ = viper.BindPFlag("exclude", generateCmd.Flags().Lookup("exclude"))
	_ = viper.BindPFlag("tags", generateCmd.Flags().Lookup("tags"))
	_ = viper.BindPFlag("base_path", generateCmd.Flags().Lookup("base-path"))
	_ = viper.BindPFlag("title", generateCmd.Flags().Lookup("title"))
	_ = viper.BindPFlag("version", generateCmd.Flags().Lookup("version"))
	_ = viper.BindPFlag("description", generateCmd.Flags().Lookup("description"))
	_ = viper.BindPFlag("dry-run", generateCmd.Flags().Lookup("dry-run"))
	_ = viper.BindPFlag("show-config", generateCmd.Flags().Lookup("show-config"))
	_ = viper.BindPFlag("serve", generateCmd.Flags().Lookup("serve"))
	_ = viper.BindPFlag("write-annotations", generateCmd.Flags().Lookup("write-annotations"))
	_ = viper.BindPFlag("skip-build-check", generateCmd.Flags().Lookup("skip-build-check"))
	_ = viper.BindPFlag("required_by_default", generateCmd.Flags().Lookup("required-by-default"))
	_ = viper.BindPFlag("source_locations", generateCmd.Flags().Lookup("source-locations"))
	_ = viper.BindPFlag("check", generateCmd.Flags().Lookup("check"))
	_ = viper.BindPFlag("strict", generateCmd.Flags().Lookup("strict"))
	_ = viper.BindPFlag("openapi_version", generateCmd.Flags().Lookup("openapi-version"))

	rootCmd.AddCommand(generateCmd)
}

func runGenerate(cmd *cobra.Command, args []string) error {
	projectPath := "."
	if len(args) > 0 {
		projectPath = args[0]
	}
	if root, ok := strings.CutSuffix(filepath.ToSlash(projectPath), "..."); ok {
		return runGenerateAll(cmd, strings.TrimSuffix(root, "/"))
	}
	cfg, err := configFor(cmd, projectPath)
	if err != nil {
		return err
	}
	cfg.WriteAnnotations = viper.GetBool("write-annotations")
	cfg.SkipBuildCheck = viper.GetBool("skip-build-check")
	cfg.Force = mustBool(cmd, "force")

	if viper.GetBool("show-config") {
		printShowConfig(cfg)
		return nil
	}

	quiet := viper.GetBool("quiet")
	useInteractive := viper.GetBool("interactive") && !viper.GetBool("no-interactive") && cfg.DocType == ""
	if useInteractive && !isInteractiveTerminal(os.Stdin) {
		return &exitCodeError{
			errors.New("no --type given and stdin is not an interactive terminal — pass --type (swagger|postman) and --no-interactive, e.g. in CI/scripts (see -h)"),
			ExitUsageError,
		}
	}
	if useInteractive {
		if cfgFile == "" && viper.ConfigFileUsed() == "" {
			if !quiet {
				fmt.Fprintln(os.Stderr, "Tip: run 'specyl init' to create .specyl.yaml with defaults.")
			}
		}
		if cfg.Title == "" {
			cfg.Title = config.DetectProjectName(cfg.ProjectPath)
		}
		if err := prompt.GetUserPreferences(cfg); err != nil {
			if errors.Is(err, promptui.ErrInterrupt) || errors.Is(err, promptui.ErrEOF) {
				return errInterrupted
			}
			return &exitCodeError{fmt.Errorf("failed to get user preferences: %w", err), ExitUsageError}
		}
	}
	if cfg.DocType == "" {
		// Non-interactive with nothing configured: OpenAPI is the useful default.
		cfg.DocType = "swagger"
	}

	if err := cfg.Validate(); err != nil {
		return &exitCodeError{fmt.Errorf("invalid configuration: %w", err), ExitUsageError}
	}

	if !cfg.SkipBuildCheck {
		runBuildCheck(cfg, quiet)
	}

	if viper.GetBool("dry-run") {
		return runDryRun(cfg, quiet)
	}

	if !quiet {
		if cfg.Verbose {
			fmt.Println("🔍 Starting API documentation generation...")
			fmt.Printf("   Project Path: %s\n", cfg.ProjectPath)
			fmt.Printf("   Output: %s\n", cfg.Output)
			fmt.Printf("   Type: %s\n", cfg.DocType)
			fmt.Printf("   Framework: %s\n", cfg.Framework)
		}

		fmt.Println("📊 Analyzing codebase...")
	}
	apiAnalyzer := analyzer.NewAnalyzer(cfg)
	apiSpec, err := apiAnalyzer.Analyze()
	if err != nil {
		return &exitCodeError{fmt.Errorf("failed to analyze codebase: %w", err), analyzeExitCode(err)}
	}

	if len(apiSpec.Endpoints) == 0 && !quiet {
		explainNoEndpoints(os.Stderr, cfg, apiAnalyzer)
	} else if r := apiAnalyzer.UnsupportedRouter(); r != "" && apiAnalyzer.Framework() == string(models.FrameWorkUnknown) && !quiet {
		fmt.Fprintf(os.Stderr, "⚠️  This project uses %s, which Specyl doesn't support yet.\n", r)
		fmt.Fprintln(os.Stderr, "   Routes were found by generic matching and may be incomplete or wrong.")
	}

	if !quiet {
		if cfg.Verbose {
			fmt.Printf("   Detected framework: %s\n", apiAnalyzer.Framework())
			fmt.Printf("   Found %d endpoints\n", len(apiSpec.Endpoints))
			if types := apiAnalyzer.ComponentTypes(); len(types) > 0 {
				fmt.Println("   Schemas (pin a name with schema_names):")
				names := make([]string, 0, len(types))
				for n := range types {
					names = append(names, n)
				}
				sort.Strings(names)
				for _, n := range names {
					fmt.Printf("     %s ← %s\n", n, types[n])
				}
			}
		}

		if viper.GetBool("check") {
			fmt.Printf("🔎 Checking %s documentation in %s...\n", cfg.DocType, cfg.Output)
		} else {
			fmt.Printf("📝 Generating %s documentation...\n", cfg.DocType)
		}
	}
	gen, err := generator.NewGenerator(cfg.DocType, cfg)
	if err != nil {
		return &exitCodeError{fmt.Errorf("failed to create generator: %w", err), ExitRuntimeError}
	}
	cov, err := computeCoverage(cfg, apiSpec, apiAnalyzer)
	if err != nil {
		return err
	}

	if viper.GetBool("check") {
		return runCheck(cfg, gen, apiSpec, cov, quiet)
	}

	if err := gen.Generate(apiSpec); err != nil {
		var foreign *generator.ForeignFilesError
		if errors.As(err, &foreign) {
			return &exitCodeError{err, ExitUsageError}
		}
		if errors.Is(err, fs.ErrPermission) {
			err = fmt.Errorf("%w\n%s", err, permissionHint(cfg.Output))
		}
		return &exitCodeError{fmt.Errorf("failed to generate documentation: %w", err), ExitRuntimeError}
	}

	if !quiet {
		fmt.Printf("✅ Documentation generated successfully at: %s\n", cfg.Output)
	}
	printCoverage(os.Stderr, cov, cfg.Verbose, quiet)
	strictErr := strictCheck(cov)

	if cfg.WriteAnnotations {
		n, err := annotations.WriteSwagAnnotations(cfg.ProjectPath, apiSpec.Endpoints, cfg.BasePath, apiSpec.TypePackageName)
		if err != nil && !quiet {
			fmt.Fprintf(os.Stderr, "Warning: write-annotations: %v\n", err)
		} else if !quiet && n > 0 {
			fmt.Printf("   Wrote swag annotations to %d handler(s).\n", n)
			if defs := annotations.SecurityDefinitions(apiSpec.SecuritySchemes); len(defs) > 0 {
				fmt.Println("   The @Security lines reference these schemes; declare them in your general API info")
				fmt.Println("   (the file you pass to `swag init -g`, usually main.go) if they aren't there yet:")
				for _, line := range defs {
					fmt.Println("     " + line)
				}
			}
		}
		if skipped := annotations.SkippedRoutes(apiSpec.Endpoints); len(skipped) > 0 && !quiet {
			fmt.Fprintf(os.Stderr, "   %d route(s) have inline handlers, which swag can't annotate; move them into named functions to include them:\n", len(skipped))
			for i, r := range skipped {
				if i == 10 && !cfg.Verbose {
					fmt.Fprintf(os.Stderr, "     … and %d more (use --verbose to list all)\n", len(skipped)-10)
					break
				}
				fmt.Fprintln(os.Stderr, "     "+r)
			}
		}
	}

	if strictErr != nil {
		return strictErr
	}

	if cfg.DocType == "swagger" && !quiet {
		// The preview needs a person at a browser on this machine; in CI or a
		// container nobody could open it.
		if viper.GetBool("serve") && isInteractiveTerminal(os.Stdout) && !inContainer() {
			return runServeDocs(cmd.Context(), cfg.Output, quiet, apiAnalyzer.DetectedPort())
		}
		fmt.Printf("   Open %s in your browser to view it.\n", filepath.Join(cfg.Output, "index.html"))
	}

	if cfg.DocType == "postman" {
		printPostmanInstructions(cfg.Output, quiet)
	}

	return nil
}

func listenForPreview(preferredPort string) (net.Listener, string, error) {
	const fallbackPort = "8765"
	tried := []string{fallbackPort}
	if preferredPort != "" && preferredPort != fallbackPort {
		tried = []string{preferredPort, fallbackPort}
	}
	var lastErr error
	for _, p := range tried {
		ln, err := net.Listen("tcp", "127.0.0.1:"+p)
		if err == nil {
			return ln, p, nil
		}
		lastErr = err
	}
	return nil, "", lastErr
}

func runServeDocs(ctx context.Context, outputDir string, quiet bool, preferredPort string) error {
	absDir, err := filepath.Abs(outputDir)
	if err != nil {
		return &exitCodeError{fmt.Errorf("failed to resolve output path: %w", err), ExitRuntimeError}
	}
	if _, err := os.Stat(absDir); os.IsNotExist(err) {
		return &exitCodeError{fmt.Errorf("output directory does not exist: %s", absDir), ExitRuntimeError}
	}

	ln, port, err := listenForPreview(preferredPort)
	if err != nil {
		return &exitCodeError{fmt.Errorf("failed to start preview server: %w", err), ExitRuntimeError}
	}
	browserURL := "http://localhost:" + port + "/index.html"

	if !quiet {
		fmt.Println()
		fmt.Printf("🌐 Swagger UI: %s\n", browserURL)
		if preferredPort != "" && port != preferredPort {
			fmt.Printf("   (port %s is in use - probably the app itself is running - using %s instead)\n", preferredPort, port)
		}
		fmt.Println()
	}

	go func() {
		time.Sleep(500 * time.Millisecond)
		openBrowser(browserURL)
	}()

	var lastActivity atomic.Int64
	fileServer := http.FileServer(http.Dir(absDir))
	trackedHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		lastActivity.Store(time.Now().UnixNano())
		fileServer.ServeHTTP(w, r)
	})

	srv := &http.Server{
		Handler:           trackedHandler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	const (
		idleGracePeriod = 2 * time.Second
		neverLoadedCap  = 10 * time.Second
	)
	shutdown := func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(neverLoadedCap)
	for {
		select {
		case <-ctx.Done():
			shutdown()
			return nil
		case err := <-serveErr:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				return &exitCodeError{fmt.Errorf("serve failed: %w", err), ExitRuntimeError}
			}
			return nil
		case <-ticker.C:
			last := lastActivity.Load()
			if last == 0 {
				if time.Now().After(deadline) {
					shutdown()
					return nil
				}
				continue
			}
			if time.Since(time.Unix(0, last)) >= idleGracePeriod {
				shutdown()
				return nil
			}
		}
	}
}

// isLoopbackHost reports whether a request's Host header names this machine's loopback
// interface. Rejecting anything else blocks DNS-rebinding pages from reading the
// served directory (which may be the project root, .env included, with -o .).
func isLoopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return host == "localhost" || host == "127.0.0.1"
}

// openBrowser opens url in the system default browser.
func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", url)
	default:
		return
	}
	_ = cmd.Start()
}

func runBuildCheck(cfg *config.Config, quiet bool) {
	if _, err := exec.LookPath("go"); err != nil {
		if cfg.Verbose && !quiet {
			fmt.Fprintln(os.Stderr, "   Go isn't installed here, so the go vet check was skipped.")
		}
		return
	}
	if !quiet {
		fmt.Println("🔧 Running go vet ./... (skip with --skip-build-check)")
	}
	result := analyzer.CheckBuild(cfg.ProjectPath)
	if result.NoModule && cfg.Verbose && !quiet {
		fmt.Fprintln(os.Stderr, "   No go.mod found, so go vet was skipped.")
	}
	if result.Skipped || result.NoModule || result.OK || quiet {
		return
	}
	if result.Err != nil {
		if cfg.Verbose {
			fmt.Fprintf(os.Stderr, "⚠️  Build check did not complete: %v\n", result.Err)
		}
		return
	}
	fmt.Fprintln(os.Stderr, "⚠️  This project does not currently pass `go vet ./...` — generated docs may be incomplete or incorrect.")
	if cfg.Verbose {
		fmt.Fprintln(os.Stderr, result.Output)
	} else {
		fmt.Fprintln(os.Stderr, "   Run with -v for details, or pass --skip-build-check to suppress this check.")
	}
}

// runDryRun runs analysis and prints what would be generated without writing.
func runDryRun(cfg *config.Config, quiet bool) error {
	apiAnalyzer := analyzer.NewAnalyzer(cfg)
	apiSpec, err := apiAnalyzer.Analyze()
	if err != nil {
		return &exitCodeError{fmt.Errorf("failed to analyze codebase: %w", err), analyzeExitCode(err)}
	}
	if !quiet {
		fmt.Println("dry-run: would generate the following")
		fmt.Printf("  output: %s\n", cfg.Output)
		fmt.Printf("  type: %s\n", cfg.DocType)
		fmt.Printf("  endpoints: %d\n", len(apiSpec.Endpoints))
		for _, ep := range apiSpec.Endpoints {
			fmt.Printf("    %s %s\n", ep.Method, ep.Path)
		}
	}
	cov, err := computeCoverage(cfg, apiSpec, apiAnalyzer)
	if err != nil {
		return err
	}
	printCoverage(os.Stderr, cov, true, quiet)
	return strictCheck(cov)
}

// runCheck renders the docs in memory and compares them with what is in the output directory.
func runCheck(cfg *config.Config, gen generator.Generator, spec *models.APISpec, cov coverage, quiet bool) error {
	files, err := gen.Render(spec)
	if err != nil {
		return &exitCodeError{fmt.Errorf("failed to render documentation: %w", err), ExitRuntimeError}
	}
	stale, err := generator.Diff(cfg.Output, files)
	if err != nil {
		return &exitCodeError{err, ExitRuntimeError}
	}
	printCoverage(os.Stderr, cov, cfg.Verbose, quiet)
	if len(stale) > 0 {
		return &exitCodeError{
			fmt.Errorf("documentation in %s is out of date (%s) — re-run without --check to regenerate", cfg.Output, strings.Join(stale, ", ")),
			ExitCheckFailed,
		}
	}
	if !quiet {
		fmt.Printf("✅ Documentation in %s is up to date\n", cfg.Output)
	}
	return strictCheck(cov)
}

// printShowConfig prints the effective configuration (for --show-config).
func printShowConfig(cfg *config.Config) {
	fmt.Printf("project_path: %q\n", cfg.ProjectPath)
	fmt.Printf("output: %q\n", cfg.Output)
	fmt.Printf("type: %q\n", cfg.DocType)
	fmt.Printf("framework: %q\n", cfg.Framework)
	fmt.Printf("base_path: %q\n", cfg.BasePath)
	fmt.Printf("title: %q\n", cfg.Title)
	fmt.Printf("version: %q\n", cfg.Version)
	fmt.Printf("description: %q\n", cfg.Description)
	fmt.Printf("exclude: %v\n", cfg.Exclude)
	fmt.Printf("tags: %v\n", cfg.Tags)
	fmt.Printf("overlays: %v\n", cfg.Overlays)
	fmt.Printf("openapi_version: %q\n", cfg.OpenAPIVersion)
	fmt.Printf("error_response: {type: %q, media_type: %q}\n", cfg.ErrorResponse.Type, cfg.ErrorResponse.MediaType)
	for _, sc := range cfg.SecuritySchemes {
		fmt.Printf("security_schemes: %s (%s) for middleware %v\n", sc.Name, sc.Type, sc.Middleware)
	}
	fmt.Printf("auth_middleware: %v\n", cfg.AuthMiddleware)
	fmt.Printf("required_by_default: %v\n", cfg.RequiredByDefault)
	fmt.Printf("source_locations: %v\n", cfg.SourceLocations)
	fmt.Printf("write_annotations: %v\n", cfg.WriteAnnotations)
	fmt.Printf("skip_build_check: %v\n", cfg.SkipBuildCheck)
	fmt.Printf("verbose: %v\n", cfg.Verbose)
	fmt.Printf("quiet: %v\n", cfg.Quiet)
	fmt.Printf("servers: %d\n", len(cfg.Servers))
	for i, s := range cfg.Servers {
		fmt.Printf("  [%d] url=%q description=%q\n", i, s.URL, s.Description)
	}
}

// explainNoEndpoints says why nothing was found, naming only the causes that
// apply to this run.
func explainNoEndpoints(w io.Writer, cfg *config.Config, a *analyzer.Analyzer) {
	fmt.Fprintln(w, "⚠️  No endpoints found, so the generated docs will be empty.")
	switch {
	case a.GoFileCount() == 0 && len(a.SkippedModules()) > 0:
		mods := a.SkippedModules()
		fmt.Fprintf(w, "   %s has no Go code of its own, only separate modules: %s\n", capitalize(describeDir(cfg.ProjectPath)), strings.Join(mods, ", "))
		fmt.Fprintf(w, "   Run Specyl on one of them, e.g. specyl generate %s\n", filepath.Join(cfg.ProjectPath, mods[0]))
	case a.GoFileCount() == 0:
		fmt.Fprintf(w, "   No Go files were found in %s.\n", describeDir(cfg.ProjectPath))
	case a.UnfilteredEndpointCount() > 0:
		fmt.Fprintf(w, "   All %d endpoints were removed by --tags %s.\n", a.UnfilteredEndpointCount(), strings.Join(cfg.Tags, ","))
		fmt.Fprintf(w, "   Tags in this project: %s\n", strings.Join(a.Tags(), ", "))
	default:
		if root := enclosingModule(cfg.ProjectPath); root != "" {
			fmt.Fprintf(w, "   %s is a subfolder of a Go module. Run Specyl on the module root instead:\n", capitalize(describeDir(cfg.ProjectPath)))
			fmt.Fprintf(w, "     specyl generate %s\n", root)
			return
		}
		if r := a.UnsupportedRouter(); r != "" {
			fmt.Fprintf(w, "   This project uses %s, which Specyl doesn't support yet.\n", r)
		} else if a.Framework() == string(models.FrameWorkUnknown) {
			fmt.Fprintln(w, "   No supported router was found in go.mod or the imports (gin, echo, fiber, gorilla/mux, chi or net/http).")
		} else {
			fmt.Fprintf(w, "   The router is %s, but no route registrations were recognised.\n", a.Framework())
		}
		fmt.Fprintln(w, "   If your routes are set up in a way Specyl doesn't follow yet, please open an issue:")
		fmt.Fprintln(w, "   https://github.com/devenock/specyl/issues")
	}
}

func describeDir(dir string) string {
	if filepath.Clean(dir) == "." {
		return "this folder"
	}
	return dir
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// enclosingModule returns the nearest parent directory of dir holding a
// go.mod, or "" when dir has its own go.mod or none is found.
func enclosingModule(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	if _, err := os.Stat(filepath.Join(abs, "go.mod")); err == nil {
		return ""
	}
	for p := filepath.Dir(abs); p != filepath.Dir(p); p = filepath.Dir(p) {
		if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
			if rel, err := filepath.Rel(abs, p); err == nil && !filepath.IsAbs(dir) {
				return filepath.Join(dir, rel)
			}
			return p
		}
	}
	return ""
}

// permissionHint explains a write failure in --output. Inside a container the
// usual cause is the image's non-root user not owning the mounted folder.
func permissionHint(output string) string {
	if inContainer() {
		return "   The container user can't write to the mounted folder. Run the image as your own user:\n" +
			"     docker run --user \"$(id -u):$(id -g)\" ..."
	}
	return fmt.Sprintf("   Check that you can write to %s, or choose another directory with -o.", output)
}

// loadProjectConfig reads projectPath/.specyl.yaml when Specyl is pointed at
// another directory and no --config was given, so `specyl generate ./api`
// uses the same settings as running inside ./api. It reports whether it did.
func loadProjectConfig(projectPath string) bool {
	if cfgFile != "" {
		return false
	}
	p := filepath.Join(projectPath, ".specyl.yaml")
	if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() {
		return false
	}
	abs, _ := filepath.Abs(p)
	if used, _ := filepath.Abs(viper.ConfigFileUsed()); viper.ConfigFileUsed() != "" && used == abs {
		return false // already loaded: the project is the current directory
	}
	viper.SetConfigFile(p)
	if err := viper.ReadInConfig(); err != nil {
		fmt.Fprintf(os.Stderr, "⚠️  could not read %s: %v\n", p, err)
		return false
	}
	if viper.GetBool("verbose") {
		fmt.Fprintln(os.Stderr, "Using config file:", p)
	}
	return true
}

// inContainer reports whether Specyl runs inside a Docker container, where a
// preview server on 127.0.0.1 can't be reached from the host's browser.
func inContainer() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

// configFor builds the settings for projectPath from .specyl.yaml, SPECYL_*
// variables and the flags bound to viper. Commands that don't define a flag
// get its config or environment value.
func configFor(cmd *cobra.Command, projectPath string) (*config.Config, error) {
	projectConfig := loadProjectConfig(projectPath)
	outputFlag := cmd.Flags().Lookup("output")
	cfg := &config.Config{
		ProjectPath:       projectPath,
		Output:            viper.GetString("output"),
		DocType:           viper.GetString("type"),
		Framework:         viper.GetString("framework"),
		Exclude:           viper.GetStringSlice("exclude"),
		Tags:              viper.GetStringSlice("tags"),
		BasePath:          viper.GetString("base_path"),
		Title:             viper.GetString("title"),
		Version:           viper.GetString("version"),
		Description:       viper.GetString("description"),
		Servers:           []config.ServerConfig{},
		Verbose:           viper.GetBool("verbose"),
		Quiet:             viper.GetBool("quiet"),
		RequiredByDefault: viper.GetBool("required_by_default"),
		SourceLocations:   viper.GetBool("source_locations"),
		OpenAPIVersion:    viper.GetString("openapi_version"),
		OutputFromFlag:    outputFlag != nil && outputFlag.Changed,
	}
	// output in the project's own .specyl.yaml is relative to that project.
	if projectConfig && viper.InConfig("output") && !cfg.OutputFromFlag && os.Getenv("SPECYL_OUTPUT") == "" && !filepath.IsAbs(cfg.Output) {
		cfg.Output = filepath.Join(projectPath, cfg.Output)
	}
	var flagOverlays []string
	overlayFlag := cmd.Flags().Lookup("overlay")
	if overlayFlag != nil {
		flagOverlays, _ = cmd.Flags().GetStringSlice("overlay")
	}
	overlays, err := resolveOverlays(viper.GetViper(), flagOverlays, overlayFlag != nil && overlayFlag.Changed)
	if err != nil {
		return nil, &exitCodeError{err, ExitUsageError}
	}
	cfg.Overlays = overlays
	_ = viper.UnmarshalKey("servers", &cfg.Servers)
	_ = viper.UnmarshalKey("auth_middleware", &cfg.AuthMiddleware)
	if err := viper.UnmarshalKey("schema_names", &cfg.SchemaNames); err != nil {
		return nil, &exitCodeError{fmt.Errorf("schema_names: %w", err), ExitUsageError}
	}
	if err := viper.UnmarshalKey("security_schemes", &cfg.SecuritySchemes); err != nil {
		return nil, &exitCodeError{fmt.Errorf("security_schemes: %w", err), ExitUsageError}
	}
	if err := viper.UnmarshalKey("error_response", &cfg.ErrorResponse); err != nil {
		return nil, &exitCodeError{fmt.Errorf("error_response: %w", err), ExitUsageError}
	}
	return cfg, nil
}

// analyzeExitCode tells configuration mistakes (exit 1) from runtime failures (exit 2).
func analyzeExitCode(err error) int {
	var cfgErr *analyzer.ConfigError
	if errors.As(err, &cfgErr) {
		return ExitUsageError
	}
	return ExitRuntimeError
}

func mustBool(cmd *cobra.Command, name string) bool {
	v, _ := cmd.Flags().GetBool(name)
	return v
}
