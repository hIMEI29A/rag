// recipe_test.go exercises the recipe loader with in-memory inputs only, so no
// file system beyond a temporary directory and no network are required.
package prompt_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hIMEI29A/rag/internal/prompt"
)

// validRecipeJSON is a well-formed recipe used across the tests.
const validRecipeJSON = `{
  "persona": "You are a Taoist sage writing in a cyberpunk city.",
  "taboo_rules": [
    "Do not mention drugs or narcotics.",
    "Do not include sexual content.",
    "Do not discuss body modification."
  ],
  "output_contract": {
    "length": "120-200 words",
    "format": "a single plain-text paragraph, no markdown"
  },
  "task_template": "Explain {{.Seed}} as a Taoist treatise set in a cyberpunk city."
}`

func loadValid(t *testing.T) *prompt.Recipe {
	t.Helper()
	r, err := prompt.Load([]byte(validRecipeJSON))
	if err != nil {
		t.Fatalf("Load(valid recipe) error = %v, want nil", err)
	}
	return r
}

func TestLoadValidRecipe(t *testing.T) {
	r := loadValid(t)

	if r.Persona == "" {
		t.Error("persona is empty, want the recipe persona")
	}
	if len(r.TabooRules) != 3 {
		t.Errorf("taboo rules = %d, want 3", len(r.TabooRules))
	}
	if r.OutputContract.Length != "120-200 words" {
		t.Errorf("output contract length = %q, want %q", r.OutputContract.Length, "120-200 words")
	}
	if r.OutputContract.Format == "" {
		t.Error("output contract format is empty, want the recipe format")
	}
	if !strings.Contains(r.TaskTemplate, "{{.Seed}}") {
		t.Errorf("task template = %q, want it to reference {{.Seed}}", r.TaskTemplate)
	}
}

func TestLoadRejectsEmptyData(t *testing.T) {
	for _, data := range [][]byte{nil, {}, []byte("   \n\t")} {
		if _, err := prompt.Load(data); err == nil {
			t.Errorf("Load(%q) = nil error, want a descriptive error", data)
		}
	}
}

func TestLoadRejectsMalformedJSON(t *testing.T) {
	if _, err := prompt.Load([]byte(`{"persona":`)); err == nil {
		t.Fatal("Load(malformed JSON) = nil error, want a descriptive error")
	}
}

func TestLoadRejectsIncompleteRecipe(t *testing.T) {
	cases := []struct {
		name string
		json string
	}{
		{
			"empty persona",
			`{"persona":"  ","taboo_rules":["a"],"output_contract":{"length":"1","format":"f"},"task_template":"{{.Seed}}"}`,
		},
		{
			"no taboo rules",
			`{"persona":"p","taboo_rules":[],"output_contract":{"length":"1","format":"f"},"task_template":"{{.Seed}}"}`,
		},
		{
			"empty taboo rule",
			`{"persona":"p","taboo_rules":["a","  "],"output_contract":{"length":"1","format":"f"},"task_template":"{{.Seed}}"}`,
		},
		{
			"missing length",
			`{"persona":"p","taboo_rules":["a"],"output_contract":{"length":"","format":"f"},"task_template":"{{.Seed}}"}`,
		},
		{
			"missing format",
			`{"persona":"p","taboo_rules":["a"],"output_contract":{"length":"1","format":""},"task_template":"{{.Seed}}"}`,
		},
		{
			"missing task template",
			`{"persona":"p","taboo_rules":["a"],"output_contract":{"length":"1","format":"f"},"task_template":""}`,
		},
		{
			"malformed task template",
			`{"persona":"p","taboo_rules":["a"],"output_contract":{"length":"1","format":"f"},"task_template":"Explain {{.Seed"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := prompt.Load([]byte(tc.json))
			if err == nil {
				t.Fatalf("Load(%s) = nil error, want a descriptive error", tc.name)
			}
			if strings.TrimSpace(err.Error()) == "" {
				t.Error("error message is empty, want it to describe the problem")
			}
		})
	}
}

func TestLoadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recipe.json")
	if err := os.WriteFile(path, []byte(validRecipeJSON), 0o600); err != nil {
		t.Fatalf("write recipe: %v", err)
	}

	r, err := prompt.LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile error = %v, want nil", err)
	}
	if r.Persona == "" {
		t.Error("persona is empty, want the recipe persona")
	}
}

func TestLoadFileMissing(t *testing.T) {
	if _, err := prompt.LoadFile(filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Fatal("LoadFile(missing) = nil error, want a descriptive error")
	}
}
