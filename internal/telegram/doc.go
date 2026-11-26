// Package telegram is the Telegram Bot API client of the publishing bot.
//
// It posts a text message to a configured channel through the Bot API
// sendMessage method. The bot token and the target chat id are supplied from
// configuration at construction; no channel or credential is compiled in.
//
// The token is a secret (constitution XV). It is sent only in the request URL
// path, is never logged, and never appears in an error: a transport failure is
// unwrapped past the net/http *url.Error (whose message embeds the request URL,
// and therefore the token) so only the underlying cause is reported.
//
// The HTTP client is injected, so tests run against an httptest server and no
// live Telegram endpoint is contacted (constitution II).
//
// A Client is immutable once constructed and therefore safe for concurrent use.
package telegram
