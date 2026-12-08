// Package projectfs reads files from the project being scanned without letting a
// symlink in that project redirect the read elsewhere.
package projectfs

import (
	"os"
)

// ReadFile reads name relative to dir. The read is confined to dir via os.Root,
// and a symlink at name is reported as fs.ErrNotExist rather than followed.
func ReadFile(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, os.ErrNotExist
	}
	return root.ReadFile(name)
}
