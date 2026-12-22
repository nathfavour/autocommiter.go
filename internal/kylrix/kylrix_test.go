package kylrix

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/nathfavour/autocommiter.go/internal/config"
)

func TestParseEnvContentDotenv(t *testing.T) {
	raw := "\ufeff# comment\nexport OPENROUTER_API_KEY=\"sk-or-test-1\"\nOTHER='value'\nSECRETS_ID=abc\nEMPTY=\n"
	env := ParseEnvContent(raw)
	if got := env["OPENROUTER_API_KEY"]; got != "sk-or-test-1" {
		t.Fatalf("OPENROUTER_API_KEY = %q", got)
	}
	if got := env["OTHER"]; got != "value" {
		t.Fatalf("OTHER = %q", got)
	}
	if _, ok := env["SECRETS_ID"]; ok {
		t.Fatalf("SECRETS_ID should be skipped")
	}
	if got := env["EMPTY"]; got != "" {
		t.Fatalf("EMPTY = %q", got)
	}
}

func TestParseSecretPayloadNestedMCPContent(t *testing.T) {
	inner := map[string]any{
		"envText": "OPENROUTER_API_KEY=sk-or-nested\nSECRETS_ID=skip\n",
		"customFields": []any{
			map[string]any{"label": "OPENROUTER_FALLBACK", "value": "sk-or-fallback"},
		},
		"name": "my openrouter secret",
	}
	innerBytes, _ := json.Marshal(inner)
	payload, _ := json.Marshal(map[string]any{
		"content": []any{
			map[string]any{"type": "text", "text": string(innerBytes)},
		},
	})

	env, err := ParseSecretPayload(string(payload))
	if err != nil {
		t.Fatalf("ParseSecretPayload error: %v", err)
	}
	if got := env["OPENROUTER_API_KEY"]; got != "sk-or-nested" {
		t.Fatalf("OPENROUTER_API_KEY = %q", got)
	}
	if got := env["OPENROUTER_FALLBACK"]; got != "sk-or-fallback" {
		t.Fatalf("OPENROUTER_FALLBACK = %q", got)
	}
	if _, ok := env["SECRETS_ID"]; ok {
		t.Fatalf("SECRETS_ID should be skipped")
	}
}

func TestParseSecretPayloadDirectAndBare(t *testing.T) {
	env, err := ParseSecretPayload(`{"name":"OpenRouter Key","secret":"sk-or-direct"}`)
	if err != nil {
		t.Fatalf("direct payload error: %v", err)
	}
	if got := env["OPENROUTER_API_KEY"]; got != "sk-or-direct" {
		t.Fatalf("direct OPENROUTER_API_KEY = %q", got)
	}

	bare, err := ParseSecretPayload("sk-or-bare-token")
	if err != nil {
		t.Fatalf("bare payload error: %v", err)
	}
	if got := bare["OPENROUTER_API_KEY"]; got != "sk-or-bare-token" {
		t.Fatalf("bare OPENROUTER_API_KEY = %q", got)
	}
}

func TestExtractOpenRouterCandidatesOrdering(t *testing.T) {
	env := map[string]string{
		"A_OPENROUTER_KEY":       "v2",
		"B_OPENROUTER_API_KEY":   "v1",
		"C_OPENROUTER_TOKEN":     "v3",
		"D_OPENROUTER":           "v4",
		"OPENROUTER_API_KEY":     "v0",
		"OPENROUTER_EMPTY":       "  ",
		"UNRELATED_API_KEY":      "nope",
		"OPENROUTER_OTHER_VALUE": "v5",
	}
	candidates := ExtractOpenRouterCandidates(env, "test")
	var names []string
	for _, c := range candidates {
		names = append(names, c.Name)
	}
	want := []string{
		"OPENROUTER_API_KEY",
		"B_OPENROUTER_API_KEY",
		"A_OPENROUTER_KEY",
		"C_OPENROUTER_TOKEN",
		"D_OPENROUTER",
		"OPENROUTER_OTHER_VALUE",
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("candidate order = %v, want %v", names, want)
	}
	if candidates[0].Source != "test" {
		t.Fatalf("source = %q", candidates[0].Source)
	}
}

func TestResolveCloudURL(t *testing.T) {
	t.Setenv("KYLRIX_API_URL", "")
	t.Setenv("KYLRIX_BASE_URL", "")

	cases := []struct {
		name    string
		cfgURL  string
		want    string
		wantErr bool
	}{
		{name: "default", cfgURL: "", want: "https://kylrix.tech/mcp"},
		{name: "host appended", cfgURL: "kylrix.tech", want: "https://kylrix.tech/mcp"},
		{name: "custom path", cfgURL: "https://example.com/custom/", want: "https://example.com/custom/mcp"},
		{name: "full mcp url", cfgURL: "https://example.com/api/mcp", want: "https://example.com/api/mcp"},
		{name: "bad scheme", cfgURL: "ftp://example.com", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveCloudURL(config.MCPConfig{URL: tc.cfgURL})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("resolveCloudURL = %q, want %q", got, tc.want)
			}
		})
	}

	t.Setenv("KYLRIX_API_URL", "https://selfhost.example")
	got, err := resolveCloudURL(config.MCPConfig{})
	if err != nil {
		t.Fatalf("env URL error: %v", err)
	}
	if got != "https://selfhost.example/mcp" {
		t.Fatalf("env resolveCloudURL = %q", got)
	}
}

