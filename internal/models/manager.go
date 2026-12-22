package models

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/nathfavour/autocommiter.go/internal/auth"
	"github.com/nathfavour/autocommiter.go/internal/config"
	"github.com/nathfavour/autocommiter.go/internal/netutil"
)

type ModelInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	FriendlyName *string  `json:"friendly_name"`
	Publisher    *string  `json:"publisher"`
	Summary      *string  `json:"summary"`
	Task         *string  `json:"task"`
	Tags         []string `json:"tags"`
}

type CachedModels struct {
	Provider string      `json:"provider,omitempty"`
	Models   []ModelInfo `json:"models"`
}

var DEFAULT_MODELS = []struct {
	ID           string
	FriendlyName string
	Summary      string
}{
	{"gpt-4o-mini", "OpenAI GPT-4o mini", "Fast & cost-effective, great for most tasks"},
	{"gpt-4o", "OpenAI GPT-4o", "High quality, most capable model"},
	{"Phi-3-mini-128k-instruct", "Phi-3 mini 128k", "Lightweight, efficient open model"},
	{"Mistral-large", "Mistral Large", "Powerful open-source model"},
}

var DEFAULT_OPENROUTER_MODELS = []struct {
	ID           string
	FriendlyName string
	Summary      string
}{
	{"openai/gpt-4o-mini", "OpenAI GPT-4o mini", "Fast & cost-effective via OpenRouter"},
	{"openai/gpt-4o", "OpenAI GPT-4o", "High quality, most capable OpenAI model via OpenRouter"},
	{"anthropic/claude-sonnet-4", "Anthropic Claude Sonnet 4", "Strong coding model via OpenRouter"},
	{"google/gemini-2.5-flash", "Google Gemini 2.5 Flash", "Fast multimodal model via OpenRouter"},
}

func GetDefaultModels() []ModelInfo {
	return defaultModelsFromList(DEFAULT_MODELS)
}

func GetDefaultOpenRouterModels() []ModelInfo {
	return defaultModelsFromList(DEFAULT_OPENROUTER_MODELS)
}

func defaultModelsFromList(list []struct {
	ID           string
	FriendlyName string
	Summary      string
}) []ModelInfo {
	var models []ModelInfo
	task := "chat-completion"
	for _, dm := range list {
		friendlyName := dm.FriendlyName
		summary := dm.Summary
		models = append(models, ModelInfo{
			ID:           dm.ID,
			Name:         dm.ID,
			FriendlyName: &friendlyName,
			Summary:      &summary,
			Task:         &task,
		})
	}
	return models
}

func normalizeModelProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openrouter", "open-router":
		return "openrouter"
	default:
		return "github"
	}
}

func defaultModelsForProvider(provider string) []ModelInfo {
	if normalizeModelProvider(provider) == "openrouter" {
		return GetDefaultOpenRouterModels()
	}
	return GetDefaultModels()
}

