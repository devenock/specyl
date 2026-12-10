package analyzer

import (
	"regexp"
	"strings"

	"github.com/devenock/specyl/pkg/models"
)

func tagFromPath(path string) string {
	path = strings.Trim(path, "/")
	if path == "" {
		return ""
	}
	for _, p := range strings.Split(path, "/") {
		if p == "" || p == "api" || strings.HasPrefix(p, "v") && len(p) <= 3 || strings.HasPrefix(p, ":") || strings.HasPrefix(p, "{") {
			continue
		}
		return p
	}
	return ""
}

// normalizeRoutePath converts any supported framework's path syntax to OpenAPI's:
// :id, :id? and *name become {id}/{name}; {id:[0-9]+} and <id:\d+> become {id}. Routes ending in an
// anonymous catch-all ("*") can't be expressed in OpenAPI and are reported as not ok.
func normalizeRoutePath(path string) (string, bool) {
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		switch {
		case seg == "*" || seg == "+":
			return "", false
		case strings.HasPrefix(seg, ":"):
			segs[i] = "{" + strings.TrimSuffix(strings.TrimPrefix(seg, ":"), "?") + "}"
		case strings.HasPrefix(seg, "*") && len(seg) > 1:
			segs[i] = "{" + seg[1:] + "}"
		case strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}"):
			name := strings.TrimSuffix(strings.TrimPrefix(seg, "{"), "}")
			if j := strings.Index(name, ":"); j >= 0 {
				name = name[:j]
			}
			segs[i] = "{" + strings.TrimSuffix(name, "...") + "}"
		case strings.HasPrefix(seg, "<") && strings.HasSuffix(seg, ">") && len(seg) > 2:
			name, _, _ := strings.Cut(seg[1:len(seg)-1], ":")
			segs[i] = "{" + name + "}"
		}
	}
	return strings.Join(segs, "/"), true
}

var pathParamBraceRe = regexp.MustCompile(`\{([^}]+)\}`)

// extractPathParams lists the {param}s of a normalized path.
func extractPathParams(path string) []models.Parameter {
	var params []models.Parameter
	seen := make(map[string]bool)
	for _, m := range pathParamBraceRe.FindAllStringSubmatch(path, -1) {
		name := m[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		params = append(params, models.Parameter{
			Name:     name,
			In:       "path",
			Required: true,
			Schema:   models.Schema{Type: "string"},
		})
	}
	return params
}

var serveMuxMultiWildcardRe = regexp.MustCompile(`\{([^{}]+)\.\.\.\}`)

// parseServeMuxPattern splits a net/http ServeMux pattern ("[METHOD ][HOST]/[PATH]", Go 1.22+) into an
// OpenAPI method and path. Patterns without a method keep the historical GET default; methods OpenAPI 3.0
// can't represent are rejected.
func parseServeMuxPattern(pattern string) (method, path string, ok bool) {
	method = "GET"
	rest := strings.TrimSpace(pattern)
	if i := strings.IndexAny(rest, " \t"); i >= 0 && !strings.Contains(rest[:i], "/") {
		method = strings.ToUpper(rest[:i])
		rest = strings.TrimLeft(rest[i:], " \t")
	}
	if _, valid := upperVerbs[method]; !valid {
		return "", "", false
	}
	slash := strings.Index(rest, "/")
	if slash < 0 {
		return "", "", false
	}
	path = rest[slash:] // drop the optional host
	path = strings.ReplaceAll(path, "{$}", "")
	path = serveMuxMultiWildcardRe.ReplaceAllString(path, "{$1}")
	if path == "" {
		path = "/"
	}
	return method, path, true
}