func TestDiscoverSecretIDs(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("SECRETS_ID=env-secret\n"), 0644); err != nil {
		t.Fatal(err)
	}
	manifest := `{"secretId":"top-secret","env":{"development":{"secretId":"dev-secret"},"production":{"secretId":"prod-secret"}}}`
	if err := os.WriteFile(filepath.Join(repo, "kylrix.json"), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SECRETS_ID", "env-secret")
	t.Setenv("KYLRIX_ENV", "development")

	cfgID := "cfg-secret"
	cfg := config.Config{SecretID: &cfgID}
	got := DiscoverSecretIDs(repo, cfg)
	want := []string{"cfg-secret", "env-secret", "top-secret", "dev-secret"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DiscoverSecretIDs = %v, want %v", got, want)
	}
}

func TestResolveSecretCloudMCP(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	authHeader := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		authHeader = r.Header.Get("Authorization")
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		methods = append(methods, msg.Method)
		switch msg.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"test"}}}`, string(msg.ID))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			if msg.Params.Name != "get_vault_item" {
				http.Error(w, "unexpected tool "+msg.Params.Name, http.StatusBadRequest)
				return
			}
			if msg.Params.Arguments["id"] != "secret-1" || msg.Params.Arguments["format"] != "env" {
				http.Error(w, "unexpected arguments", http.StatusBadRequest)
				return
			}
			text, _ := json.Marshal(`{"envText":"OPENROUTER_API_KEY=sk-or-cloud\nSECRETS_ID=ignore\n"}`)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":%s}]}}`, string(msg.ID), string(text))
		default:
			http.Error(w, "unexpected method "+msg.Method, http.StatusBadRequest)
		}
	}))
	defer server.Close()

	env, err := ResolveSecret("secret-1", config.MCPConfig{
		Mode:  "cloud",
		URL:   server.URL,
		Token: "pat-xyz",
	})
	if err != nil {
		t.Fatalf("ResolveSecret error: %v", err)
	}
	if got := env["OPENROUTER_API_KEY"]; got != "sk-or-cloud" {
		t.Fatalf("OPENROUTER_API_KEY = %q", got)
	}
	if _, ok := env["SECRETS_ID"]; ok {
		t.Fatalf("SECRETS_ID should be skipped")
	}
	if authHeader != "Bearer pat-xyz" {
		t.Fatalf("Authorization header = %q", authHeader)
	}
	if !reflect.DeepEqual(methods, []string{"initialize", "notifications/initialized", "tools/call"}) {
		t.Fatalf("methods = %v", methods)
	}
}

