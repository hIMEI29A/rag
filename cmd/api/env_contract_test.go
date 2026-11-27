package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot is the module root relative to this package's directory, so the
// tests can read the committed deployment files (.env.example, vercel.json).
const repoRoot = "../.."

// envExampleKeys parses .env.example and returns the set of variable names it
// documents (the key before '='), skipping blank lines and comments.
func envExampleKeys(t *testing.T) map[string]bool {
	t.Helper()

	path := filepath.Join(repoRoot, ".env.example")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	keys := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, _, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf(".env.example line %q is not KEY=VALUE", line)
		}
		keys[strings.TrimSpace(name)] = true
	}
	return keys
}

// TestEnvExampleMatchesContract guards that .env.example documents exactly the
// environment variables the code declares: every required and optional name is
// present, and nothing undocumented is listed. It is the drift guard between
// the code's env contract and the committed template.
func TestEnvExampleMatchesContract(t *testing.T) {
	documented := envExampleKeys(t)

	want := make(map[string]bool, len(requiredEnvVars)+len(optionalEnvVars))
	for _, name := range requiredEnvVars {
		want[name] = true
	}
	for _, name := range optionalEnvVars {
		want[name] = true
	}

	for name := range want {
		if !documented[name] {
			t.Errorf(".env.example does not document %q", name)
		}
	}
	for name := range documented {
		if !want[name] {
			t.Errorf(".env.example documents %q, which the code does not declare", name)
		}
	}
}

// TestRequiredEnvVarsSanity pins that the contract lists a non-empty,
// duplicate-free set of required names.
func TestRequiredEnvVarsSanity(t *testing.T) {
	if len(requiredEnvVars) == 0 {
		t.Fatal("requiredEnvVars is empty")
	}

	seen := make(map[string]bool, len(requiredEnvVars))
	for _, name := range requiredEnvVars {
		if name == "" {
			t.Error("requiredEnvVars contains a blank name")
			continue
		}
		if seen[name] {
			t.Errorf("requiredEnvVars contains %q twice", name)
		}
		seen[name] = true
	}
}

// cronConfig is one Vercel cron job: the path it invokes and its schedule.
type cronConfig struct {
	Path     string `json:"path"`
	Schedule string `json:"schedule"`
}

// vercelConfig is the subset of vercel.json the deployment contract pins. The
// legacy builds and routes properties are kept only as raw JSON so the test can
// assert their absence: the Go framework preset builds the auto-detected
// entrypoint and the server owns its own routing.
type vercelConfig struct {
	Framework string          `json:"framework"`
	Builds    json.RawMessage `json:"builds"`
	Routes    json.RawMessage `json:"routes"`
	Crons     []cronConfig    `json:"crons"`
}

// TestVercelConfig pins the deployment contract to the documented Go framework
// preset: a root go.mod plus the auto-detected cmd/api/main.go entrypoint, with
// the preset set to "go". The legacy builds and routes properties (removed
// Builders API) must be absent. Exactly one cron job is required: the daily
// /api/cron trigger that keeps the Qdrant cluster alive and posts once a day.
func TestVercelConfig(t *testing.T) {
	path := filepath.Join(repoRoot, "vercel.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	var cfg vercelConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("vercel.json is not valid JSON: %v", err)
	}

	if cfg.Framework != "go" {
		t.Errorf("framework = %q, want %q", cfg.Framework, "go")
	}

	if len(cfg.Builds) > 0 {
		t.Errorf("vercel.json defines legacy builds %s; the Go preset builds the entrypoint", cfg.Builds)
	}
	if len(cfg.Routes) > 0 {
		t.Errorf("vercel.json defines routes %s; the Go server owns /api/post and /api/webhook", cfg.Routes)
	}

	if len(cfg.Crons) != 1 {
		t.Fatalf("vercel.json defines %d crons, want exactly 1 (the daily keep-alive + post)", len(cfg.Crons))
	}
	if want := (cronConfig{Path: "/api/cron", Schedule: "0 9 * * *"}); cfg.Crons[0] != want {
		t.Errorf("cron = %+v, want %+v", cfg.Crons[0], want)
	}

	// The preset auto-detects the entrypoint on disk; guard that assumption.
	entrypoint := filepath.Join(repoRoot, "cmd", "api", "main.go")
	if _, err := os.Stat(entrypoint); err != nil {
		t.Errorf("documented entrypoint %s: %v", entrypoint, err)
	}
}
