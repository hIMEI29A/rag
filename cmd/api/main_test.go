package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// validRecipe is a minimal, valid generation recipe for the wiring tests.
const validRecipe = `{
  "persona": "You are a Taoist systems essayist.",
  "taboo_rules": [
    "Never mention drugs.",
    "Never mention sex.",
    "Never mention body modification."
  ],
  "output_contract": {
    "length": "80-160 words",
    "format": "two short paragraphs"
  },
  "task_template": "Write an essay about {{.Seed}}."
}`

// clearRequiredEnv blanks every required variable for the current test.
func clearRequiredEnv(t *testing.T) {
	t.Helper()
	for _, key := range requiredEnvVars {
		t.Setenv(key, "")
	}
}

func TestLoadConfigRequiresVariables(t *testing.T) {
	clearRequiredEnv(t)

	_, err := loadConfig()
	if err == nil {
		t.Fatal("loadConfig() error = nil, want an error naming the missing variables")
	}
	for _, key := range requiredEnvVars {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q does not name the missing variable %q", err, key)
		}
	}
}

func TestLoadConfigNeverLeaksSecretValues(t *testing.T) {
	clearRequiredEnv(t)

	const secretValue = "[REDACTED:credential:0000c8c72882]"
	t.Setenv("WEBHOOK_SECRET", secretValue)
	// Every other required variable stays blank, so loadConfig fails.

	_, err := loadConfig()
	if err == nil {
		t.Fatal("loadConfig() error = nil, want an error")
	}
	if strings.Contains(err.Error(), secretValue) {
		t.Errorf("error %q leaks the secret value", err)
	}
}

func TestLoadConfigParsesEnvironment(t *testing.T) {
	clearRequiredEnv(t)

	t.Setenv("WEBHOOK_SECRET", "shared-secret")
	t.Setenv("RECIPE_FILE", "/etc/rag/recipe.json")
	t.Setenv("TABOO_TERMS", "drugs, sex , body modification")
	t.Setenv("QDRANT_HOST", "example.cloud.qdrant.io")
	t.Setenv("QDRANT_API_KEY", "qdrant-key")
	t.Setenv("QDRANT_COLLECTIONS", "tech, prose")
	t.Setenv("LLM_BASE_URL", "https://api.example.com/v1")
	t.Setenv("LLM_API_KEY", "llm-key")
	t.Setenv("LLM_MODEL", "some-model")
	t.Setenv("TELEGRAM_BOT_TOKEN", "bot-token")
	t.Setenv("TELEGRAM_CHAT_ID", "@channel")
	t.Setenv("CRON_SECRET", "cron-secret")
	t.Setenv("CRON_SEEDS", "alpha, beta , gamma")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig() error = %v, want nil", err)
	}

	if cfg.port != defaultPort {
		t.Errorf("port = %q, want %q", cfg.port, defaultPort)
	}
	if cfg.embedModel != defaultEmbedModel {
		t.Errorf("embedModel = %q, want %q", cfg.embedModel, defaultEmbedModel)
	}
	if cfg.embedDim != defaultEmbedDim {
		t.Errorf("embedDim = %d, want %d", cfg.embedDim, defaultEmbedDim)
	}
	if want := "https://example.cloud.qdrant.io"; cfg.qdrantURL.String() != want {
		t.Errorf("qdrantURL = %q, want %q", cfg.qdrantURL, want)
	}
	if got := strings.Join(cfg.collections, "|"); got != "tech|prose" {
		t.Errorf("collections = %q, want %q", got, "tech|prose")
	}
	if got := strings.Join(cfg.tabooTerms, "|"); got != "drugs|sex|body modification" {
		t.Errorf("tabooTerms = %q, want %q", got, "drugs|sex|body modification")
	}
	if cfg.cronSecret != "cron-secret" {
		t.Errorf("cronSecret = %q, want %q", cfg.cronSecret, "cron-secret")
	}
	if got := strings.Join(cfg.cronSeeds, "|"); got != "alpha|beta|gamma" {
		t.Errorf("cronSeeds = %q, want %q", got, "alpha|beta|gamma")
	}
}

