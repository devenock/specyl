package cmd

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestSnapshotRef_ExtractsProjectAtRefWithoutTouchingTheRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	writeFiles(t, repo, map[string]string{
		"svc/go.mod":       "module svc\n",
		"svc/main.go":      "package main // v1\n",
		"svc/fixes.yaml":   "overlay: 1.0.0\n",
		"other/big.txt":    "not needed\n",
		"svc/.specyl.yaml": "type: swagger\n",
	})
	git(t, repo, "init", "-q")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "v1")
	writeFiles(t, repo, map[string]string{"svc/main.go": "package main // v2\n"})

	snap, err := snapshotRef(context.Background(), filepath.Join(repo, "svc"), "HEAD", []string{filepath.Join(repo, "svc", "fixes.yaml")})
	if err != nil {
		t.Fatal(err)
	}
	defer snap.cleanup()

	// git archive converts line endings like a checkout does (core.autocrlf on
	// Windows), which Go source doesn't care about; only the content matters.
	got, err := os.ReadFile(filepath.Join(snap.project, "main.go"))
	if err != nil || strings.ReplaceAll(string(got), "\r\n", "\n") != "package main // v1\n" {
		t.Errorf("main.go at HEAD = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(snap.tmp, "other")); err == nil {
		t.Error("directories outside the project were extracted")
	}
	if p := snap.mapPath(filepath.Join(repo, "svc", "fixes.yaml")); p == "" {
		t.Error("overlay path inside the repo didn't map into the snapshot")
	}
	if p := snap.mapPath(t.TempDir()); p != "" {
		t.Errorf("a path outside the repo mapped to %s", p)
	}
	// The working copy is untouched: still v2, and no extra worktrees.
	if got, _ := os.ReadFile(filepath.Join(repo, "svc", "main.go")); string(got) != "package main // v2\n" {
		t.Errorf("working copy changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "worktrees")); err == nil {
		t.Error("a git worktree was created")
	}

	if _, err := snapshotRef(context.Background(), repo, "--upload-pack=x", nil); err == nil {
		t.Error("a ref starting with - was accepted")
	}
}

func TestExtractTar_StaysInsideTheDirectory(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(name string, typ byte, body string) {
		hdr := &tar.Header{Name: name, Typeflag: typ, Mode: 0o644, Size: int64(len(body))}
		if typ == tar.TypeSymlink {
			hdr.Linkname, hdr.Size = "/etc/passwd", 0
			body = ""
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	add("ok/a.go", tar.TypeReg, "package a\n")
	add("../escape.go", tar.TypeReg, "x")
	add("/abs.go", tar.TypeReg, "x")
	add("link", tar.TypeSymlink, "")
	_ = tw.Close()

	parent := t.TempDir()
	dir := filepath.Join(parent, "snap")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := extractTar(&buf, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ok", "a.go")); err != nil {
		t.Errorf("regular file not extracted: %v", err)
	}
	for _, p := range []string{filepath.Join(parent, "escape.go"), filepath.Join(dir, "link")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s should not exist", p)
		}
	}
}
