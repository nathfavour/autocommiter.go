package config

import (
	"os"
	"path/filepath"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func TestLoadMergedConfigAndCLIOverrides(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Cleanup(func() { SetCLIOverrides("", "") })

	global := DefaultConfig()
	global.APIKey = ptr("gh-key")
	global.Provider = ptr("github")
	if err := SaveConfig(global); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	repo := t.TempDir()
	repoConfig := `{"provider":"openrouter","secret_id":"repo-secret","mcp":{"url":"https://example.com/mcp","mode":"cloud","workspace":"ws-1"}}`
	if err := os.WriteFile(filepath.Join(repo, ".autocommiter.json"), []byte(repoConfig), 0644); err != nil {
		t.Fatal(err)
	}

	SetCLIOverrides("", "")
	cfg, err := LoadMergedConfig(repo)
	if err != nil {
		t.Fatalf("LoadMergedConfig: %v", err)
	}
	if cfg.Provider == nil || *cfg.Provider != "openrouter" {
		t.Fatalf("provider = %v", cfg.Provider)
	}
	if cfg.SecretID == nil || *cfg.SecretID != "repo-secret" {
		t.Fatalf("secret id = %v", cfg.SecretID)
	}
	if cfg.MCP == nil || cfg.MCP.URL != "https://example.com/mcp" || cfg.MCP.Mode != "cloud" || cfg.MCP.Workspace != "ws-1" {
		t.Fatalf("mcp = %+v", cfg.MCP)
	}

	SetCLIOverrides("github", "cli-secret")
	cfg, err = LoadMergedConfig(repo)
	if err != nil {
		t.Fatalf("LoadMergedConfig with overrides: %v", err)
	}
	if cfg.Provider == nil || *cfg.Provider != "github" {
		t.Fatalf("override provider = %v", cfg.Provider)
	}
	if cfg.SecretID == nil || *cfg.SecretID != "cli-secret" {
		t.Fatalf("override secret id = %v", cfg.SecretID)
	}
	if cfg.MCP == nil || cfg.MCP.URL != "https://example.com/mcp" {
		t.Fatalf("mcp should be preserved: %+v", cfg.MCP)
	}
}