func writeFakeCLI(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kylrix")
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResolveSecretViaCLIEnvGet(t *testing.T) {
	capture := filepath.Join(t.TempDir(), "capture.log")
	script := fmt.Sprintf(`#!/bin/sh
{
  printf 'ARGS:%%s\n' "$*"
  printf 'TOKEN:%%s\n' "$KYLRIX_API_KEY"
  printf 'NOAUTO:%%s\n' "$KYLRIX_NO_AUTO_UPDATE"
} > %q
cat <<'JSON'
{"OPENROUTER_API_KEY":"sk-or-cli","OTHER":"value","SECRETS_ID":"ignore"}
JSON
`, capture)
	t.Setenv("KYLRIX_CLI", writeFakeCLI(t, script))

	env, err := ResolveSecret("secret-cli", config.MCPConfig{
		Mode:      "cli",
		URL:       "https://kylrix.tech/mcp",
		Token:     "pat-cli",
		Workspace: "ws-1",
	})
	if err != nil {
		t.Fatalf("ResolveSecret error: %v", err)
	}
	if got := env["OPENROUTER_API_KEY"]; got != "sk-or-cli" {
		t.Fatalf("OPENROUTER_API_KEY = %q", got)
	}
	if got := env["OTHER"]; got != "value" {
		t.Fatalf("OTHER = %q", got)
	}
	if _, ok := env["SECRETS_ID"]; ok {
		t.Fatalf("SECRETS_ID should be skipped")
	}

	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	log := string(raw)
	if !strings.Contains(log, "ARGS:-u https://kylrix.tech -w ws-1 env get secret-cli --json") {
		t.Fatalf("unexpected CLI args: %q", log)
	}
	if !strings.Contains(log, "TOKEN:pat-cli") {
		t.Fatalf("token was not passed through env: %q", log)
	}
	if !strings.Contains(log, "NOAUTO:1") {
		t.Fatalf("auto update should be disabled: %q", log)
	}
}

func TestResolveSecretViaCLIInjectionFallback(t *testing.T) {
	capture := filepath.Join(t.TempDir(), "capture.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$CAPTURE_FILE"
case "$*" in
  *"env get"*)
    echo "vault locked" >&2
    exit 1
    ;;
  *"env run"*)
    printf '%s\n' '⚡ Loaded 1 environment variable(s) into process memory'
    printf '%s\n' 'OPENROUTER_API_KEY=sk-or-injected'
    printf '%s\n' 'OTHER=ignored'
    ;;
esac
`
	t.Setenv("KYLRIX_CLI", writeFakeCLI(t, script))
	t.Setenv("CAPTURE_FILE", capture)

	env, err := ResolveSecret("secret-inject", config.MCPConfig{Mode: "cli"})
	if err != nil {
		t.Fatalf("ResolveSecret error: %v", err)
	}
	if got := env["OPENROUTER_API_KEY"]; got != "sk-or-injected" {
		t.Fatalf("OPENROUTER_API_KEY = %q", got)
	}
	if _, ok := env["OTHER"]; ok {
		t.Fatalf("injection fallback should only keep OpenRouter variables: %v", env)
	}

	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	log := string(raw)
	if !strings.Contains(log, "env get secret-inject --json") {
		t.Fatalf("expected env get attempt: %q", log)
	}
	if !strings.Contains(log, "env run secret-inject -- env") {
		t.Fatalf("expected env run injection fallback: %q", log)
	}
}

func TestResolveSecretViaCLIAETSkipsEnvGet(t *testing.T) {
	capture := filepath.Join(t.TempDir(), "capture.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$CAPTURE_FILE"
printf '%s\n' 'OPENROUTER_API_KEY=sk-or-aet'
`
	t.Setenv("KYLRIX_CLI", writeFakeCLI(t, script))
	t.Setenv("CAPTURE_FILE", capture)
	t.Setenv("KYLRIX_AGENT_KEY", "kyl_aet_fake-token")

	env, err := ResolveSecret("secret-aet", config.MCPConfig{Mode: "cli"})
	if err != nil {
		t.Fatalf("ResolveSecret error: %v", err)
	}
	if got := env["OPENROUTER_API_KEY"]; got != "sk-or-aet" {
		t.Fatalf("OPENROUTER_API_KEY = %q", got)
	}
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	log := string(raw)
	if strings.Contains(log, "env get") {
		t.Fatalf("AET mode should skip env get: %q", log)
	}
	if !strings.Contains(log, "env run secret-aet -- env") {
		t.Fatalf("expected env run injection: %q", log)
	}
}

func TestResolveSecretAutoFallsBackToCLI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer server.Close()

	script := `#!/bin/sh
printf '%s\n' '{"OPENROUTER_API_KEY":"sk-or-auto-cli"}'
`
	t.Setenv("KYLRIX_CLI", writeFakeCLI(t, script))

	env, err := ResolveSecret("secret-auto", config.MCPConfig{
		Mode: "auto",
		URL:  server.URL,
	})
	if err != nil {
		t.Fatalf("ResolveSecret error: %v", err)
	}
	if got := env["OPENROUTER_API_KEY"]; got != "sk-or-auto-cli" {
		t.Fatalf("OPENROUTER_API_KEY = %q", got)
	}
}

func TestParseInjectedOpenRouterEnv(t *testing.T) {
	out := "banner line\nOPENROUTER_API_KEY=sk-or-1\nOTHER=no\nopenrouter_model=gpt\nBAD KEY=no\n"
	env := parseInjectedOpenRouterEnv(out)
	if len(env) != 2 {
		t.Fatalf("parsed = %v", env)
	}
	if env["OPENROUTER_API_KEY"] != "sk-or-1" || env["openrouter_model"] != "gpt" {
		t.Fatalf("parsed = %v", env)
	}
}

func TestResolveProjectEnvViaCLI(t *testing.T) {
	capture := filepath.Join(t.TempDir(), "capture.log")
	script := `#!/bin/sh
printf 'ARGS:%s\n' "$*" > "$CAPTURE_FILE"
printf 'PWD:%s\n' "$(pwd)" >> "$CAPTURE_FILE"
printf '%s\n' 'OPENROUTER_API_KEY=sk-or-project'
`
	t.Setenv("KYLRIX_CLI", writeFakeCLI(t, script))
	t.Setenv("CAPTURE_FILE", capture)

	repo := t.TempDir()
	env, err := ResolveProjectEnvViaCLI(repo, config.MCPConfig{Mode: "cli"})
	if err != nil {
		t.Fatalf("ResolveProjectEnvViaCLI error: %v", err)
	}
	if got := env["OPENROUTER_API_KEY"]; got != "sk-or-project" {
		t.Fatalf("OPENROUTER_API_KEY = %q", got)
	}
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	log := string(raw)
	if !strings.Contains(log, "ARGS:env run -- env") {
		t.Fatalf("unexpected CLI args: %q", log)
	}
	wantPWD, _ := filepath.EvalSymlinks(repo)
	wantLine := "PWD:" + wantPWD
	if !strings.Contains(log, wantLine) {
		t.Fatalf("CLI cwd not repo root: %q (want %q)", log, wantLine)
	}
}
