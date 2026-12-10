package analyzer

import (
	"fmt"
	"strings"

	"github.com/devenock/specyl/pkg/models"
)

// ConfigError is an analysis failure caused by the configuration rather than
// the code, such as a declared type that doesn't exist.
type ConfigError struct{ Err error }

func (e *ConfigError) Error() string { return e.Err.Error() }
func (e *ConfigError) Unwrap() error { return e.Err }

// typeByKey finds the type named by <import path>.<Name>, in the project or
// in a dependency package.
func (a *Analyzer) typeByKey(key string) *typeInfo {
	dot := strings.LastIndex(key, ".")
	if dot <= 0 {
		return nil
	}
	ipath, name := key[:dot], key[dot+1:]
	dir, inProject := a.proj.importDir(ipath)
	if !inProject && a.proj.module == "" {
		dir, inProject = ipath, true
	}
	if !inProject {
		if a.proj.ext == nil {
			return nil
		}
		if dir = a.proj.ext.load(a.proj, ipath); dir == "" {
			return nil
		}
	}
	for _, ti := range a.proj.types[name] {
		if ti.file.dir == dir && !ti.local {
			return ti
		}
	}
	return nil
}

// applyErrorResponse gives every 4xx/5xx body whose shape couldn't be inferred
// the error_response type. Inferred bodies and bodyless responses are left alone.
func (a *Analyzer) applyErrorResponse() error {
	cfg := a.config.ErrorResponse
	if cfg.Type == "" {
		return nil
	}
	ti := a.typeByKey(cfg.Type)
	if ti == nil {
		return &ConfigError{fmt.Errorf("error_response: type %s not found (check the import path and that the package is downloaded: go mod download)", cfg.Type)}
	}
	schema := a.namedTypeSchema(ti, 0)
	mediaType := cfg.MediaType
	if mediaType == "" {
		mediaType = "application/json"
	}
	for i := range a.endpoints {
		for code, r := range a.endpoints[i].Responses {
			if code < 400 || len(r.Content) == 0 {
				continue
			}
			replaced := false
			for mt, c := range r.Content {
				if isUnknownSchema(c.Schema) {
					delete(r.Content, mt)
					replaced = true
				}
			}
			if replaced {
				r.Content[mediaType] = models.Content{Schema: schema}
				a.endpoints[i].Responses[code] = r
			}
		}
	}
	return nil
}

// isUnknownSchema reports a schema that says nothing about the body ({}).
func isUnknownSchema(s models.Schema) bool {
	return isEmptySchema(s) && s.AdditionalProperties == nil && len(s.Enum) == 0
}
