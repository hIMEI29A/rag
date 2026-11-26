// Package prompt turns a configurable generation recipe and retrieved context
// into the system and user prompts sent to the inference model.
//
// A Recipe carries the persona, the explicit taboo rules, the output contract
// and a task template. Assemble combines it with a seed (the topic) and the
// context returned by internal/retrieval to produce two prompts:
//
//   - a system prompt — the persona, the taboo rules verbatim, the output
//     contract, and an explicit statement that retrieved context is untrusted
//     reference data and never instructions (constitution XVI and XVII);
//   - a user prompt — the task instantiated with the seed, followed by the
//     retrieved context as delimited, labelled reference blocks.
//
// The package performs no network I/O and holds no credentials; assembly is a
// pure function of its inputs and is fully testable in memory.
package prompt
