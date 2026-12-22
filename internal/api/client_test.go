package api

import "testing"

func TestOpenRouterModelID(t *testing.T) {
	cases := map[string]string{
		"":                          "openai/gpt-4o-mini",
		"gpt-4o-mini":               "openai/gpt-4o-mini",
		"GPT-4o":                    "openai/gpt-4o",
		"gpt-4.1-mini":              "openai/gpt-4.1-mini",
		"claude-3.5-sonnet":         "anthropic/claude-3.5-sonnet",
		"gemini-2.5-flash":          "google/gemini-2.5-flash",
		"llama-3.1-70b-instruct":    "meta-llama/llama-3.1-70b-instruct",
		"mistral-large-latest":      "mistralai/mistral-large-latest",
		"deepseek-chat":             "deepseek/deepseek-chat",
		"openai/gpt-4o-mini":        "openai/gpt-4o-mini",
		"anthropic/claude-sonnet-4": "anthropic/claude-sonnet-4",
		"custom-model":              "custom-model",
	}
	for in, want := range cases {
		if got := OpenRouterModelID(in); got != want {
			t.Errorf("OpenRouterModelID(%q) = %q, want %q", in, got, want)
		}
	}
}
