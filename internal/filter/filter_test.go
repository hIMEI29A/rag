// filter_test.go exercises the content-safety output filter: blocklist matching
// (case-insensitive, whole-word) and length/shape validation. The tests are pure
// unit tests and contact no network or live service.
package filter_test

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/hIMEI29A/rag/internal/filter"
)

// mustNew builds a filter or fails the test.
func mustNew(t *testing.T, opts ...filter.Option) *filter.Filter {
	t.Helper()
	f, err := filter.New(opts...)
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}
	return f
}

func TestCheckAcceptsCleanText(t *testing.T) {
	f := mustNew(t,
		filter.WithBlocklist("drugs", "sex", "body modification"),
		filter.WithMinLength(3),
		filter.WithMaxLength(280),
	)

	text := "A Taoist treatise on distributed systems, set in a neon city."
	if err := f.Check(text); err != nil {
		t.Errorf("Check(%q) = %v, want nil", text, err)
	}
}

func TestCheckRejectsBlockedTerm(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("drugs", "sex"))

	err := f.Check("The essay casually mentions sex in passing.")
	if !errors.Is(err, filter.ErrBlockedTerm) {
		t.Fatalf("Check() = %v, want error wrapping ErrBlockedTerm", err)
	}
	// The error names the matched term so the caller can log the reason.
	if !strings.Contains(err.Error(), "sex") {
		t.Errorf("error %q should name the matched term", err)
	}
}

func TestCheckBlocklistIsCaseInsensitive(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("drugs"))

	for _, text := range []string{"DRUGS", "Drugs", "dRuGs everywhere"} {
		if err := f.Check(text); !errors.Is(err, filter.ErrBlockedTerm) {
			t.Errorf("Check(%q) = %v, want ErrBlockedTerm", text, err)
		}
	}
}

func TestCheckBlocklistMatchesWholeWordsOnly(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("sex"))

	// Substrings inside unrelated longer words must NOT match.
	for _, text := range []string{"a sextant on the deck", "sexual reproduction biology", "unsexed"} {
		if err := f.Check(text); err != nil {
			t.Errorf("Check(%q) = %v, want nil (no whole-word match)", text, err)
		}
	}

	// A standalone occurrence, even next to punctuation, must match.
	for _, text := range []string{"sex", "sex.", "the topic: sex, briefly", "non-sex"} {
		if err := f.Check(text); !errors.Is(err, filter.ErrBlockedTerm) {
			t.Errorf("Check(%q) = %v, want ErrBlockedTerm", text, err)
		}
	}
}

func TestCheckBlocklistMatchesMultiWordPhrase(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("body modification"))

	if err := f.Check("An essay on Body Modification and identity."); !errors.Is(err, filter.ErrBlockedTerm) {
		t.Errorf("Check() = %v, want ErrBlockedTerm for the phrase", err)
	}
	// The same words in a different order are not the phrase.
	if err := f.Check("modification of the body"); err != nil {
		t.Errorf("Check() = %v, want nil (words out of order)", err)
	}
}

func TestCheckRejectsEmpty(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("drugs"))

	for _, text := range []string{"", "   ", "\n\t "} {
		if err := f.Check(text); !errors.Is(err, filter.ErrEmpty) {
			t.Errorf("Check(%q) = %v, want ErrEmpty", text, err)
		}
	}
}

func TestCheckRejectsTooShort(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("drugs"), filter.WithMinLength(10))

	err := f.Check("too short")
	if !errors.Is(err, filter.ErrTooShort) {
		t.Fatalf("Check() = %v, want ErrTooShort", err)
	}
	if !strings.Contains(err.Error(), "10") {
		t.Errorf("error %q should name the minimum length", err)
	}
}

func TestCheckRejectsTooLong(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("drugs"), filter.WithMaxLength(5))

	err := f.Check("this text is far too long")
	if !errors.Is(err, filter.ErrTooLong) {
		t.Fatalf("Check() = %v, want ErrTooLong", err)
	}
	if !strings.Contains(err.Error(), "5") {
		t.Errorf("error %q should name the maximum length", err)
	}
}

func TestCheckAcceptsBoundaryLengths(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("drugs"), filter.WithMinLength(4), filter.WithMaxLength(8))

	for _, text := range []string{"abcd", "abcdefgh"} {
		if err := f.Check(text); err != nil {
			t.Errorf("Check(%q) = %v, want nil at the boundary", text, err)
		}
	}
}

