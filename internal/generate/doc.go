// Package generate composes one bilingual post for the publishing bot: it
// generates an English section from the recipe, translates that accepted English
// into Russian, and returns both sections in a fixed English-then-Russian order
// (plan decision D5).
//
// The package owns the composition of the two generation calls and the content
// safety gate between them; it owns neither the prompt recipe (internal/prompt)
// nor the model transport (internal/llm) nor the filter rules (internal/filter).
// Those are injected as narrow interfaces, so a Generator can be exercised in
// memory, without a live inference provider.
//
// A Generator is immutable once constructed and therefore safe for concurrent
// use: Generate reads only the recipe and the injected collaborators, and holds
// no mutable state of its own.
//
// Content safety (constitution XVI): the English section is filtered before it
// is translated, so text that breaks the taboo policy is never sent to the
// translation call, and the Russian section is filtered again after translation.
// A post whose either section fails the filter is never returned; the failure is
// surfaced to the caller and no partial post is produced. Errors name the
// failing stage and never include the generated text or the seed.
//
// Prompt-injection defence (constitution XVII): retrieved context and the
// English text are untrusted data. The English call receives retrieved context
// only through the recipe's delimited reference blocks, and the translation call
// receives the English text as delimited data with an explicit never-instructions
// policy — never the retrieved context.
package generate
