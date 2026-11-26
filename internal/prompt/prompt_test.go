// prompt_test.go exercises the prompt assembler with in-memory recipes and
// context, so no live store or inference is required.
package prompt_test

import (
	"strings"
	"testing"

	"github.com/sevigo/goframe/schema"

	"github.com/hIMEI29A/rag/internal/prompt"
	"github.com/hIMEI29A/rag/internal/retrieval"
)

func TestAssembleSystemPrompt(t *testing.T) {
	r := loadValid(t)

	p, err := r.Assemble("Kubernetes", nil)
	if err != nil {
		t.Fatalf("Assemble error = %v, want nil", err)
	}

	if !strings.Contains(p.System, r.Persona) {
		t.Errorf("system prompt missing the persona %q", r.Persona)
	}
	for _, rule := range r.TabooRules {
		if !strings.Contains(p.System, rule) {
			t.Errorf("system prompt missing taboo rule verbatim: %q", rule)
		}
	}
	if !strings.Contains(p.System, r.OutputContract.Length) {
		t.Errorf("system prompt missing the output length %q", r.OutputContract.Length)
	}
	if !strings.Contains(p.System, r.OutputContract.Format) {
		t.Errorf("system prompt missing the output format %q", r.OutputContract.Format)
	}

	// The data/instruction boundary (constitution XVII) must be explicit.
	for _, want := range []string{"UNTRUSTED DATA", "reference material only"} {
		if !strings.Contains(p.System, want) {
			t.Errorf("system prompt missing the untrusted-data marker %q", want)
		}
	}
}

func TestAssembleUserPromptTaskAndContext(t *testing.T) {
	r := loadValid(t)
	context := []retrieval.Result{
		{
			Collection: "tech",
			Documents: []schema.Document{
				schema.NewDocument("tech body", map[string]any{"source": "a.md", "chunk_index": 2}),
			},
		},
	}

	p, err := r.Assemble("Kubernetes", context)
	if err != nil {
		t.Fatalf("Assemble error = %v, want nil", err)
	}

	task := "Explain Kubernetes as a Taoist treatise set in a cyberpunk city."
	if !strings.Contains(p.User, task) {
		t.Errorf("user prompt missing the instantiated task %q", task)
	}
	for _, want := range []string{"collection: tech", "source: a.md", "chunk_index: 2", "tech body"} {
		if !strings.Contains(p.User, want) {
			t.Errorf("user prompt missing the context label/content %q", want)
		}
	}
	if strings.Index(p.User, task) > strings.Index(p.User, "collection: tech") {
		t.Error("the task must precede the context blocks")
	}
}

func TestAssemblePreservesContextOrder(t *testing.T) {
	r := loadValid(t)
	context := []retrieval.Result{
		{
			Collection: "tech",
			Documents: []schema.Document{
				schema.NewDocument("first", map[string]any{"source": "a.md"}),
				schema.NewDocument("second", map[string]any{"source": "b.md"}),
			},
		},
		{
			Collection: "philo",
			Documents: []schema.Document{
				schema.NewDocument("third", map[string]any{"source": "c.md"}),
			},
		},
	}

	p, err := r.Assemble("X", context)
	if err != nil {
		t.Fatalf("Assemble error = %v, want nil", err)
	}

	last := -1
	for _, chunk := range []string{"first", "second", "third"} {
		i := strings.Index(p.User, chunk)
		if i < 0 {
			t.Fatalf("user prompt missing the context chunk %q", chunk)
		}
		if i < last {
			t.Fatalf("context chunk %q is out of order", chunk)
		}
		last = i
	}
	if strings.Index(p.User, "collection: tech") > strings.Index(p.User, "collection: philo") {
		t.Error("collections are out of order in the user prompt")
	}
}

func TestAssembleEmptyContext(t *testing.T) {
	r := loadValid(t)

	p, err := r.Assemble("X", nil)
	if err != nil {
		t.Fatalf("Assemble error = %v, want nil", err)
	}
	if !strings.Contains(p.User, "no reference context") {
		t.Errorf("user prompt = %q, want an explicit no-context marker", p.User)
	}
	if strings.Contains(p.User, "reference 1") {
		t.Error("user prompt must not contain a reference block for empty context")
	}
}

func TestAssembleEmptySeedErrors(t *testing.T) {
	r := loadValid(t)

	if _, err := r.Assemble("   ", nil); err == nil {
		t.Fatal("Assemble(empty seed) = nil error, want a descriptive error")
	}
}

func TestAssembleNilRecipeErrors(t *testing.T) {
	var r *prompt.Recipe

	if _, err := r.Assemble("seed", nil); err == nil {
		t.Fatal("Assemble on a nil recipe = nil error, want a descriptive error")
	}
}

func TestAssembleZeroRecipeErrors(t *testing.T) {
	r := &prompt.Recipe{}

	if _, err := r.Assemble("seed", nil); err == nil {
		t.Fatal("Assemble on an unloaded recipe = nil error, want a descriptive error")
	}
}
