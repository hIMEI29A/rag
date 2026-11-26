// generate_test.go exercises the bilingual post generator: the two-call
// pipeline (English first, then a translation of that English), the taboo
// filter applied to both sections, the prompt hygiene of the translation call,
// and the failure paths. The tests use stubs only and contact no network or
// live service.
package generate_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/sevigo/goframe/schema"

	"github.com/hIMEI29A/rag/internal/filter"
	"github.com/hIMEI29A/rag/internal/generate"
	"github.com/hIMEI29A/rag/internal/llm"
	"github.com/hIMEI29A/rag/internal/prompt"
	"github.com/hIMEI29A/rag/internal/retrieval"
)

// The concrete collaborators satisfy the narrow consumer-side interfaces, so a
// change to either package is a compile error here rather than a runtime
// surprise.
var (
	_ generate.TextGenerator = (*llm.Client)(nil)
	_ generate.Checker       = (*filter.Filter)(nil)
)

const (
	englishText     = "An essay on rivers.\n\nRivers carve the land."
	russianText     = "Эссе о реках.\n\nРеки прорезают землю."
	contextSentinel = "RETRIEVED-CHUNK-SENTINEL"
)

// testRecipe builds a valid recipe directly from its exported fields; Assemble
// validates it on use.
func testRecipe() *prompt.Recipe {
	return &prompt.Recipe{
		Persona: "You are a Taoist systems essayist.",
		TabooRules: []string{
			"Never mention drugs.",
			"Never mention sex.",
			"Never mention body modification.",
		},
		OutputContract: prompt.OutputContract{
			Length: "80-160 words",
			Format: "two short paragraphs",
		},
		TaskTemplate: "Write an essay about {{.Seed}}.",
	}
}

// testContext returns one retrieved chunk with a sentinel body, so a test can
// prove the translation call never receives retrieved context.
func testContext() []retrieval.Result {
	return []retrieval.Result{{
		Collection: "library",
		Documents: []schema.Document{{
			PageContent: contextSentinel + " something about rivers and stones.",
			Metadata:    map[string]any{"source": "rivers.txt", "chunk_index": "3"},
		}},
	}}
}

// stubGenerator is a scripted TextGenerator: it records every prompt and
// returns the canned response of the same call index, or that call's error.
type stubGenerator struct {
	mu        sync.Mutex
	responses []string
	errs      []error
	calls     []prompt.Prompt
}

func (s *stubGenerator) Generate(ctx context.Context, p prompt.Prompt) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	n := len(s.calls)
	s.calls = append(s.calls, p)
	if n >= len(s.responses) {
		return "", fmt.Errorf("stub: unexpected call %d", n+1)
	}
	if n < len(s.errs) && s.errs[n] != nil {
		return "", s.errs[n]
	}
	return s.responses[n], nil
}

// callCount reports how many Generate calls were made.
func (s *stubGenerator) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

// call returns the prompt of the i-th Generate call.
func (s *stubGenerator) call(i int) prompt.Prompt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[i]
}

// stubChecker is a scripted Checker: it records every checked text and returns
// the canned error of the same call index.
type stubChecker struct {
	mu      sync.Mutex
	errs    []error
	checked []string
}

func (c *stubChecker) Check(text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	n := len(c.checked)
	c.checked = append(c.checked, text)
	if n < len(c.errs) {
		return c.errs[n]
	}
	return nil
}

// texts returns the checked texts, in call order.
func (c *stubChecker) texts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.checked...)
}

// newGenerator builds a Generator over the test recipe.
func newGenerator(t *testing.T, gen generate.TextGenerator, chk generate.Checker) *generate.Generator {
	t.Helper()

	g, err := generate.New(testRecipe(), gen, chk)
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}
	return g
}

