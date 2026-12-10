package analyzer

import (
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

// sourcePos renders a position in the project as a slash-separated,
// project-relative file:line. Positions outside the project give "".
func (a *Analyzer) sourcePos(pos token.Pos) string {
	if a.fset == nil || !pos.IsValid() {
		return ""
	}
	p := a.fset.Position(pos)
	if p.Filename == "" {
		return ""
	}
	rel, err := filepath.Rel(a.config.ProjectPath, p.Filename)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(rel) + ":" + strconv.Itoa(p.Line)
}
