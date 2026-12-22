package provider

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nathfavour/autocommiter.go/internal/config"
)

func TestNormalize(t *testing.T) {
	cases := map[string]string{
		"":              "auto",
		"auto":          "auto",
		"OpenRouter":    "openrouter",
		"open-router":   "openrouter",
		"openrouter.ai": "openrouter",
		"github":        "github",
		"github-models": "github",
		"models":        "github",
		"azure":         "github",
		"other":         "other",
	}
	for in, want := range cases {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOpenRouterCandidatesOrdering(t *testing.T) {
	t.Setenv("SECRETS_ID", "")
	t.Setenv("KYLRIX_ENV", "")
	t.Setenv("OPENROUTER_API_KEY", "env-primary")
	t.Setenv("OPENROUTER_BACKUP_KEY", "env-backup")
	t.Setenv("OTHER_KEY", "ignored")

	repo := t.TempDir()
	cfgKey := "cfg-or-key"
	ghKey := "gh-key"
	cfg := config.Config{
		OpenRouterAPIKey: &cfgKey,
		APIKey:           &ghKey,
	}

	autoCandidates, _ := openRouterCandidates(cfg, repo, false)
	if len(autoCandidates) < 3 {
		t.Fatalf("expected candidates, got %v", autoCandidates)
	}
	if autoCandidates[0].Value != "cfg-or-key" || autoCandidates[0].Source != "config" {
		t.Fatalf("first auto candidate = %+v", autoCandidates[0])
	}
	var autoValues []string
	for _, c := range autoCandidates {
		autoValues = append(autoValues, c.Value)
	}
	if contains(autoValues, "gh-key") {
		t.Fatalf("non-openrouter config API key should be excluded in auto mode: %v", autoValues)
	}
	if !contains(autoValues, "env-primary") || !contains(autoValues, "env-backup") {
		t.Fatalf("environment candidates missing: %v", autoValues)
	}
	if contains(autoValues, "ignored") {
		t.Fatalf("unrelated env var included: %v", autoValues)
	}

	explicitCandidates, _ := openRouterCandidates(cfg, repo, true)
	var explicitValues []string
	for _, c := range explicitCandidates {
		explicitValues = append(explicitValues, c.Value)
	}
	wantPrefix := []string{"cfg-or-key", "gh-key"}
	if !reflect.DeepEqual(explicitValues[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("explicit candidate prefix = %v, want %v", explicitValues, wantPrefix)
	}
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func TestOpenRouterCandidatesViaCLIProject(t *testing.T) {
	for _, entry := range os.Environ() {
		eq := strings.Index(entry, "=")
		if eq <= 0 {
			continue
		}
		name := entry[:eq]
		if strings.Contains(strings.ToLower(name), "openrouter") {
			t.Setenv(name, "")
		}
	}
	t.Setenv("SECRETS_ID", "")
	t.Setenv("KYLRIX_ENV", "")

	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "kylrix")
	script := "#!/bin/sh\nprintf '%s\n' 'OPENROUTER_API_KEY=sk-or-project-cli'\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KYLRIX_CLI", scriptPath)

	repo := t.TempDir()
	cfg := config.Config{}
	candidates, notes := openRouterCandidates(cfg, repo, true)
	if len(candidates) != 1 {
		t.Fatalf("candidates = %v (notes=%v)", candidates, notes)
	}
	if candidates[0].Value != "sk-or-project-cli" || candidates[0].Source != "kylrix-cli" {
		t.Fatalf("candidate = %+v", candidates[0])
	}
}
