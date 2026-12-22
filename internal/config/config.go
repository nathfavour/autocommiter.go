package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type MCPConfig struct {
	Mode      string   `json:"mode,omitempty"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	URL       string   `json:"url,omitempty"`
	Token     string   `json:"token,omitempty"`
	Workspace string   `json:"workspace,omitempty"`
}

type Config struct {
	APIKey             *string    `json:"api_key,omitempty"`
	OpenRouterAPIKey   *string    `json:"openrouter_api_key,omitempty"`
	Provider           *string    `json:"provider,omitempty"`
	SecretID           *string    `json:"secret_id,omitempty"`
	MCP                *MCPConfig `json:"mcp,omitempty"`
	SelectedModel      *string    `json:"selected_model,omitempty"`
	EnableGitmoji      *bool      `json:"enable_gitmoji,omitempty"`
	UpdateGitignore    *bool      `json:"update_gitignore,omitempty"`
	SecureMode         *bool      `json:"secure_mode,omitempty"`
	SecureDetectPII    *bool      `json:"secure_detect_pii,omitempty"`
	SecureDetectBulky  *bool      `json:"secure_detect_bulky,omitempty"`
	SkipConfirmation   *bool      `json:"skip_confirmation,omitempty"`
	PreferNoReplyEmail *bool      `json:"prefer_noreply_email,omitempty"`
	EnableForkSync     *bool      `json:"enable_fork_sync,omitempty"`
	ForkUsername       *string    `json:"fork_username,omitempty"`
	GitignorePatterns  []string   `json:"gitignore_patterns,omitempty"`
}

var (
	cliProviderOverride string
	cliSecretIDOverride string
)

func SetCLIOverrides(provider, secretID string) {
	cliProviderOverride = provider
	cliSecretIDOverride = secretID
}

func applyCLIOverrides(cfg *Config) {
	if cliProviderOverride != "" {
		p := cliProviderOverride
		cfg.Provider = &p
	}
	if cliSecretIDOverride != "" {
		id := cliSecretIDOverride
		cfg.SecretID = &id
	}
}

func DefaultConfig() Config {
	apiKey := ""
	openRouterAPIKey := ""
	provider := "auto"
	secretID := ""
	selectedModel := "gpt-4o-mini"
	enableGitmoji := false
	updateGitignore := false
	secureMode := true
	secureDetectPII := true
	secureDetectBulky := true
	skipConfirmation := false
	preferNoReplyEmail := true
	enableForkSync := false

	return Config{
		APIKey:             &apiKey,
		OpenRouterAPIKey:   &openRouterAPIKey,
		Provider:           &provider,
		SecretID:           &secretID,
		SelectedModel:      &selectedModel,
		EnableGitmoji:      &enableGitmoji,
		UpdateGitignore:    &updateGitignore,
		SecureMode:         &secureMode,
		SecureDetectPII:    &secureDetectPII,
		SecureDetectBulky:  &secureDetectBulky,
		SkipConfirmation:   &skipConfirmation,
		PreferNoReplyEmail: &preferNoReplyEmail,
		EnableForkSync:     &enableForkSync,
		GitignorePatterns:  []string{"*.env*", ".env*", "docx/", ".docx/"},
	}
}

func GetDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("could not determine home directory: %w", err)
	}
	dir := filepath.Join(home, ".autocommiter")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		_ = os.MkdirAll(dir, 0755)
	}
	return dir, nil
}

func GetConfigFile() (string, error) {
	dir, err := GetDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

func GetModelsCacheFile() (string, error) {
	dir, err := GetDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "models.json"), nil
}

func LoadConfig() (Config, error) {
	configFile, err := GetConfigFile()
	if err != nil {
		return DefaultConfig(), err
	}

	cfg := DefaultConfig()
	if _, err := os.Stat(configFile); err == nil {
		content, err := os.ReadFile(configFile)
		if err == nil {
			_ = json.Unmarshal(content, &cfg)
		}
	}

	return cfg, nil
}

func LoadMergedConfig(repoRoot string) (Config, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return cfg, err
	}

	if repoRoot == "" {
		applyCLIOverrides(&cfg)
		return cfg, nil
	}

	repoConfigPath := filepath.Join(repoRoot, ".autocommiter.json")
	if _, err := os.Stat(repoConfigPath); err == nil {
		content, err := os.ReadFile(repoConfigPath)
		if err == nil {
			var repoCfg Config
			if err := json.Unmarshal(content, &repoCfg); err == nil {
				mergeConfigs(&cfg, repoCfg)
			}
		}
	}

	applyCLIOverrides(&cfg)
	return cfg, nil
}

func mergeConfigs(base *Config, override Config) {
	if override.APIKey != nil {
		base.APIKey = override.APIKey
	}
	if override.OpenRouterAPIKey != nil {
		base.OpenRouterAPIKey = override.OpenRouterAPIKey
	}
	if override.Provider != nil {
		base.Provider = override.Provider
	}
	if override.SecretID != nil {
		base.SecretID = override.SecretID
	}
	if override.MCP != nil {
		if base.MCP == nil {
			base.MCP = &MCPConfig{}
		}
		if override.MCP.Mode != "" {
			base.MCP.Mode = override.MCP.Mode
		}
		if override.MCP.Command != "" {
			base.MCP.Command = override.MCP.Command
		}
		if len(override.MCP.Args) > 0 {
			base.MCP.Args = override.MCP.Args
		}
		if override.MCP.URL != "" {
			base.MCP.URL = override.MCP.URL
		}
		if override.MCP.Token != "" {
			base.MCP.Token = override.MCP.Token
		}
		if override.MCP.Workspace != "" {
			base.MCP.Workspace = override.MCP.Workspace
		}
	}
	if override.SelectedModel != nil {
		base.SelectedModel = override.SelectedModel
	}
	if override.EnableGitmoji != nil {
		base.EnableGitmoji = override.EnableGitmoji
	}
	if override.UpdateGitignore != nil {
		base.UpdateGitignore = override.UpdateGitignore
	}
	if override.SecureMode != nil {
		base.SecureMode = override.SecureMode
	}
	if override.SecureDetectPII != nil {
		base.SecureDetectPII = override.SecureDetectPII
	}
	if override.SecureDetectBulky != nil {
		base.SecureDetectBulky = override.SecureDetectBulky
	}
	if override.SkipConfirmation != nil {
		base.SkipConfirmation = override.SkipConfirmation
	}
	if override.PreferNoReplyEmail != nil {
		base.PreferNoReplyEmail = override.PreferNoReplyEmail
	}
	if override.EnableForkSync != nil {
		base.EnableForkSync = override.EnableForkSync
	}
	if override.ForkUsername != nil {
		base.ForkUsername = override.ForkUsername
	}
	if len(override.GitignorePatterns) > 0 {
		base.GitignorePatterns = override.GitignorePatterns
	}
}

func SaveConfig(config Config) error {
	configFile, err := GetConfigFile()
	if err != nil {
		return err
	}

	content, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(configFile, content, 0644)
}

func GetAPIKey() (string, error) {
	config, err := LoadConfig()
	if err != nil {
		return "", err
	}
	if config.APIKey == nil {
		return "", nil
	}
	return *config.APIKey, nil
}

func SetAPIKey(key string) error {
	config, err := LoadConfig()
	if err != nil {
		return err
	}
	config.APIKey = &key
	return SaveConfig(config)
}

func GetOpenRouterAPIKey() (string, error) {
	config, err := LoadConfig()
	if err != nil {
		return "", err
	}
	if config.OpenRouterAPIKey == nil {
		return "", nil
	}
	return *config.OpenRouterAPIKey, nil
}

func SetOpenRouterAPIKey(key string) error {
	config, err := LoadConfig()
	if err != nil {
		return err
	}
	config.OpenRouterAPIKey = &key
	return SaveConfig(config)
}

func GetProvider() (string, error) {
	config, err := LoadConfig()
	if err != nil {
		return "auto", err
	}
	if config.Provider == nil || *config.Provider == "" {
		return "auto", nil
	}
	return *config.Provider, nil
}

func SetProvider(provider string) error {
	config, err := LoadConfig()
	if err != nil {
		return err
	}
	config.Provider = &provider
	return SaveConfig(config)
}

func GetSecretID() (string, error) {
	config, err := LoadConfig()
	if err != nil {
		return "", err
	}
	if config.SecretID == nil {
		return "", nil
	}
	return *config.SecretID, nil
}

func SetSecretID(secretID string) error {
	config, err := LoadConfig()
	if err != nil {
		return err
	}
	config.SecretID = &secretID
	return SaveConfig(config)
}

func GetSelectedModel() (string, error) {
	config, err := LoadConfig()
	if err != nil {
		return "gpt-4o-mini", err
	}
	if config.SelectedModel == nil {
		return "gpt-4o-mini", nil
	}
	return *config.SelectedModel, nil
}

func SetSelectedModel(model string) error {
	config, err := LoadConfig()
	if err != nil {
		return err
	}
	config.SelectedModel = &model
	return SaveConfig(config)
}
