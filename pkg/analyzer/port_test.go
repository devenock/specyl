package analyzer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectServerURL_ValidatesEnvPort(t *testing.T) {
	for env, want := range map[string]string{
		"PORT=3000\n":                "http://localhost:3000",
		"APP_PORT=\"9090\"\n":        "http://localhost:9090",
		"PORT=${PORT:-3000}\n":       "http://localhost:8080",
		"PORT=http\n":                "http://localhost:8080",
		"PORT=0\n":                   "http://localhost:8080",
		"PORT=70000\n":               "http://localhost:8080",
		"PORT=abc\nHTTP_PORT=7000\n": "http://localhost:7000",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := detectServerURL(dir); got != want {
			t.Errorf(".env %q: detectServerURL = %q, want %q", env, got, want)
		}
	}
}

func TestPortFromAddr(t *testing.T) {
	for addr, want := range map[string]string{
		":8080":          "8080",
		"0.0.0.0:3000":   "3000",
		"localhost:http": "",
		":":              "",
		"8080":           "",
		":99999":         "",
	} {
		if got := portFromAddr(addr); got != want {
			t.Errorf("portFromAddr(%q) = %q, want %q", addr, got, want)
		}
	}
}
