package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nathfavour/autocommiter.go/internal/netutil"
)

const (
	ProviderGitHub     = "github"
	ProviderOpenRouter = "openrouter"

	githubModelsChatURL = "https://models.inference.ai.azure.com/chat/completions"
	openRouterChatURL   = "https://openrouter.ai/api/v1/chat/completions"
	openRouterKeyURL    = "https://openrouter.ai/api/v1/key"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatCompletionRequest struct {
	Messages []Message `json:"messages"`
	Model    string    `json:"model"`
}

type ChatCompletionResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

const SystemPrompt = `You are an expert software engineer specializing in high-quality git commit messages.
Your task is to generate a concise, professional, and descriptive commit message based on the provided diffs and file changes.

Follow these rules:
1. Format: Use the Conventional Commits specification (e.g., feat: ..., fix: ..., docs: ..., refactor: ..., chore: ..., style: ..., test: ...).
2. Subject Line:
   - Must be under 50 characters if possible, never exceeding 72.
   - Use the imperative mood (e.g., "add", not "added" or "adds").
   - Do not end with a period.
3. Body (Optional):
   - Only include a body if the changes are complex and require explanation.
   - Separate the subject from the body with a blank line.
   - Explain 'what' and 'why', not 'how'.
4. Specificity: Be specific. Instead of "update files", say "refactor auth logic in client.go".
5. Output: Return ONLY the commit message text. No markdown, no "Commit message:", no quotes.

Context:
- Current branch: %s
`

func callChatCompletion(url, apiKey, branch, prompt, model string, extraHeaders map[string]string) (string, error) {
	request := ChatCompletionRequest{
		Messages: []Message{
			{
				Role:    "system",
				Content: fmt.Sprintf(SystemPrompt, branch),
			},
			{
				Role:    "user",
				Content: prompt,
			},
		},
		Model: model,
	}

	body, err := json.Marshal(request)
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(body))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	for key, value := range extraHeaders {
		if key != "" {
			req.Header.Set(key, value)
		}
	}

	client := netutil.GetHttpClient()
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("API request failed with status %d: %s", resp.StatusCode, string(respBody))
	}

	var responseData ChatCompletionResponse
	if err := json.NewDecoder(resp.Body).Decode(&responseData); err != nil {
		return "", err
	}

	if len(responseData.Choices) > 0 {
		return strings.TrimSpace(responseData.Choices[0].Message.Content), nil
	}

	return "", fmt.Errorf("unexpected API response format")
}

func CallInferenceAPI(apiKey, branch, prompt, model string) (string, error) {
	return callChatCompletion(githubModelsChatURL, apiKey, branch, prompt, model, nil)
}

func CallOpenRouterAPI(apiKey, branch, prompt, model string) (string, error) {
	return callChatCompletion(openRouterChatURL, apiKey, branch, prompt, model, map[string]string{
		"HTTP-Referer": "https://github.com/nathfavour/autocommiter.go",
		"X-Title":      "Autocommiter",
	})
}

func ValidateOpenRouterKey(apiKey string) error {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return fmt.Errorf("OpenRouter API key is empty")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", openRouterKeyURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	client := netutil.GetHttpClient()
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("OpenRouter key validation request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("invalid OpenRouter API key (status %d)", resp.StatusCode)
	}
	return fmt.Errorf("OpenRouter key validation failed with status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
}

func OpenRouterModelID(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return "openai/gpt-4o-mini"
	}
	if strings.Contains(model, "/") {
		return model
	}

	lower := strings.ToLower(model)
	switch lower {
	case "gpt-4o-mini":
		return "openai/gpt-4o-mini"
	case "gpt-4o":
		return "openai/gpt-4o"
	case "gpt-4.1-mini":
		return "openai/gpt-4.1-mini"
	case "gpt-4.1":
		return "openai/gpt-4.1"
	case "o1-mini":
		return "openai/o1-mini"
	case "o3-mini":
		return "openai/o3-mini"
	case "phi-3-mini-128k-instruct":
		return "microsoft/phi-3-mini-128k-instruct"
	case "mistral-large":
		return "mistralai/mistral-large"
	}

	switch {
	case strings.HasPrefix(lower, "gpt-"),
		strings.HasPrefix(lower, "o1"),
		strings.HasPrefix(lower, "o3"),
		strings.HasPrefix(lower, "o4"):
		return "openai/" + model
	case strings.HasPrefix(lower, "claude-"):
		return "anthropic/" + model
	case strings.HasPrefix(lower, "gemini-"):
		return "google/" + model
	case strings.HasPrefix(lower, "llama-"):
		return "meta-llama/" + model
	case strings.HasPrefix(lower, "mistral-"), strings.HasPrefix(lower, "mixtral-"):
		return "mistralai/" + model
	case strings.HasPrefix(lower, "deepseek-"):
		return "deepseek/" + model
	}
	return model
}

func GenerateCommitMessageForProvider(provider, apiKey, branch, fileNames, compressedJSON, model string) (string, error) {
	prompt := fmt.Sprintf(
		"Generate a commit message for the following changes:\n\nFiles changed:\n%s\n\nDetailed changes (JSON):\n%s",
		fileNames, compressedJSON,
	)

	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderOpenRouter, "open-router":
		return CallOpenRouterAPI(apiKey, branch, prompt, OpenRouterModelID(model))
	default:
		return CallInferenceAPI(apiKey, branch, prompt, model)
	}
}

func GenerateCommitMessage(apiKey, branch, fileNames, compressedJSON, model string) (string, error) {
	return GenerateCommitMessageForProvider(ProviderGitHub, apiKey, branch, fileNames, compressedJSON, model)
}