func TestLoadConfigDefaultsPortAndEmbedding(t *testing.T) {
	clearRequiredEnv(t)

	t.Setenv("WEBHOOK_SECRET", "s")
	t.Setenv("RECIPE_FILE", "recipe.json")
	t.Setenv("TABOO_TERMS", "drugs")
	t.Setenv("QDRANT_HOST", "localhost:6333")
	t.Setenv("QDRANT_COLLECTIONS", "tech")
	t.Setenv("LLM_BASE_URL", "https://api.example.com")
	t.Setenv("LLM_API_KEY", "k")
	t.Setenv("LLM_MODEL", "m")
	t.Setenv("TELEGRAM_BOT_TOKEN", "t")
	t.Setenv("TELEGRAM_CHAT_ID", "c")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig() error = %v, want nil", err)
	}

	if cfg.port != defaultPort {
		t.Errorf("port = %q, want %q", cfg.port, defaultPort)
	}
	if want := "https://localhost:6333"; cfg.qdrantURL.String() != want {
		t.Errorf("qdrantURL = %q, want %q", cfg.qdrantURL, want)
	}
	if cfg.cronSecret != "" {
		t.Errorf("cronSecret = %q, want empty by default", cfg.cronSecret)
	}
	if len(cfg.cronSeeds) != 0 {
		t.Errorf("cronSeeds = %v, want empty by default", cfg.cronSeeds)
	}
}

// validConfig builds a config with every required field set, for buildHandler
// tests. The recipe path comes from recipeFile.
func validConfig(recipeFile string) *config {
	qdrantURL, _ := url.Parse("https://example.cloud.qdrant.io")
	return &config{
		port:           defaultPort,
		secret:         "s3cr3t",
		recipeFile:     recipeFile,
		tabooTerms:     []string{"drugs", "sex", "body modification"},
		qdrantURL:      qdrantURL,
		qdrantKey:      "qdrant-key",
		embedModel:     defaultEmbedModel,
		embedDim:       defaultEmbedDim,
		collections:    []string{"tech", "prose"},
		llmBaseURL:     "https://api.example.com/v1",
		llmAPIKey:      "llm-key",
		llmModel:       "some-model",
		telegramToken:  "bot-token",
		telegramChatID: "@channel",
		cronSecret:     "cron-secret",
		cronSeeds:      []string{"alpha", "beta"},
	}
}

func TestBuildHandlerSuccess(t *testing.T) {
	recipePath := filepath.Join(t.TempDir(), "recipe.json")
	if err := os.WriteFile(recipePath, []byte(validRecipe), 0o600); err != nil {
		t.Fatalf("write recipe: %v", err)
	}

	handler, err := buildHandler(validConfig(recipePath), slog.Default())
	if err != nil {
		t.Fatalf("buildHandler() error = %v, want nil", err)
	}
	if handler == nil {
		t.Fatal("buildHandler() returned a nil handler")
	}
}

func TestBuildHandlerMissingRecipe(t *testing.T) {
	cfg := validConfig(filepath.Join(t.TempDir(), "does-not-exist.json"))

	if _, err := buildHandler(cfg, slog.Default()); err == nil {
		t.Fatal("buildHandler() error = nil, want an error for a missing recipe")
	}
}

// TestBuildHandlerCronRequiresAuth proves the cron route is registered and the
// Bearer gate rejects an unauthenticated request before any work — no network
// collaborator is touched.
func TestBuildHandlerCronRequiresAuth(t *testing.T) {
	recipePath := filepath.Join(t.TempDir(), "recipe.json")
	if err := os.WriteFile(recipePath, []byte(validRecipe), 0o600); err != nil {
		t.Fatalf("write recipe: %v", err)
	}

	handler, err := buildHandler(validConfig(recipePath), slog.Default())
	if err != nil {
		t.Fatalf("buildHandler() error = %v, want nil", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/cron", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}
