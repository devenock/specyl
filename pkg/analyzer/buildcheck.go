package analyzer

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// BuildCheckResult is the outcome of CheckBuild.
type BuildCheckResult struct {
	Skipped  bool // the go toolchain isn't installed
	NoModule bool // there is no go.mod, so go vet can't run
	OK       bool
	Output   string // go vet output when it failed
	Err      error  // the check itself failed, e.g. timed out
}

const buildCheckTimeout = 2 * time.Minute

// CheckBuild runs go vet ./... in projectPath.
func CheckBuild(projectPath string) BuildCheckResult {
	goPath, err := exec.LookPath("go")
	if err != nil {
		return BuildCheckResult{Skipped: true}
	}
	if !inModule(goPath, projectPath) {
		return BuildCheckResult{NoModule: true}
	}

	ctx, cancel := context.WithTimeout(context.Background(), buildCheckTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, goPath, "vet", "./...")
	cmd.Dir = projectPath

	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	runErr := cmd.Run()

	if ctx.Err() == context.DeadlineExceeded {
		return BuildCheckResult{Err: context.DeadlineExceeded}
	}
	if runErr != nil {
		return BuildCheckResult{OK: false, Output: out.String()}
	}
	return BuildCheckResult{OK: true}
}

// inModule reports whether projectPath belongs to a Go module (go env GOMOD
// prints os.DevNull, or nothing, outside one).
func inModule(goPath, projectPath string) bool {
	cmd := exec.Command(goPath, "env", "GOMOD")
	cmd.Dir = projectPath
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.Output()
	if err != nil {
		return true
	}
	gomod := strings.TrimSpace(string(out))
	return gomod != "" && gomod != os.DevNull
}
