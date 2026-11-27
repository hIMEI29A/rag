// Command api is the Vercel Go server for the Telegram publishing bot. It
// exposes /api/post (generate + publish a bilingual post, from either a generic
// seed or a GitHub release event), /api/webhook (inbound updates), both gated by
// an HMAC signature over the request body, and /api/cron (the Vercel daily
// trigger), gated by the CRON_SECRET Bearer token. The cron trigger keeps the
// Qdrant cluster alive with a cheap read and posts one rotating-seed post a day.
//
// This binary is a thin wiring layer: it reads configuration from the
// environment, constructs the shared internal/ collaborators (retrieval, prompt
// recipe, generation, content filter and Telegram), and starts the HTTP server
// built by internal/server. No business logic lives here.
//
// Secrets (WEBHOOK_SECRET, CRON_SECRET, QDRANT_API_KEY, LLM_API_KEY,
// TELEGRAM_BOT_TOKEN) are read from the environment only. A missing required
// variable is reported by name, never by value, and is never logged.
package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hIMEI29A/rag/internal/filter"
	"github.com/hIMEI29A/rag/internal/generate"
	"github.com/hIMEI29A/rag/internal/llm"
	"github.com/hIMEI29A/rag/internal/prompt"
	"github.com/hIMEI29A/rag/internal/rag"
	"github.com/hIMEI29A/rag/internal/retrieval"
	"github.com/hIMEI29A/rag/internal/server"
	"github.com/hIMEI29A/rag/internal/telegram"
)

const (
	// defaultPort is used when PORT is not set.
	defaultPort = "3000"
	// defaultEmbedModel is the free Qdrant Cloud Inference model. It MUST match
	// the model used when the collections were ingested (internal/rag's
	// defaultEmbedModel), or query and document vectors live in different
	// spaces.
	defaultEmbedModel = "intfloat/multilingual-e5-small"
	// defaultEmbedDim is the output dimension of defaultEmbedModel. It MUST
	// match the collection's vector size.
	defaultEmbedDim = 384
	// readHeaderTimeout bounds how long the server waits for request headers.
	readHeaderTimeout = 10 * time.Second
)

// requiredEnvVars and optionalEnvVars are the server's environment-variable
// contract. requiredEnvVars is the single source of truth for the variables
// loadConfig requires, in the order they are reported when missing;
// optionalEnvVars names the variables that have a default. Only names live
// here — never values. A test keeps both in sync with .env.example.
var requiredEnvVars = []string{
	"WEBHOOK_SECRET",
	"RECIPE_FILE",
	"QDRANT_HOST",
	"LLM_BASE_URL",
	"LLM_API_KEY",
	"LLM_MODEL",
	"TELEGRAM_BOT_TOKEN",
	"TELEGRAM_CHAT_ID",
	"TABOO_TERMS",
	"QDRANT_COLLECTIONS",
}

var optionalEnvVars = []string{
	"PORT",
	"EMBED_MODEL",
	"EMBED_DIM",
	"QDRANT_API_KEY",
	"LLM_PATH",
	"TELEGRAM_BASE_URL",
	"CRON_SECRET",
	"CRON_SEEDS",
}

// The concrete collaborators satisfy the narrow consumer-side interfaces, so a
// change to any of them is a compile error here rather than a runtime surprise.
var (
	_ server.Retriever   = (*retrieval.Retriever)(nil)
	_ server.Generator   = (*generate.Generator)(nil)
	_ server.Publisher   = (*telegram.Client)(nil)
	_ server.Checker     = (*filter.Filter)(nil)
	_ server.Pinger      = (*rag.Pinger)(nil)
	_ retrieval.Searcher = (*rag.CloudStore)(nil)
)

