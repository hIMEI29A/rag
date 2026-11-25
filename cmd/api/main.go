// Command api is the Vercel Go server for the Telegram publishing bot. It
// exposes /api/post (generate + publish) and /api/webhook (incoming Telegram /
// GitHub updates).
//
// The routes are placeholders until tasks B007+ land: generation, publishing,
// HMAC verification and the shared internal/ packages they depend on. This
// binary only provides the server shell so the multi-component layout builds.
package main

import (
	"log/slog"
	"net/http"
	"os"
)

// defaultPort is used when neither PORT nor VERCEL's runtime supplies one.
const defaultPort = "3000"

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	addr := ":" + port()
	logger.Info("api server listening", "addr", addr)
	if err := http.ListenAndServe(addr, newHandler()); err != nil {
		logger.Error("api server stopped", "err", err)
		os.Exit(1)
	}
}

// port returns the listen port from PORT, falling back to defaultPort.
func port() string {
	if p := os.Getenv("PORT"); p != "" {
		return p
	}
	return defaultPort
}

// newHandler builds the api mux. /api/post and /api/webhook are placeholders
// that report 501 until the real handlers are implemented.
func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/post", notImplemented)
	mux.HandleFunc("/api/webhook", notImplemented)
	return mux
}

func notImplemented(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}
