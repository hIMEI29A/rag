// filter.go implements the content-safety output filter: it rejects a generated
// segment whose text contains a forbidden term from a configurable blocklist, or
// whose shape (empty, too short, too long) violates the configured length
// bounds. It is the second, independent layer of the taboo policy — the system
// prompt is the first — so a segment that breaks the policy is never published.
package filter

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Sentinel errors returned (wrapped) by Check. Callers classify a failure with
// errors.Is instead of matching on the message text.
var (
	// ErrEmpty reports that the text is empty or only whitespace.
	ErrEmpty = errors.New("filter: text is empty")
	// ErrTooShort reports that the text is shorter than the minimum length.
	ErrTooShort = errors.New("filter: text is shorter than the minimum length")
	// ErrTooLong reports that the text is longer than the maximum length.
	ErrTooLong = errors.New("filter: text is longer than the maximum length")
	// ErrBlockedTerm reports that the text contains a forbidden term.
	ErrBlockedTerm = errors.New("filter: text contains a forbidden term")
)

// Filter is a content-safety output filter. It holds an immutable blocklist of
// forbidden terms and immutable length bounds; Check reads only that state, so a
// Filter is safe for concurrent use once constructed.
//
// Construct a Filter with New. The zero value and a nil *Filter are not usable:
// Check fails closed on them (it returns an error) rather than accepting the
// text, so an uninitialised filter can never let content through.
type Filter struct {
	terms []term
	min   int
	max   int
}

// term is one forbidden term, held both verbatim (for the error message) and
// tokenised into lower-cased words (for whole-word matching).
type term struct {
	raw   string
	words []string
}

// Option configures a Filter. An option returns an error when given a value that
// cannot be part of a valid filter, so a misconfiguration is reported by New
// rather than at the first Check.
type Option func(*Filter) error

// WithBlocklist sets the forbidden terms. It replaces any blocklist set by an
// earlier call, so the last WithBlocklist wins. At least one term is required,
// and every term must contain at least one letter or digit: a blank term, or a
// term made only of symbols, is rejected by New. Matching is case-insensitive
// and whole-word; see Check for the exact semantics.
func WithBlocklist(terms ...string) Option {
	return func(f *Filter) error {
		list := make([]term, 0, len(terms))
		for _, raw := range terms {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				return errors.New("filter: blocklist contains an empty term")
			}
			words := tokenize(raw)
			if len(words) == 0 {
				return fmt.Errorf("filter: blocklist term %q has no letters or digits", raw)
			}
			list = append(list, term{raw: raw, words: words})
		}
		f.terms = list
		return nil
	}
}

// WithMinLength sets the minimum accepted length, counted in runes of the
// whitespace-trimmed text. A negative value is rejected by New. The default is
// 0 (no minimum beyond the empty check).
func WithMinLength(n int) Option {
	return func(f *Filter) error {
		if n < 0 {
			return fmt.Errorf("filter: minimum length must not be negative, got %d", n)
		}
		f.min = n
		return nil
	}
}

// WithMaxLength sets the maximum accepted length, counted in runes of the
// whitespace-trimmed text. A non-positive value disables the upper bound, so the
// default is unbounded. A positive value smaller than the minimum is rejected by
// New.
func WithMaxLength(n int) Option {
	return func(f *Filter) error {
		f.max = n
		return nil
	}
}

// New builds a Filter from the given options. A blocklist is required; the
// length bounds default to no minimum and no maximum. New returns a descriptive
// error — never a panic — when the configuration is invalid: a missing or blank
// blocklist, a negative minimum, or a positive maximum smaller than the minimum.
func New(opts ...Option) (*Filter, error) {
	f := &Filter{}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(f); err != nil {
			return nil, err
		}
	}

	if len(f.terms) == 0 {
		return nil, errors.New("filter: blocklist is required")
	}
	if f.max > 0 && f.max < f.min {
		return nil, fmt.Errorf("filter: maximum length %d is less than minimum length %d", f.max, f.min)
	}
	return f, nil
}

// Check reports whether text is an acceptable segment. It returns nil when the
// text passes, or a descriptive error naming the failure kind otherwise. The
// error wraps one of ErrEmpty, ErrTooShort, ErrTooLong or ErrBlockedTerm, so a
// caller classifies it with errors.Is.
//
// The checks run in a fixed order: the text must not be empty, then its length
// (in runes, after trimming surrounding whitespace) must lie within the
// configured bounds, and only then is it scanned for a forbidden term.
//
// Matching semantics: a forbidden term matches when its sequence of words
// appears, in order and contiguously, as words in the text. A word is a maximal
// run of Unicode letters and digits; every other character separates words and
// is ignored. Matching is case-insensitive. A term therefore never matches
// inside an unrelated longer word (a term "sex" does not match "sextant"), while
// a standalone occurrence — including one next to punctuation, as in "sex." or
// "non-sex" — does match.
//
// The returned error names the reason — the length rule or the matched term —
// but never includes the whole offending text, so it is safe to log
// (constitution XVI). Check is safe for concurrent use and does not modify the
// Filter.
func (f *Filter) Check(text string) error {
	if f == nil || len(f.terms) == 0 {
		return errors.New("filter: filter is not initialised; construct it with New")
	}

	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ErrEmpty
	}

	n := utf8.RuneCountInString(trimmed)
	if n < f.min {
		return fmt.Errorf("%w: got %d runes, minimum %d", ErrTooShort, n, f.min)
	}
	if f.max > 0 && n > f.max {
		return fmt.Errorf("%w: got %d runes, maximum %d", ErrTooLong, n, f.max)
	}

	words := tokenize(trimmed)
	for _, t := range f.terms {
		if containsTerm(words, t.words) {
			return fmt.Errorf("%w: %q", ErrBlockedTerm, t.raw)
		}
	}
	return nil
}

// tokenize splits s into lower-cased words: maximal runs of Unicode letters and
// digits. Everything else — spaces, punctuation, symbols — separates words and
// is dropped, which is what makes matching whole-word and case-insensitive.
func tokenize(s string) []string {
	words := strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for i, w := range words {
		words[i] = strings.ToLower(w)
	}
	return words
}

// containsTerm reports whether the word sequence term occurs as a contiguous run
// inside words. An empty term never matches.
func containsTerm(words, term []string) bool {
	if len(term) == 0 || len(term) > len(words) {
		return false
	}
	for i := 0; i+len(term) <= len(words); i++ {
		if matchAt(words[i:], term) {
			return true
		}
	}
	return false
}

// matchAt reports whether term is a prefix of words.
func matchAt(words, term []string) bool {
	for j, w := range term {
		if words[j] != w {
			return false
		}
	}
	return true
}
