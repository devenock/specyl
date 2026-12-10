package cmd

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

const (
	maxArchiveBytes = 2 << 30 // 2 GiB across all files
	maxArchiveFile  = 256 << 20
)

// refSnapshot is a read-only copy of a project as it was at a git ref.
type refSnapshot struct {
	tmp     string // temporary directory holding the extracted tree
	repo    string // repository root in the working copy
	project string // the project directory inside tmp
	commit  string
}

func (s *refSnapshot) cleanup() { _ = os.RemoveAll(s.tmp) }

// mapPath translates a path in the working copy to the same file in the
// snapshot, or "" when it lies outside the repository.
func (s *refSnapshot) mapPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	rel, err := filepath.Rel(s.repo, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.Join(s.tmp, rel)
}

// snapshotRef extracts the repository containing projectPath at ref into a
// temporary directory with `git archive`, which reads the object database and
// never touches the working tree, the index or the list of worktrees.
//
// Only the project directory and the extra paths (overlay files) are
// extracted, so a large monorepo isn't copied whole.
func snapshotRef(ctx context.Context, projectPath, ref string, extra []string) (*refSnapshot, error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return nil, fmt.Errorf("invalid git ref %q", ref)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, errors.New("--base needs git on PATH; use --old <file> to compare against a spec file instead")
	}
	absProject, err := filepath.Abs(projectPath)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(absProject); err == nil {
		absProject = real
	}
	top, err := gitOutput(ctx, git, absProject, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("%s is not inside a git repository: %w", projectPath, err)
	}
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	commit, err := gitOutput(ctx, git, top, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("git ref %q not found (fetch it first, e.g. git fetch origin main)", ref)
	}
	rel, err := filepath.Rel(top, absProject)
	if err != nil {
		return nil, err
	}

	tmp, err := os.MkdirTemp("", "specyl-base-")
	if err != nil {
		return nil, err
	}
	snap := &refSnapshot{tmp: tmp, repo: top, project: filepath.Join(tmp, rel), commit: commit}

	var specs []string
	for _, p := range append([]string{absProject}, extra...) {
		target := snap.mapPath(p)
		if target == "" {
			continue
		}
		r, _ := filepath.Rel(tmp, target)
		r = filepath.ToSlash(r)
		// Skip paths that didn't exist at ref; git archive would fail on them.
		if r != "." {
			if _, err := gitOutput(ctx, git, top, "cat-file", "-e", commit+":"+r); err != nil {
				continue
			}
		}
		specs = append(specs, r)
	}
	if len(specs) == 0 {
		if err := os.MkdirAll(snap.project, 0o750); err != nil {
			snap.cleanup()
			return nil, err
		}
		return snap, nil // the project didn't exist at ref: everything in it is new
	}
	args := append([]string{"--literal-pathspecs", "-C", top, "archive", "--format=tar", commit, "--"}, specs...)
	cmd := exec.CommandContext(ctx, git, args...) // #nosec G204 -- fixed git subcommand; commit is a verified object id and specs are repository paths
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		snap.cleanup()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		snap.cleanup()
		return nil, err
	}
	extractErr := extractTar(out, tmp)
	_, _ = io.Copy(io.Discard, out)
	waitErr := cmd.Wait()
	if extractErr != nil || waitErr != nil {
		snap.cleanup()
		if extractErr != nil {
			return nil, fmt.Errorf("extract %s: %w", ref, extractErr)
		}
		return nil, fmt.Errorf("git archive %s: %v: %s", ref, waitErr, strings.TrimSpace(stderr.String()))
	}
	if _, err := os.Stat(snap.project); err != nil {
		// The project didn't exist at ref: everything in it is new.
		if err := os.MkdirAll(snap.project, 0o750); err != nil {
			snap.cleanup()
			return nil, err
		}
	}
	return snap, nil
}

func gitOutput(ctx context.Context, git, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, git, append([]string{"-C", dir}, args...)...) // #nosec G204 -- fixed git subcommands
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// extractTar writes regular files and directories from r under dir through an
// os.Root, so no entry can land outside it. Symlinks and other special files
// are skipped; the analyzer doesn't follow symlinks anyway.
func extractTar(r io.Reader, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(r)
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(hdr.Name)
		if name == "." || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			continue
		}
		local := filepath.FromSlash(name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(local, 0o750); err != nil {
				return err
			}
		case tar.TypeReg:
			if hdr.Size > maxArchiveFile {
				continue // generated blobs and assets; not Go source worth analyzing
			}
			if total += hdr.Size; total > maxArchiveBytes {
				return fmt.Errorf("repository snapshot is larger than %d GiB", maxArchiveBytes>>30)
			}
			if d := filepath.Dir(local); d != "." {
				if err := root.MkdirAll(d, 0o750); err != nil {
					return err
				}
			}
			f, err := root.OpenFile(local, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, io.LimitReader(tr, hdr.Size))
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		}
	}
}