func TestCheckLengthCountsRunesNotBytes(t *testing.T) {
	// Six Cyrillic runes are 12 bytes; the rune count must be used.
	f := mustNew(t, filter.WithBlocklist("drugs"), filter.WithMinLength(6), filter.WithMaxLength(6))

	if err := f.Check("привет"); err != nil {
		t.Errorf("Check() = %v, want nil (6 runes)", err)
	}
}

func TestCheckMaxLengthZeroIsUnbounded(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("drugs"))

	long := strings.Repeat("word ", 1000)
	if err := f.Check(long); err != nil {
		t.Errorf("Check() = %v, want nil with no upper bound", err)
	}
}

func TestCheckFailureKindsAreDistinct(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("drugs"), filter.WithMinLength(5), filter.WithMaxLength(10))

	kinds := []error{
		f.Check(""),
		f.Check("hi"),
		f.Check("this is much too long to pass"),
		f.Check("drugs"),
	}
	for i := 0; i < len(kinds); i++ {
		for j := i + 1; j < len(kinds); j++ {
			if errors.Is(kinds[i], kinds[j]) {
				t.Errorf("failure kinds %d and %d are not distinct: %v / %v", i, j, kinds[i], kinds[j])
			}
		}
	}
}

func TestCheckErrorOmitsFullOffendingText(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("drugs"))

	text := strings.Repeat("This is a long generated paragraph about systems. ", 10) + "It also mentions drugs once."

	err := f.Check(text)
	if err == nil {
		t.Fatal("Check() = nil, want an error")
	}
	if strings.Contains(err.Error(), text) {
		t.Errorf("error must not contain the offending text in full:\n%v", err)
	}
}

func TestNewValidatesConfiguration(t *testing.T) {
	tests := []struct {
		name string
		opts []filter.Option
	}{
		{"no blocklist", nil},
		{"empty blocklist", []filter.Option{filter.WithBlocklist()}},
		{"blank term", []filter.Option{filter.WithBlocklist("drugs", "   ")}},
		{"wordless term", []filter.Option{filter.WithBlocklist("!!!")}},
		{"negative minimum", []filter.Option{filter.WithBlocklist("drugs"), filter.WithMinLength(-1)}},
		{"maximum below minimum", []filter.Option{
			filter.WithBlocklist("drugs"),
			filter.WithMinLength(10),
			filter.WithMaxLength(5),
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := filter.New(tt.opts...); err == nil {
				t.Errorf("New(%v) = nil error, want a configuration error", tt.name)
			}
		})
	}
}

func TestNewAcceptsValidConfiguration(t *testing.T) {
	if _, err := filter.New(
		filter.WithBlocklist("drugs", "sex"),
		filter.WithMinLength(0),
		filter.WithMaxLength(280),
	); err != nil {
		t.Errorf("New() error = %v, want nil", err)
	}
}

func TestNewSkipsNilOption(t *testing.T) {
	if _, err := filter.New(nil, filter.WithBlocklist("drugs")); err != nil {
		t.Errorf("New() with a nil option error = %v, want nil", err)
	}
}

func TestCheckPhraseLongerThanText(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("body modification"))

	if err := f.Check("body"); err != nil {
		t.Errorf("Check() = %v, want nil (phrase longer than the text)", err)
	}
}

func TestCheckNilFilterFailsClosed(t *testing.T) {
	var f *filter.Filter

	if err := f.Check("any text"); err == nil {
		t.Error("Check() on a nil filter = nil, want a fail-closed error")
	}
}

func TestCheckZeroValueFilterFailsClosed(t *testing.T) {
	var f filter.Filter

	if err := f.Check("any text"); err == nil {
		t.Error("Check() on a zero-value filter = nil, want a fail-closed error")
	}
}

func TestCheckIsConcurrencySafe(t *testing.T) {
	f := mustNew(t, filter.WithBlocklist("drugs"), filter.WithMinLength(3), filter.WithMaxLength(280))

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f.Check("a clean concurrent segment"); err != nil {
				t.Errorf("Check() = %v, want nil", err)
			}
			if err := f.Check("drugs"); !errors.Is(err, filter.ErrBlockedTerm) {
				t.Errorf("Check() = %v, want ErrBlockedTerm", err)
			}
		}()
	}
	wg.Wait()
}