// config is the server configuration read from the environment. Secret fields
// are never logged and never echoed in an error.
type config struct {
	// port is the local listen port (PORT, default defaultPort).
	port string
	// secret is the shared HMAC key (WEBHOOK_SECRET).
	secret string
	// recipeFile is the path to the generation recipe JSON (RECIPE_FILE).
	recipeFile string
	// tabooTerms is the content-filter blocklist (TABOO_TERMS, comma-separated).
	tabooTerms []string
	// qdrantURL is the parsed Qdrant endpoint (QDRANT_HOST).
	qdrantURL *url.URL
	// qdrantKey is the Qdrant API key (QDRANT_API_KEY); it may be empty for a
	// local cluster without auth.
	qdrantKey string
	// embedModel is the Cloud Inference model (EMBED_MODEL).
	embedModel string
	// embedDim is the model dimension (EMBED_DIM); it MUST match the
	// collections.
	embedDim int
	// collections are the Qdrant collections a post is grounded in
	// (QDRANT_COLLECTIONS, comma-separated).
	collections []string
	// llmBaseURL, llmAPIKey and llmModel configure the inference client
	// (LLM_BASE_URL, LLM_API_KEY, LLM_MODEL).
	llmBaseURL string
	llmAPIKey  string
	llmModel   string
	// llmPath optionally overrides the chat-completions path (LLM_PATH).
	llmPath string
	// telegramToken, telegramChatID configure the Bot API client
	// (TELEGRAM_BOT_TOKEN, TELEGRAM_CHAT_ID).
	telegramToken  string
	telegramChatID string
	// telegramBaseURL optionally overrides the Bot API origin
	// (TELEGRAM_BASE_URL), for tests.
	telegramBaseURL string
	// cronSecret is the Bearer secret Vercel sends on the daily cron trigger
	// (CRON_SECRET). It may be empty, in which case the cron endpoint rejects
	// every request.
	cronSecret string
	// cronSeeds are the seeds the daily cron rotates through (CRON_SEEDS,
	// comma-separated).
	cronSeeds []string
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	if err := run(logger); err != nil {
		logger.Error("api server stopped", "err", err)
		os.Exit(1)
	}
}

// run loads the configuration, builds the handler and serves it until the
// process is stopped. It returns an error rather than exiting, so main owns the
// exit.
func run(logger *slog.Logger) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	handler, err := buildHandler(cfg, logger)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              ":" + cfg.port,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
	}
	logger.Info("api server listening", "addr", srv.Addr)
	return srv.ListenAndServe()
}

// loadConfig reads the configuration from the environment. It reports every
// missing required variable by name in one error — never its value — so a
// misconfigured deployment fails fast at startup.
func loadConfig() (*config, error) {
	cfg := &config{
		port:            getenvDefault("PORT", defaultPort),
		secret:          os.Getenv("WEBHOOK_SECRET"),
		recipeFile:      os.Getenv("RECIPE_FILE"),
		tabooTerms:      splitCSV(os.Getenv("TABOO_TERMS")),
		qdrantKey:       os.Getenv("QDRANT_API_KEY"),
		embedModel:      getenvDefault("EMBED_MODEL", defaultEmbedModel),
		embedDim:        envInt("EMBED_DIM", defaultEmbedDim),
		collections:     splitCSV(os.Getenv("QDRANT_COLLECTIONS")),
		llmBaseURL:      os.Getenv("LLM_BASE_URL"),
		llmAPIKey:       os.Getenv("LLM_API_KEY"),
		llmModel:        os.Getenv("LLM_MODEL"),
		llmPath:         os.Getenv("LLM_PATH"),
		telegramToken:   os.Getenv("TELEGRAM_BOT_TOKEN"),
		telegramChatID:  os.Getenv("TELEGRAM_CHAT_ID"),
		telegramBaseURL: os.Getenv("TELEGRAM_BASE_URL"),
		cronSecret:      os.Getenv("CRON_SECRET"),
		cronSeeds:       splitCSV(os.Getenv("CRON_SEEDS")),
	}

	if missing := missingEnv(cfg); len(missing) > 0 {
		return nil, fmt.Errorf("config: missing required environment variables: %s", strings.Join(missing, ", "))
	}

	qdrantURL, err := url.Parse(normalizeQdrantURL(os.Getenv("QDRANT_HOST")))
	if err != nil {
		return nil, fmt.Errorf("config: parse QDRANT_HOST: %w", err)
	}
	cfg.qdrantURL = qdrantURL

	return cfg, nil
}