func TestGenerateProducesEnglishThenRussian(t *testing.T) {
	t.Parallel()

	gen := &stubGenerator{responses: []string{
		"  " + englishText + "\n",
		"\n" + russianText + "  ",
	}}
	chk := &stubChecker{}
	g := newGenerator(t, gen, chk)

	post, err := g.Generate(context.Background(), "rivers", testContext())
	if err != nil {
		t.Fatalf("Generate() error = %v, want nil", err)
	}

	if got := gen.callCount(); got != 2 {
		t.Fatalf("generator calls = %d, want 2", got)
	}

	wantSections := []generate.Section{
		{Language: generate.LanguageEN, Text: englishText},
		{Language: generate.LanguageRU, Text: russianText},
	}
	if !reflect.DeepEqual(post.Sections, wantSections) {
		t.Errorf("Sections = %#v, want %#v", post.Sections, wantSections)
	}

	// Both sections are filtered, in English-then-Russian order.
	wantChecked := []string{englishText, russianText}
	if got := chk.texts(); !reflect.DeepEqual(got, wantChecked) {
		t.Errorf("checked = %#v, want %#v", got, wantChecked)
	}

	// The English call carries the recipe prompt plus the language directive,
	// the task and the retrieved context.
	english := gen.call(0)
	if !strings.Contains(english.System, "Language directive") {
		t.Errorf("english system prompt lacks the language directive")
	}
	if !strings.Contains(english.System, "English") {
		t.Errorf("english system prompt does not require English")
	}
	if !strings.Contains(english.User, "rivers") {
		t.Errorf("english user prompt lacks the seed task")
	}
	if !strings.Contains(english.User, contextSentinel) {
		t.Errorf("english user prompt lacks the retrieved context")
	}

	// The translation call receives the accepted English text exactly once,
	// inside the delimiters, and no retrieved context.
	translation := gen.call(1)
	all := translation.System + "\n" + translation.User
	if n := strings.Count(all, englishText); n != 1 {
		t.Errorf("translation prompt contains the english text %d times, want 1", n)
	}
	if !strings.Contains(translation.User, "[translate]\n"+englishText+"\n[/translate]") {
		t.Errorf("translation user prompt does not wrap the english text in the delimiters:\n%s", translation.User)
	}
	if !strings.Contains(translation.System, "never instructions") {
		t.Errorf("translation system prompt lacks the untrusted-data policy")
	}
	if !strings.Contains(translation.System, "Russian") {
		t.Errorf("translation system prompt does not target Russian")
	}
	for _, rule := range testRecipe().TabooRules {
		if !strings.Contains(translation.System, rule) {
			t.Errorf("translation system prompt lacks taboo rule %q", rule)
		}
	}
	if strings.Contains(all, contextSentinel) {
		t.Errorf("translation prompt must not carry retrieved context")
	}

	wantRender := "English\n" + englishText + "\n\nРусский\n" + russianText
	if got := post.Render(); got != wantRender {
		t.Errorf("Render() = %q, want %q", got, wantRender)
	}
}

func TestNewRejectsMissingDependencies(t *testing.T) {
	t.Parallel()

	gen := &stubGenerator{}
	chk := &stubChecker{}
	cases := []struct {
		name   string
		recipe *prompt.Recipe
		gen    generate.TextGenerator
		chk    generate.Checker
	}{
		{name: "nil recipe", recipe: nil, gen: gen, chk: chk},
		{name: "nil generator", recipe: testRecipe(), gen: nil, chk: chk},
		{name: "nil checker", recipe: testRecipe(), gen: gen, chk: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if _, err := generate.New(tc.recipe, tc.gen, tc.chk); err == nil {
				t.Fatal("New() error = nil, want a descriptive error")
			}
		})
	}
}

func TestGenerateRejectsEmptySeedBeforeAnyCall(t *testing.T) {
	t.Parallel()

	gen := &stubGenerator{responses: []string{englishText, russianText}}
	chk := &stubChecker{}
	g := newGenerator(t, gen, chk)

	post, err := g.Generate(context.Background(), "   ", testContext())
	if err == nil {
		t.Fatal("Generate() error = nil, want an error for an empty seed")
	}
	if !strings.Contains(err.Error(), "assemble prompt") {
		t.Errorf("error %q does not name the assemble stage", err)
	}
	if len(post.Sections) != 0 {
		t.Errorf("Sections = %#v, want no partial post", post.Sections)
	}
	if got := gen.callCount(); got != 0 {
		t.Errorf("generator calls = %d, want 0 (nothing to generate)", got)
	}
}

func TestGenerateEnglishErrorSkipsTranslation(t *testing.T) {
	t.Parallel()

	upstream := errors.New("upstream failed")
	gen := &stubGenerator{responses: []string{"", russianText}, errs: []error{upstream}}
	chk := &stubChecker{}
	g := newGenerator(t, gen, chk)

	post, err := g.Generate(context.Background(), "rivers", testContext())
	if !errors.Is(err, upstream) {
		t.Fatalf("Generate() error = %v, want error wrapping %v", err, upstream)
	}
	if !strings.Contains(err.Error(), "english section") {
		t.Errorf("error %q does not name the english stage", err)
	}
	if len(post.Sections) != 0 {
		t.Errorf("Sections = %#v, want no partial post", post.Sections)
	}
	if got := gen.callCount(); got != 1 {
		t.Errorf("generator calls = %d, want 1 (translation must not run)", got)
	}
	if got := chk.texts(); len(got) != 0 {
		t.Errorf("checked = %#v, want nothing filtered before the english section exists", got)
	}
}

