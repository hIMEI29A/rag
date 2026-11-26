// Package filter is the content-safety output filter of the publishing bot. It
// is the second, independent layer of the taboo policy: the first is the system
// prompt, which states the rules to the model; this layer checks the generated
// text before it is published, so a segment that breaks the policy is never
// posted (constitution XVI).
//
// A Filter holds an immutable blocklist of forbidden terms and immutable length
// bounds, and is constructed with New and functional options (WithBlocklist,
// WithMinLength, WithMaxLength). Construction validates the configuration and
// fails fast with a descriptive error, never a panic. Once constructed a Filter
// is safe for concurrent use.
//
// Check returns nil for an acceptable segment, or a descriptive error that wraps
// one of ErrEmpty, ErrTooShort, ErrTooLong or ErrBlockedTerm, so a caller can
// classify the failure with errors.Is. Blocklist matching is case-insensitive
// and whole-word. The error names the reason but never includes the whole
// offending text, so it is safe to log.
package filter
