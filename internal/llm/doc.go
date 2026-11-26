// Package llm is the provider-agnostic inference client of the publishing bot.
//
// It speaks the OpenAI chat-completions wire format over HTTP, so any
// OpenAI-compatible provider — a Gemini-compatibility endpoint, Groq, OpenRouter
// and others — works by configuration alone. The caller supplies the base URL,
// the model name and the API key at construction; no provider or model is
// compiled in.
//
// Generate sends the system and user prompts assembled by internal/prompt and
// returns the generated text. The API key is supplied from configuration, is
// sent only in the Authorization header, and is never logged or included in an
// error (constitution XV). The HTTP client is injected, so tests run against an
// httptest server and no live provider is contacted (constitution II).
package llm