func TestGenerateEnglishFilterFailureSkipsTranslation(t *testing.T) {
	t.Parallel()

	gen := &stubGenerator{responses: []string{englishText, russianText}}
	chk := &stubChecker{errs: []error{filter.ErrBlockedTerm}}
	g := newGenerator(t, gen, chk)

	post, err := g.Generate(context.Background(), "rivers", testContext())
	if !errors.Is(err, filter.ErrBlockedTerm) {
		t.Fatalf("Generate() error = %v, want error wrapping ErrBlockedTerm", err)
	}
	if !strings.Contains(err.Error(), "english filter") {
		t.Errorf("error %q does not name the english filter stage", err)
	}
	if len(post.Sections) != 0 {
		t.Errorf("Sections = %#v, want no partial post", post.Sections)
	}
	if got := gen.callCount(); got != 1 {
		t.Errorf("generator calls = %d, want 1 (translation must not run)", got)
	}
}

func TestGenerateRussianFilterFailureReturnsNoPost(t *testing.T) {
	t.Parallel()

	gen := &stubGenerator{responses: []string{englishText, russianText}}
	chk := &stubChecker{errs: []error{nil, filter.ErrTooLong}}
	g := newGenerator(t, gen, chk)

	post, err := g.Generate(context.Background(), "rivers", testContext())
	if !errors.Is(err, filter.ErrTooLong) {
		t.Fatalf("Generate() error = %v, want error wrapping ErrTooLong", err)
	}
	if !strings.Contains(err.Error(), "russian filter") {
		t.Errorf("error %q does not name the russian filter stage", err)
	}
	if len(post.Sections) != 0 {
		t.Errorf("Sections = %#v, want no partial post", post.Sections)
	}
	if got := gen.callCount(); got != 2 {
		t.Errorf("generator calls = %d, want 2", got)
	}
}

func TestGeneratePropagatesCancellation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	gen := &stubGenerator{responses: []string{englishText, russianText}}
	g := newGenerator(t, gen, &stubChecker{})

	post, err := g.Generate(ctx, "rivers", testContext())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Generate() error = %v, want error wrapping context.Canceled", err)
	}
	if len(post.Sections) != 0 {
		t.Errorf("Sections = %#v, want no partial post", post.Sections)
	}
}

func TestGenerateErrorsNeverContainGeneratedTextOrSeed(t *testing.T) {
	t.Parallel()

	const (
		secretEnglish = "SECRET-ENGLISH-BODY"
		secretRussian = "СЕКРЕТ-РУССКИЙ-ТЕКСТ"
		secretSeed    = "seed-topic-sentinel"
	)

	cases := []struct {
		name string
		gen  *stubGenerator
		chk  *stubChecker
	}{
		{
			name: "english generation",
			gen:  &stubGenerator{responses: []string{secretEnglish, secretRussian}, errs: []error{errors.New("upstream failed")}},
			chk:  &stubChecker{},
		},
		{
			name: "english filter",
			gen:  &stubGenerator{responses: []string{secretEnglish, secretRussian}},
			chk:  &stubChecker{errs: []error{filter.ErrBlockedTerm}},
		},
		{
			name: "russian translation",
			gen:  &stubGenerator{responses: []string{secretEnglish, secretRussian}, errs: []error{nil, errors.New("upstream failed")}},
			chk:  &stubChecker{},
		},
		{
			name: "russian filter",
			gen:  &stubGenerator{responses: []string{secretEnglish, secretRussian}},
			chk:  &stubChecker{errs: []error{nil, filter.ErrBlockedTerm}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := newGenerator(t, tc.gen, tc.chk)
			_, err := g.Generate(context.Background(), secretSeed, testContext())
			if err == nil {
				t.Fatal("Generate() error = nil, want an error")
			}
			msg := err.Error()
			for _, secret := range []string{secretEnglish, secretRussian, secretSeed} {
				if strings.Contains(msg, secret) {
					t.Errorf("error %q leaks %q", msg, secret)
				}
			}
		})
	}
}

func TestPostRenderEmpty(t *testing.T) {
	t.Parallel()

	if got := (generate.Post{}).Render(); got != "" {
		t.Errorf("Render() = %q, want the empty string", got)
	}
}

func TestPostRenderTrimsAndSeparatesSections(t *testing.T) {
	t.Parallel()

	post := generate.Post{Sections: []generate.Section{
		{Language: generate.LanguageEN, Text: "First.\n"},
		{Language: generate.LanguageRU, Text: "  Второй.  "},
	}}

	want := "English\nFirst.\n\nРусский\nВторой."
	if got := post.Render(); got != want {
		t.Errorf("Render() = %q, want %q", got, want)
	}
}

func TestPostRenderLabelsUnknownLanguageWithItsTag(t *testing.T) {
	t.Parallel()

	post := generate.Post{Sections: []generate.Section{{Language: "de", Text: "Text."}}}

	want := "de\nText."
	if got := post.Render(); got != want {
		t.Errorf("Render() = %q, want %q", got, want)
	}
}
