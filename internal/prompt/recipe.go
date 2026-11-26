// recipe.go implements the Recipe type and its loaders: it decodes a recipe
// from JSON bytes or a file and validates that every field the assembler needs
// is present, so a malformed or incomplete recipe fails at load with a
// descriptive error rather than at generation time.
package prompt

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/template"
)

// taskData is the template data a task template renders against. A template
// references the seed as "{{.Seed}}", for example
// "Explain {{.Seed}} as a Taoist treatise set in a cyberpunk city.".
type taskData struct {
	Seed string
}

// OutputContract pins the required shape and size of a generated segment.
type OutputContract struct {
	// Length is the target length, for example "120-200 words".
	Length string `json:"length"`
	// Format is the required formatting, for example "a single plain-text
	// paragraph, no markdown".
	Format string `json:"format"`
}

// Recipe is a configurable generation recipe. It is immutable once loaded and
// therefore safe for concurrent use; construct it with Load or LoadFile.
type Recipe struct {
	// Persona is the system-prompt persona the model must adopt.
	Persona string `json:"persona"`
	// TabooRules are the content-safety rules stated verbatim in the system
	// prompt. At least one is required (constitution XVI).
	TabooRules []string `json:"taboo_rules"`
	// OutputContract pins the length and format of the generated segment.
	OutputContract OutputContract `json:"output_contract"`
	// TaskTemplate is the user-task instruction; it MUST reference the seed as
	// "{{.Seed}}".
	TaskTemplate string `json:"task_template"`
}

// Load decodes and validates a recipe from JSON bytes. It returns an error for
// empty data, malformed JSON, or a recipe missing any required field, and never
// panics.
func Load(data []byte) (*Recipe, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("prompt: recipe is empty")
	}

	var r Recipe
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("prompt: parse recipe: %w", err)
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	return &r, nil
}

// LoadFile reads a recipe from path and validates it. The read error is wrapped
// so the caller can tell a missing or unreadable file from an invalid recipe.
func LoadFile(path string) (*Recipe, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("prompt: read recipe: %w", err)
	}
	return Load(data)
}

// validate checks that every field the assembler depends on is present. It is
// safe to call on a nil receiver, so Assemble never panics on an unloaded
// recipe.
func (r *Recipe) validate() error {
	if r == nil {
		return errors.New("prompt: recipe is nil")
	}
	if strings.TrimSpace(r.Persona) == "" {
		return errors.New("prompt: recipe persona is empty")
	}
	if len(r.TabooRules) == 0 {
		return errors.New("prompt: recipe has no taboo rules")
	}
	for i, rule := range r.TabooRules {
		if strings.TrimSpace(rule) == "" {
			return fmt.Errorf("prompt: recipe taboo rule %d is empty", i+1)
		}
	}
	if strings.TrimSpace(r.OutputContract.Length) == "" {
		return errors.New("prompt: recipe output contract length is empty")
	}
	if strings.TrimSpace(r.OutputContract.Format) == "" {
		return errors.New("prompt: recipe output contract format is empty")
	}
	if strings.TrimSpace(r.TaskTemplate) == "" {
		return errors.New("prompt: recipe task template is empty")
	}
	if _, err := parseTask(r.TaskTemplate); err != nil {
		return err
	}
	return nil
}

// parseTask parses the task template, so a malformed template is rejected at
// load rather than at generation time.
func parseTask(tmpl string) (*template.Template, error) {
	t, err := template.New("task").Parse(tmpl)
	if err != nil {
		return nil, fmt.Errorf("prompt: parse task template: %w", err)
	}
	return t, nil
}
