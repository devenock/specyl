// Package prompt runs the interactive questions for specyl generate.
package prompt

import (
	"fmt"

	"github.com/devenock/specyl/pkg/config"
	"github.com/manifoldco/promptui"
)

// GetUserPreferences asks for the doc type and framework if they aren't set yet,
// then for the title, description, version, base path and output directory,
// offering the current values as defaults.
func GetUserPreferences(cfg *config.Config) error {
	fmt.Println("\nWelcome to Specyl!")

	if cfg.DocType == "" {
		docTypePrompt := promptui.Select{
			Label: "Select Documentation type",
			Items: []string{"Swagger/OpenAPI", "Postman Collection"},
		}

		_, docType, err := docTypePrompt.Run()
		if err != nil {
			return err
		}

		switch docType {
		case "Swagger/OpenAPI":
			cfg.DocType = "swagger"
		case "Postman Collection":
			cfg.DocType = "postman"
		}
	}

	if cfg.Framework == "" {
		frameworkPrompt := promptui.Select{
			Label: "Select your backend framework (or Auto-detect)",
			Items: []string{"Auto-detect", "Gin", "Echo", "Fiber", "Gorilla Mux", "Chi"},
		}

		_, framework, err := frameworkPrompt.Run()
		if err != nil {
			return err
		}

		switch framework {
		case "Gin":
			cfg.Framework = "gin"
		case "Fiber":
			cfg.Framework = "fiber"
		case "Chi":
			cfg.Framework = "chi"
		case "Echo":
			cfg.Framework = "echo"
		case "Gorilla Mux":
			cfg.Framework = "gorilla"
		default:
			cfg.Framework = ""
		}
	}

	titlePrompt := promptui.Prompt{
		Label:   "API Title",
		Default: cfg.Title,
	}
	title, err := titlePrompt.Run()
	if err != nil {
		return err
	}
	if title != "" {
		cfg.Title = title
	}

	descriptionPrompt := promptui.Prompt{
		Label:   "API Description (optional)",
		Default: cfg.Description,
	}
	description, err := descriptionPrompt.Run()
	if err != nil {
		return err
	}
	cfg.Description = description

	versionPrompt := promptui.Prompt{
		Label:   "API Version",
		Default: cfg.Version,
	}
	version, err := versionPrompt.Run()
	if err != nil {
		return err
	}
	if version != "" {
		cfg.Version = version
	}

	basePathPrompt := promptui.Prompt{
		Label:   "API Base Path (e.g., /api/v1)",
		Default: cfg.BasePath,
	}
	basePath, err := basePathPrompt.Run()
	if err != nil {
		return err
	}
	cfg.BasePath = basePath

	outputPrompt := promptui.Prompt{
		Label:   "Output Directory",
		Default: cfg.Output,
	}
	output, err := outputPrompt.Run()
	if err != nil {
		return err
	}
	if output != "" {
		cfg.Output = output
	}

	if cfg.DocType == "swagger" {
		annotationsPrompt := promptui.Select{
			Label: "Write swag annotations to handler files? (adds // @Summary etc. above each handler)",
			Items: []string{"No — docs only", "Yes — write annotations"},
		}
		_, annotationsChoice, err := annotationsPrompt.Run()
		if err != nil {
			return err
		}
		cfg.WriteAnnotations = annotationsChoice == "Yes — write annotations"
	}

	fmt.Println("\nConfiguration complete!")

	return nil
}
