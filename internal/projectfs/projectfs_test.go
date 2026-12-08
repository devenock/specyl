package projectfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReadFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFile(dir, "go.mod")
	if err != nil || string(got) != "module x\n" {
		t.Fatalf("ReadFile = %q, %v", got, err)
	}
	if _, err := ReadFile(dir, "../outside"); err == nil {
		t.Error("ReadFile allowed a path escaping the directory")
	}
}

func TestReadFile_DoesNotFollowSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires elevated privileges on Windows")
	}
	dir := t.TempDir()
	inside := filepath.Join(dir, "real.env")
	if err := os.WriteFile(inside, []byte("PORT=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inside, filepath.Join(dir, ".env")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(dir, ".env"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadFile on a symlink: err = %v, want fs.ErrNotExist", err)
	}
}
