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
	"github.com/devenock/specyl/pkg/generator"
	"github.com/devenock/specyl/pkg/models"
	"github.com/devenock/specyl/pkg/overlay"
	"github.com/spf13/viper"
)

// coverage is what the coverage report and --strict look at: the analyzer's
// gaps minus the ones an overlay fixed.
type coverage struct {
	total     int
	gaps      []analyzer.Gap
	fixed     int // gaps an overlay resolved
	unmatched []overlay.Unmatched
	skipped   []string
	missing   []string // dependency packages whose types couldn't be read
	unpinned  []string // schema_names entries that matched no type
	unusedSec []string // security_schemes entries whose middleware wasn't found
}

func computeCoverage(cfg *config.Config, spec *models.APISpec, a *analyzer.Analyzer) (coverage, error) {
	cov := coverage{total: len(spec.Endpoints), gaps: a.Gaps(), skipped: a.SkippedModules(), missing: a.ExternalTypeFailures(), unpinned: a.UnusedSchemaNames(), unusedSec: a.UnusedSecuritySchemes()}
	if len(cfg.Overlays) == 0 {
		return cov, nil
	}
	doc, unmatched, err := generator.Document(spec, cfg)
	if err != nil {
		return cov, &exitCodeError{fmt.Errorf("invalid overlay: %w", err), ExitUsageError}
	}
	cov.unmatched = unmatched
	open := cov.gaps[:0:0]
	for _, g := range cov.gaps {
		if gapResolved(doc, cfg.BasePath+g.Path, strings.ToLower(g.Method)) {
			cov.fixed++
			continue
		}
		open = append(open, g)
	}
	cov.gaps = open
	return cov, nil
}

// gapResolved reports whether the overlaid document documents a success
// response for the operation, or no longer has the operation at all.
func gapResolved(doc map[string]interface{}, path, method string) bool {
	paths, _ := doc["paths"].(map[string]interface{})
	item, _ := paths[path].(map[string]interface{})
	op, ok := item[method].(map[string]interface{})
	if !ok {
		return true // the overlay removed the operation on purpose
	}
	responses, _ := op["responses"].(map[string]interface{})
	for code, r := range responses {
		if len(code) != 3 || (code[0] != '2' && code[0] != '3') {
			continue
		}
		resp, _ := r.(map[string]interface{})
		if resp["description"] != models.UninferredResponseDescription {
			return true
		}
	}
	return false
}

// strictCheck fails under --strict when nothing was found, an endpoint is
// only partly documented, or an overlay action no longer applies.
func strictCheck(cov coverage) error {
	if !viper.GetBool("strict") {
		return nil
	}
	if cov.total == 0 {
		return &exitCodeError{errors.New("--strict: no endpoints were found"), ExitCheckFailed}
	}
	if n := len(cov.gaps); n > 0 {
		return &exitCodeError{fmt.Errorf("--strict: %d endpoint(s) are not fully documented (see the coverage report above)", n), ExitCheckFailed}
	}
	if n := len(cov.unpinned); n > 0 {
		return &exitCodeError{fmt.Errorf("--strict: %d schema_names entries matched no documented type (see the warnings above)", n), ExitCheckFailed}
	}
	if n := len(cov.unmatched); n > 0 {
		return &exitCodeError{fmt.Errorf("--strict: %d overlay action(s) matched nothing (see the warnings above)", n), ExitCheckFailed}
	}
	if n := len(cov.unusedSec); n > 0 {
		return &exitCodeError{fmt.Errorf("--strict: %d security_schemes entries matched no middleware (see the warnings above)", n), ExitCheckFailed}
	}
	return nil
}

// printCoverage lists the endpoints that still aren't fully documented.
func printCoverage(w io.Writer, cov coverage, verbose, quiet bool) {
	if quiet && !viper.GetBool("strict") {
		return
	}
	if cov.total > 0 {
		if cov.fixed > 0 {
			fmt.Fprintf(w, "📋 Coverage: %d/%d endpoints fully documented (%d completed by overlays)\n", cov.total-len(cov.gaps), cov.total, cov.fixed)
		} else {
			fmt.Fprintf(w, "📋 Coverage: %d/%d endpoints fully inferred\n", cov.total-len(cov.gaps), cov.total)
		}
	}
	const shown = 10
	for i, g := range cov.gaps {
		if i == shown && !verbose {
			fmt.Fprintf(w, "   … and %d more (run with -v to list all)\n", len(cov.gaps)-shown)
			break
		}
		handler := ""
		if g.Handler != "" {
			handler = " (" + g.Handler + ")"
		}
		fmt.Fprintf(w, "   ⚠️  %s %s%s: %s\n", g.Method, g.Path, handler, strings.Join(g.Reasons, "; "))
	}
	for _, u := range cov.unmatched {
		u.File = displayPath(u.File)
		fmt.Fprintf(w, "   ⚠️  overlay %s — was the route or schema renamed?\n", u)
	}
	for _, t := range cov.unpinned {
		fmt.Fprintf(w, "   ⚠️  schema_names: %s matched no documented type — was it renamed or moved?\n", t)
	}
	for _, n := range cov.unusedSec {
		fmt.Fprintf(w, "   ⚠️  security_schemes: %s matched no middleware on any route — was the middleware renamed?\n", n)
	}
	if len(cov.missing) > 0 {
		list := cov.missing
		if len(list) > 3 && !verbose {
			list = append(list[:3:3], fmt.Sprintf("and %d more", len(cov.missing)-3))
		}
		fmt.Fprintf(w, "   Types from %s couldn't be read, so they show up as {}. Run `go mod download` and try again.\n", strings.Join(list, ", "))
	}
	if len(cov.skipped) > 0 && (cov.total > 0 || quiet) {
		fmt.Fprintf(w, "   Skipped nested Go modules (run specyl inside them to document them): %s\n", strings.Join(cov.skipped, ", "))
	}
}

// resolveOverlays returns the overlay files to apply. Paths typed with
// --overlay are used as given. Paths from a config file are relative to that
// file and must stay inside its directory, so a cloned repo's config can't
// pull arbitrary local files into the generated docs.
func resolveOverlays(v *viper.Viper, flagPaths []string, flagSet bool) ([]string, error) {
	if flagSet {
		return flagPaths, nil
	}
	paths := v.GetStringSlice("overlays")
	if len(paths) == 0 || !v.InConfig("overlays") || v.ConfigFileUsed() == "" {
		return paths, nil
	}
	base, err := filepath.Abs(filepath.Dir(v.ConfigFileUsed()))
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		full := p
		if !filepath.IsAbs(full) {
			full = filepath.Join(base, p)
		}
		real := full
		if r, err := filepath.EvalSymlinks(full); err == nil {
			real = r
		} else if fi, lerr := os.Lstat(full); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			// A link whose target can't be resolved can't be shown to stay inside.
			return nil, fmt.Errorf("overlay %q in %s is a symlink that can't be resolved", p, v.ConfigFileUsed())
		}
		rel, err := filepath.Rel(base, real)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("overlay %q in %s resolves outside that directory; pass it with --overlay if that's intended", p, v.ConfigFileUsed())
		}
		out = append(out, full)
	}
	return out, nil
}

// displayPath shortens p to a path relative to the working directory when it
// is inside it.
func displayPath(p string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return p
	}
	candidates := []string{cwd}
	if real, err := filepath.EvalSymlinks(cwd); err == nil && real != cwd {
		candidates = append(candidates, real)
	}
	for _, dir := range candidates {
		if rel, err := filepath.Rel(dir, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return rel
		}
	}
	return p
}
