package analyzer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/devenock/specyl/pkg/config"
)

// largeProject generates a gin service with pkgs packages, each declaring
// perPkg handlers and as many request/response models, registered through
// route groups in a router package.
func largeProject(pkgs, perPkg int) map[string]string {
	files := map[string]string{
		"go.mod": "module example.com/big\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
	}
	var router strings.Builder
	router.WriteString("package main\n\nimport (\n\t\"github.com/gin-gonic/gin\"\n")
	for p := range pkgs {
		fmt.Fprintf(&router, "\t\"example.com/big/svc%d\"\n", p)
	}
	router.WriteString(")\n\nfunc main() {\n\tr := gin.New()\n\tapi := r.Group(\"/api\")\n")
	for p := range pkgs {
		fmt.Fprintf(&router, "\tsvc%d.Register(api.Group(\"/svc%d\"))\n", p, p)
	}
	router.WriteString("\tr.Run()\n}\n")
	files["main.go"] = router.String()

	for p := range pkgs {
		var b strings.Builder
		fmt.Fprintf(&b, "package svc%d\n\nimport (\n\t\"net/http\"\n\t\"strconv\"\n\n\t\"github.com/gin-gonic/gin\"\n)\n\n", p)
		b.WriteString("type Status string\n\nconst (\n\tStatusActive Status = \"active\"\n\tStatusClosed Status = \"closed\"\n)\n\n")
		b.WriteString("func Register(g *gin.RouterGroup) {\n")
		for h := range perPkg {
			method := []string{"GET", "POST", "PUT", "DELETE"}[h%4]
			fmt.Fprintf(&b, "\tg.%s(\"/items%d/:id\", Handle%d)\n", method, h, h)
		}
		b.WriteString("}\n\n")
		for h := range perPkg {
			fmt.Fprintf(&b, `type Request%[1]d struct {
	Name   string `+"`json:\"name\" binding:\"required,max=100\"`"+`
	Status Status `+"`json:\"status\"`"+`
	Tags   []string `+"`json:\"tags,omitempty\"`"+`
}

type Response%[1]d struct {
	ID     int        `+"`json:\"id\"`"+`
	Name   string     `+"`json:\"name\"`"+`
	Status Status     `+"`json:\"status\"`"+`
	Child  *Request%[1]d `+"`json:\"child,omitempty\"`"+`
}

// Handle%[1]d handles item %[1]d.
func Handle%[1]d(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad id"})
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	_ = limit
	var req Request%[1]d
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, Response%[1]d{ID: id, Name: req.Name})
}

`, h)
		}
		files[fmt.Sprintf("svc%d/handlers.go", p)] = b.String()
	}
	return files
}

// BenchmarkAnalyze_Large measures a 50-package, 2,000-endpoint, 4,000-model project.
// Run: go test ./pkg/analyzer -run '^$' -bench Large -benchtime 3x
func BenchmarkAnalyze_Large(b *testing.B) {
	dir := writeProject(b, largeProject(50, 40))
	cfg := &config.Config{ProjectPath: dir, DocType: "swagger", Title: "Big", Version: "1"}
	var endpoints int
	for b.Loop() {
		spec, err := NewAnalyzer(cfg).Analyze()
		if err != nil {
			b.Fatal(err)
		}
		endpoints = len(spec.Endpoints)
	}
	if endpoints != 2000 {
		b.Fatalf("endpoints = %d, want 2000", endpoints)
	}
	b.ReportMetric(float64(endpoints), "endpoints")
}
