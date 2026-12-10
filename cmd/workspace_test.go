package cmd

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseWorkUses(t *testing.T) {
	src := "go 1.24\n\nuse (\n\t./svc/a // main\n\t\"./svc/b\"\n)\n\nuse ./tools\n// use ./commented\n"
	got := parseWorkUses([]byte(src))
	want := []string{"./svc/a", "./svc/b", "./tools"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("uses = %v, want %v", got, want)
	}
}

func TestFindModules(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"a/go.mod":                "module a\n",
		"b/c/go.mod":              "module c\n",
		"vendor/x/go.mod":         "module x\n",
		"a/testdata/fix/go.mod":   "module fix\n",
		".hidden/go.mod":          "module h\n",
		"b/c/internal/notmod.txt": "",
	})
	got, err := findModules(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(root, "a"), filepath.Join(root, "b", "c")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("modules = %v, want %v", got, want)
	}

	writeFiles(t, root, map[string]string{"go.work": "go 1.24\nuse ./b/c\nuse ./missing\n"})
	got, _ = findModules(root)
	if want := []string{filepath.Join(root, "b", "c")}; !reflect.DeepEqual(got, want) {
		t.Errorf("with go.work: %v, want %v", got, want)
	}
}
