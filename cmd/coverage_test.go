package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devenock/specyl/pkg/models"
	"github.com/spf13/viper"
)

func TestGapResolved(t *testing.T) {
	doc := map[string]interface{}{"paths": map[string]interface{}{
		"/a": map[string]interface{}{"get": map[string]interface{}{"responses": map[string]interface{}{
			"200": map[string]interface{}{"description": models.UninferredResponseDescription},
			"400": map[string]interface{}{"description": "Bad Request"},
		}}},
		"/b": map[string]interface{}{"get": map[string]interface{}{"responses": map[string]interface{}{
			"201": map[string]interface{}{"description": "Created"},
		}}},
	}}
	if gapResolved(doc, "/a", "get") {
		t.Error("/a still has only the placeholder 2xx")
	}
	if !gapResolved(doc, "/b", "get") {
		t.Error("/b has a real 201")
	}
	if !gapResolved(doc, "/removed", "get") {
		t.Error("an operation the overlay removed counts as resolved")
	}
}

func loadTestConfig(t *testing.T, dir, content string) *viper.Viper {
	t.Helper()
	p := filepath.Join(dir, ".specyl.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	v := viper.New()
	v.SetConfigFile(p)
	if err := v.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestResolveOverlays_ConfigPathsAreRelativeToConfigAndContained(t *testing.T) {
	dir := t.TempDir()
	v := loadTestConfig(t, dir, "overlays:\n  - fixes/overlay.yaml\n")
	got, err := resolveOverlays(v, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	realDir, _ := filepath.EvalSymlinks(dir)
	if len(got) != 1 || got[0] != filepath.Join(realDir, "fixes", "overlay.yaml") {
		t.Errorf("resolved = %v, want the path next to the config file", got)
	}

	v = loadTestConfig(t, dir, "overlays:\n  - ../outside.yaml\n")
	if _, err := resolveOverlays(v, nil, false); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Errorf("err = %v, want a refusal for a path outside the config directory", err)
	}

	// Symlinks out of the directory, to a file that exists and to one that
	// doesn't. Creating them needs privileges on some Windows setups.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "real.yaml"), []byte("overlay: 1.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"link.yaml":     filepath.Join(outside, "real.yaml"),
		"dangling.yaml": filepath.Join(outside, "missing.yaml"),
	} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Logf("skipping %s: %v", name, err)
			continue
		}
		v = loadTestConfig(t, dir, "overlays:\n  - "+name+"\n")
		if _, err := resolveOverlays(v, nil, false); err == nil {
			t.Errorf("%s: a symlink pointing outside the config directory was accepted", name)
		}
	}

	// --overlay is the user's own choice and is used as typed.
	got, err = resolveOverlays(v, []string{"../anywhere.yaml"}, true)
	if err != nil || len(got) != 1 || got[0] != "../anywhere.yaml" {
		t.Errorf("flag overlays = %v, %v", got, err)
	}
}
