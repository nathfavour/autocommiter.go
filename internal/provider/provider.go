package provider

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/nathfavour/autocommiter.go/internal/api"
	"github.com/nathfavour/autocommiter.go/internal/auth"
	"github.com/nathfavour/autocommiter.go/internal/config"
	"github.com/nathfavour/autocommiter.go/internal/kylrix"
)

type Resolved struct {
	Provider string
	APIKey   string
	Source   string
}

func Normalize(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "auto":
		return "auto"
	case "openrouter", "open-router", "openrouter.ai":
		return api.ProviderOpenRouter
	case "github", "github-models", "models", "azure":
		return api.ProviderGitHub
	default:
		return strings.ToLower(strings.TrimSpace(name))
	}
}

func Resolve(cfg config.Config, repoRoot string) (Resolved, error) {
	name := "auto"
	if cfg.Provider != nil {
		name = Normalize(*cfg.Provider)
	}

	switch name {
	case api.ProviderOpenRouter:
		key, source, err := ResolveOpenRouterKey(cfg, repoRoot)
		if err != nil {
			return Resolved{}, err
		}
		return Resolved{Provider: api.ProviderOpenRouter, APIKey: key, Source: source}, nil

	case api.ProviderGitHub:
		token := githubToken(cfg)
		if token == "" {
			return Resolved{}, fmt.Errorf("GitHub Models authentication failed: run 'gh auth login' or use 'autocommiter set-api-key <key>'")
		}
		return Resolved{Provider: api.ProviderGitHub, APIKey: token, Source: "github"}, nil

	case "auto":
		candidates, notes := openRouterCandidates(cfg, repoRoot, false)
		if len(candidates) > 0 {
			key, source, err := validateCandidates(candidates)
			if err == nil {
				return Resolved{Provider: api.ProviderOpenRouter, APIKey: key, Source: source}, nil
			}
			notes = append(notes, err.Error())
		}
		if token := githubToken(cfg); token != "" {
			if len(notes) > 0 {
				fmt.Fprintf(os.Stderr, "⚠️  OpenRouter unavailable, falling back to GitHub Models: %s\n", strings.Join(notes, "; "))
			}
			return Resolved{Provider: api.ProviderGitHub, APIKey: token, Source: "github"}, nil
		}
		detail := ""
		if len(notes) > 0 {
			detail = " Details: " + strings.Join(notes, "; ")
		}
		return Resolved{}, fmt.Errorf("no AI provider credentials available. Configure Kylrix secret id ('autocommiter set-secret-id <id>' / --secret-id), OPENROUTER_API_KEY, 'autocommiter set-api-key --provider openrouter <key>', or GitHub via 'gh auth login' / 'autocommiter set-api-key'.%s", detail)

	default:
		return Resolved{}, fmt.Errorf("unsupported provider %q (use auto, openrouter, or github)", name)
	}
}

func ResolveOpenRouterKey(cfg config.Config, repoRoot string) (string, string, error) {
	candidates, notes := openRouterCandidates(cfg, repoRoot, true)
	if len(candidates) == 0 {
		detail := ""
		if len(notes) > 0 {
			detail = ": " + strings.Join(notes, "; ")
		}
		return "", "", fmt.Errorf("no OpenRouter API key found. Set a Kylrix secret id containing an OpenRouter env var, set OPENROUTER_API_KEY, or run 'autocommiter set-api-key --provider openrouter <key>'%s", detail)
	}
	return validateCandidates(candidates)
}

func openRouterCandidates(cfg config.Config, repoRoot string, explicitOpenRouter bool) ([]kylrix.Candidate, []string) {
	var candidates []kylrix.Candidate
	var notes []string
	seenValues := map[string]bool{}

	add := func(c kylrix.Candidate) {
		c.Value = strings.TrimSpace(c.Value)
		c.Name = strings.TrimSpace(c.Name)
		if c.Value == "" || seenValues[c.Value] {
			return
		}
		seenValues[c.Value] = true
		candidates = append(candidates, c)
	}

	mcpCfg := config.MCPConfig{}
	if cfg.MCP != nil {
		mcpCfg = *cfg.MCP
	}

	for _, secretID := range kylrix.DiscoverSecretIDs(repoRoot, cfg) {
		env, err := kylrix.ResolveSecret(secretID, mcpCfg)
		if err != nil {
			notes = append(notes, fmt.Sprintf("Kylrix secret %s: %v", shortRef(secretID), err))
			continue
		}
		for _, candidate := range kylrix.ExtractOpenRouterCandidates(env, "kylrix:"+shortRef(secretID)) {
			add(candidate)
		}
	}

	if cfg.OpenRouterAPIKey != nil {
		add(kylrix.Candidate{Name: "openrouter_api_key", Value: *cfg.OpenRouterAPIKey, Source: "config"})
	}
	if cfg.APIKey != nil {
		key := strings.TrimSpace(*cfg.APIKey)
		if key != "" && (explicitOpenRouter || strings.HasPrefix(strings.ToLower(key), "sk-or-")) {
			add(kylrix.Candidate{Name: "api_key", Value: key, Source: "config"})
		}
	}

	entries := os.Environ()
	sort.Strings(entries)
	for _, entry := range entries {
		eq := strings.Index(entry, "=")
		if eq <= 0 {
			continue
		}
		name := entry[:eq]
		value := entry[eq+1:]
		if !strings.Contains(strings.ToLower(name), "openrouter") {
			continue
		}
		add(kylrix.Candidate{Name: name, Value: value, Source: "env"})
	}

	if len(candidates) == 0 && kylrix.CLIAvailable(mcpCfg) {
		if env, err := kylrix.ResolveProjectEnvViaCLI(repoRoot, mcpCfg); err == nil {
			for _, candidate := range kylrix.ExtractOpenRouterCandidates(env, "kylrix-cli") {
				add(candidate)
			}
		} else if explicitOpenRouter {
			notes = append(notes, fmt.Sprintf("Kylrix CLI project env: %v", err))
		}
	}

	return candidates, notes
}

func validateCandidates(candidates []kylrix.Candidate) (string, string, error) {
	var failures []string
	for _, candidate := range candidates {
		if err := api.ValidateOpenRouterKey(candidate.Value); err == nil {
			return candidate.Value, candidate.Source + ":" + candidate.Name, nil
		} else {
			failures = append(failures, fmt.Sprintf("%s:%s (%v)", candidate.Source, candidate.Name, err))
		}
	}
	return "", "", fmt.Errorf("no working OpenRouter API key found after trying %d candidate(s): %s", len(candidates), strings.Join(failures, "; "))
}

func githubToken(cfg config.Config) string {
	key := ""
	if cfg.APIKey != nil {
		key = strings.TrimSpace(*cfg.APIKey)
		if strings.HasPrefix(strings.ToLower(key), "sk-or-") {
			key = ""
		}
	}
	return auth.GetToken(key)
}

func shortRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if len(ref) > 48 {
		return ref[:20] + "..." + ref[len(ref)-12:]
	}
	return ref
}
