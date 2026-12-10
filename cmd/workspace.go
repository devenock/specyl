package cmd

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// runGenerateAll handles `specyl generate ./...`: every module under root is
// documented on its own, with its own .specyl.yaml, into its own docs folder.
func runGenerateAll(cmd *cobra.Command, root string) error {
	if root == "" {
		root = "."
	}
	root = filepath.Clean(root)
	modules, err := findModules(root)
	if err != nil {
		return &exitCodeError{err, ExitUsageError}
	}
	if len(modules) == 0 {
		return &exitCodeError{fmt.Errorf("no Go modules (go.mod files) under %s", root), ExitUsageError}
	}

	outputFlag := cmd.Flags().Lookup("output")
	userOutput := ""
	if outputFlag.Changed {
		userOutput = outputFlag.Value.String()
	}
	_ = cmd.Flags().Set("serve", "false") // one browser tab per module would be noise
	baseline := viper.ConfigFileUsed()
	quiet := viper.GetBool("quiet")

	worst := 0
	var summary []string
	for _, mod := range modules {
		rel, _ := filepath.Rel(root, mod)
		resetConfig(baseline)
		ownOutput := hasOwnOutput(mod)

		switch {
		case userOutput != "":
			_ = outputFlag.Value.Set(filepath.Join(userOutput, rel))
			outputFlag.Changed = true
		case ownOutput:
			outputFlag.Changed = false // the module's .specyl.yaml decides, relative to the module
		default:
			_ = outputFlag.Value.Set(filepath.Join(mod, "docs"))
			outputFlag.Changed = true
		}

		if !quiet {
			fmt.Printf("\n━━ %s\n", mod)
		}
		err := runGenerate(cmd, []string{mod})
		code := 0
		if err != nil {
			var ec *exitCodeError
			code = ExitRuntimeError
			if errors.As(err, &ec) {
				code = ec.code
			}
			fmt.Fprintf(os.Stderr, "%s: %v\n", mod, err)
		}
		if code > worst {
			worst = code
		}
		status := "ok"
		if code != 0 {
			status = fmt.Sprintf("exit %d", code)
		}
		summary = append(summary, fmt.Sprintf("   %-40s %s", mod, status))
	}
	if !quiet {
		fmt.Printf("\n%d module(s):\n%s\n", len(modules), strings.Join(summary, "\n"))
	}
	if worst != 0 {
		return &exitCodeError{fmt.Errorf("%d module(s) processed; at least one failed (exit %d)", len(modules), worst), worst}
	}
	return nil
}

// resetConfig puts viper back to the config file Specyl started with (or to
// no config file), so one module's settings never leak into the next.
func resetConfig(baseline string) {
	if baseline != "" {
		viper.SetConfigFile(baseline)
		if err := viper.ReadInConfig(); err == nil {
			return
		}
	}
	viper.SetConfigType("yaml")
	_ = viper.ReadConfig(bytes.NewReader(nil))
}

func hasOwnOutput(mod string) bool {
	data, err := os.ReadFile(filepath.Join(mod, ".specyl.yaml")) // #nosec G304 -- a module's own config file
	if err != nil {
		return false
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if strings.HasPrefix(strings.TrimSpace(sc.Text()), "output:") && !strings.HasPrefix(sc.Text(), " ") {
			return true
		}
	}
	return false
}

// findModules lists the modules under root: the `use` entries of root/go.work
// when there is one, otherwise every directory with a go.mod (skipping vendor,
// testdata, node_modules and hidden directories).
func findModules(root string) ([]string, error) {
	if data, err := os.ReadFile(filepath.Join(root, "go.work")); err == nil { // #nosec G304 -- the workspace file of the scanned tree
		var mods []string
		for _, use := range parseWorkUses(data) {
			dir := filepath.Join(root, filepath.FromSlash(use))
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				mods = append(mods, dir)
			}
		}
		sort.Strings(mods)
		return mods, nil
	}
	var mods []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if p != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "vendor" || name == "testdata" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "go.mod" && d.Type().IsRegular() {
			mods = append(mods, filepath.Dir(p))
		}
		return nil
	})
	sort.Strings(mods)
	return mods, err
}

// parseWorkUses returns the directories in go.work's use directives, in both
// the single-line and the block form.
func parseWorkUses(data []byte) []string {
	var out []string
	inBlock := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := sc.Text()
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		switch {
		case inBlock && line == ")":
			inBlock = false
		case inBlock && line != "":
			out = append(out, strings.Trim(line, `"`))
		case line == "use (":
			inBlock = true
		case strings.HasPrefix(line, "use "):
			out = append(out, strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "use")), `"`))
		}
	}
	return out
}