func FetchOpenRouterModels(apiKey string) ([]ModelInfo, error) {
	url := "https://openrouter.ai/api/v1/models"

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}

	client := netutil.GetHttpClient()
	resp, err := client.Do(req)
	if err != nil {
		return GetDefaultOpenRouterModels(), nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return GetDefaultOpenRouterModels(), nil
	}

	var payload struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			Description   string `json:"description"`
			ContextLength int    `json:"context_length"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return GetDefaultOpenRouterModels(), nil
	}

	task := "chat-completion"
	var models []ModelInfo
	for _, m := range payload.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = id
		}
		friendlyName := name
		summary := strings.TrimSpace(m.Description)
		publisher := ""
		if idx := strings.Index(id, "/"); idx > 0 {
			publisher = id[:idx]
		}
		models = append(models, ModelInfo{
			ID:           id,
			Name:         id,
			FriendlyName: &friendlyName,
			Publisher:    &publisher,
			Summary:      &summary,
			Task:         &task,
		})
	}

	if len(models) == 0 {
		return GetDefaultOpenRouterModels(), nil
	}
	return models, nil
}

func FetchAvailableModels(apiKey string) ([]ModelInfo, error) {
	url := "https://models.inference.ai.azure.com/models"

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	client := netutil.GetHttpClient()
	resp, err := client.Do(req)
	if err != nil {
		return GetDefaultModels(), nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return GetDefaultModels(), nil
	}

	var modelsResponse []map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&modelsResponse); err != nil {
		return GetDefaultModels(), nil
	}

	var models []ModelInfo
	for _, m := range modelsResponse {
		task, _ := m["task"].(string)
		if task == "chat-completion" {
			name, _ := m["name"].(string)
			friendlyName, _ := m["friendly_name"].(string)
			publisher, _ := m["publisher"].(string)
			summary, _ := m["summary"].(string)

			var tags []string
			if ts, ok := m["tags"].([]interface{}); ok {
				for _, t := range ts {
					if s, ok := t.(string); ok {
						tags = append(tags, s)
					}
				}
			}

			models = append(models, ModelInfo{
				ID:           name,
				Name:         name,
				FriendlyName: &friendlyName,
				Publisher:    &publisher,
				Summary:      &summary,
				Task:         &task,
				Tags:         tags,
			})
		}
	}

	if len(models) == 0 {
		return GetDefaultModels(), nil
	}

	return models, nil
}

func GetModelsCacheFile() (string, error) {
	return config.GetModelsCacheFile()
}

func GetCachedModels() ([]ModelInfo, error) {
	return GetCachedModelsForProvider("github")
}

func GetCachedModelsForProvider(provider string) ([]ModelInfo, error) {
	provider = normalizeModelProvider(provider)
	cacheFile, err := GetModelsCacheFile()
	if err != nil {
		return defaultModelsForProvider(provider), err
	}

	if _, err := os.Stat(cacheFile); os.IsNotExist(err) {
		return defaultModelsForProvider(provider), nil
	}

	content, err := os.ReadFile(cacheFile)
	if err != nil {
		return defaultModelsForProvider(provider), err
	}

	var cached CachedModels
	if err := json.Unmarshal(content, &cached); err != nil {
		return defaultModelsForProvider(provider), nil
	}

	if len(cached.Models) == 0 {
		return defaultModelsForProvider(provider), nil
	}
	if normalizeModelProvider(cached.Provider) != provider || (cached.Provider == "" && provider != "github") {
		return defaultModelsForProvider(provider), nil
	}

	return cached.Models, nil
}

func UpdateCachedModels(models []ModelInfo) error {
	return UpdateCachedModelsForProvider("github", models)
}

func UpdateCachedModelsForProvider(provider string, models []ModelInfo) error {
	cacheFile, err := GetModelsCacheFile()
	if err != nil {
		return err
	}

	cached := CachedModels{Provider: normalizeModelProvider(provider), Models: models}
	content, err := json.MarshalIndent(cached, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(cacheFile, content, 0644)
}

func RefreshModelList(apiKey string) (bool, string, int, error) {
	token := auth.GetToken(apiKey)
	if token == "" {
		return false, "No API key provided and GitHub CLI not authenticated", 0, fmt.Errorf("authentication required")
	}

	models, err := FetchAvailableModels(token)
	if err != nil {
		return false, fmt.Sprintf("Failed to fetch models: %v", err), 0, err
	}

	if len(models) == 0 {
		return false, "No chat-completion models found", 0, nil
	}

	if err := UpdateCachedModels(models); err != nil {
		return false, fmt.Sprintf("Failed to cache models: %v", err), 0, err
	}

	return true, fmt.Sprintf("Successfully fetched and cached %d models", len(models)), len(models), nil
}

func RefreshOpenRouterModelList(apiKey string) (bool, string, int, error) {
	if strings.TrimSpace(apiKey) == "" {
		return false, "No OpenRouter API key available", 0, fmt.Errorf("OpenRouter authentication required")
	}

	models, err := FetchOpenRouterModels(apiKey)
	if err != nil {
		return false, fmt.Sprintf("Failed to fetch OpenRouter models: %v", err), 0, err
	}
	if len(models) == 0 {
		return false, "No OpenRouter models found", 0, nil
	}
	if err := UpdateCachedModelsForProvider("openrouter", models); err != nil {
		return false, fmt.Sprintf("Failed to cache models: %v", err), 0, err
	}
	return true, fmt.Sprintf("Successfully fetched and cached %d OpenRouter models", len(models)), len(models), nil
}

func ListAvailableModels() ([]ModelInfo, error) {
	return GetCachedModels()
}

func ListAvailableModelsForProvider(provider string) ([]ModelInfo, error) {
	return GetCachedModelsForProvider(provider)
}