// missingEnv returns the required variables whose effective value is blank,
// preserving the order of requiredEnvVars. The two list-valued variables are
// checked through their parsed form — a value made only of separators counts as
// unset — while every other variable is read straight from the environment. It
// returns names only, never values.
func missingEnv(cfg *config) []string {
	var missing []string
	for _, name := range requiredEnvVars {
		var set bool
		switch name {
		case "TABOO_TERMS":
			set = len(cfg.tabooTerms) > 0
		case "QDRANT_COLLECTIONS":
			set = len(cfg.collections) > 0
		default:
			set = strings.TrimSpace(os.Getenv(name)) != ""
		}
		if !set {
			missing = append(missing, name)
		}
	}
	return missing
}

// buildHandler constructs the HTTP handler and every collaborator it needs from
// the configuration. It performs no network I/O: clients are created, not
// called, so a misconfiguration is reported before the server accepts traffic.
func buildHandler(cfg *config, logger *slog.Logger) (http.Handler, error) {
	recipe, err := prompt.LoadFile(cfg.recipeFile)
	if err != nil {
		return nil, fmt.Errorf("build recipe: %w", err)
	}

	checker, err := filter.New(filter.WithBlocklist(cfg.tabooTerms...))
	if err != nil {
		return nil, fmt.Errorf("build filter: %w", err)
	}

	llmOpts := []llm.Option{
		llm.WithBaseURL(cfg.llmBaseURL),
		llm.WithAPIKey(cfg.llmAPIKey),
		llm.WithModel(cfg.llmModel),
		llm.WithLogger(logger),
	}
	if cfg.llmPath != "" {
		llmOpts = append(llmOpts, llm.WithPath(cfg.llmPath))
	}
	llmClient, err := llm.New(llmOpts...)
	if err != nil {
		return nil, fmt.Errorf("build llm client: %w", err)
	}

	gen, err := generate.New(recipe, llmClient, checker)
	if err != nil {
		return nil, fmt.Errorf("build generator: %w", err)
	}

	retriever, err := retrieval.New(qdrantFactory(cfg, logger), retrieval.WithLogger(logger))
	if err != nil {
		return nil, fmt.Errorf("build retriever: %w", err)
	}

	tgOpts := []telegram.Option{
		telegram.WithToken(cfg.telegramToken),
		telegram.WithChatID(cfg.telegramChatID),
		telegram.WithLogger(logger),
	}
	if cfg.telegramBaseURL != "" {
		tgOpts = append(tgOpts, telegram.WithBaseURL(cfg.telegramBaseURL))
	}
	publisher, err := telegram.New(tgOpts...)
	if err != nil {
		return nil, fmt.Errorf("build telegram client: %w", err)
	}

	if cfg.qdrantURL == nil {
		return nil, errors.New("build pinger: qdrant URL is required")
	}
	pinger, err := rag.NewPinger(*cfg.qdrantURL, cfg.qdrantKey)
	if err != nil {
		return nil, fmt.Errorf("build pinger: %w", err)
	}

	return server.New(cfg.secret, gen, retriever, publisher, checker,
		server.WithCollections(cfg.collections...),
		server.WithLogger(logger),
		server.WithCronSecret(cfg.cronSecret),
		server.WithCronSeeds(cfg.cronSeeds...),
		server.WithPinger(pinger),
	)
}

// qdrantFactory returns the retrieval Factory that opens a Cloud Inference
// store per collection. The store is built lazily on first use, so no Qdrant
// connection is opened at startup.
func qdrantFactory(cfg *config, logger *slog.Logger) retrieval.Factory {
	return func(collection string) (retrieval.Searcher, error) {
		return rag.NewCloudStore(collection, cfg.embedModel, cfg.embedDim, *cfg.qdrantURL, cfg.qdrantKey, logger)
	}
}

// getenvDefault returns the trimmed value of key, or def when it is unset or
// blank.
func getenvDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// envInt returns the integer value of key, or def when it is unset, blank or not
// a valid integer.
func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// normalizeQdrantURL trims raw and adds an https scheme when it has none.
func normalizeQdrantURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	return strings.TrimRight(raw, "/")
}

// splitCSV splits a comma-separated value into its non-blank, trimmed parts.
func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
