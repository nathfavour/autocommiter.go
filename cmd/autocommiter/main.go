package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/fatih/color"
	"github.com/nathfavour/autocommiter.go/internal/anyisland"
	"github.com/nathfavour/autocommiter.go/internal/auth"
	"github.com/nathfavour/autocommiter.go/internal/config"
	"github.com/nathfavour/autocommiter.go/internal/git"
	"github.com/nathfavour/autocommiter.go/internal/models"
	"github.com/nathfavour/autocommiter.go/internal/processor"
	"github.com/nathfavour/autocommiter.go/internal/provider"
	"github.com/spf13/cobra"
)

var (
	rootCmd = &cobra.Command{
		Use:   "autocommiter",
		Short: "Auto-generate git commit messages using AI",
	}
	repoPath     string
	noPush       bool
	noSecure     bool
	force        bool
	user         string
	providerFlag string
	secretIDFlag string

	// Version metadata fallbacks
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	// Auto-register with Anyisland if available
	anyisland.Register()

	// Dynamically populate version info from build info
	if info, ok := debug.ReadBuildInfo(); ok {
		if info.Main.Version != "" && info.Main.Version != "(devel)" {
			version = info.Main.Version
		}
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				commit = setting.Value
			case "vcs.time":
				date = setting.Value
			}
		}
	}

	rootCmd.Version = fmt.Sprintf("%s (%s, %s)", version, commit, date)
	rootCmd.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		config.SetCLIOverrides(providerFlag, secretIDFlag)
		if user != "" && cmd.Name() != "fix" {
			return processor.SetupUser(repoPath, user)
		}
		return nil
	}
	rootCmd.RunE = func(cmd *cobra.Command, args []string) error {
		return processor.GenerateCommit(repoPath, noPush, noSecure, force)
	}

	rootCmd.PersistentFlags().StringVarP(&repoPath, "repo", "r", "", "Path to git repository (defaults to current directory)")
	rootCmd.PersistentFlags().BoolVarP(&noPush, "no-push", "n", false, "Skip pushing after commit")
	rootCmd.PersistentFlags().BoolVar(&noSecure, "no-secure", false, "Skip SECURE_MODE checks for this run")
	rootCmd.PersistentFlags().BoolVarP(&force, "force", "f", false, "Don't ask for confirmation before committing")
	rootCmd.PersistentFlags().StringVarP(&user, "user", "u", "", "Set default GitHub user for this repository")
	rootCmd.PersistentFlags().StringVar(&providerFlag, "provider", "", "AI provider: auto, openrouter, or github")
	rootCmd.PersistentFlags().StringVar(&secretIDFlag, "secret-id", "", "Kylrix vault secret ID (or share URL) used to resolve API keys")

	var generateCmd = &cobra.Command{
		Use:   "generate",
		Short: "Generate commit message and commit changes",
		RunE: func(cmd *cobra.Command, args []string) error {
			return processor.GenerateCommit(repoPath, noPush, noSecure, force)
		},
	}
	rootCmd.AddCommand(generateCmd)

	var generateMessageCmd = &cobra.Command{
		Use:   "generate-message",
		Short: "Generate and output only the commit message (no commit/push)",
		RunE: func(cmd *cobra.Command, args []string) error {
			msg, err := processor.GenerateMessage(repoPath, nil)
			if err != nil {
				return err
			}
			fmt.Print(msg)
			return nil
		},
	}
	rootCmd.AddCommand(generateMessageCmd)

	var jsonOutput bool
	var listReposCmd = &cobra.Command{
		Use:   "list-repos",
		Short: "List all git repositories in the specified path",
		Run: func(cmd *cobra.Command, args []string) {
			path := repoPath
			if path == "" {
				path = "."
			}
			repos := git.DiscoverRepositories(path)
			if jsonOutput {
				data, _ := json.Marshal(repos)
				fmt.Print(string(data))
			} else {
				for _, r := range repos {
					fmt.Println(r)
				}
			}
		},
	}
	listReposCmd.Flags().BoolVar(&jsonOutput, "json", false, "Output in JSON format")
	rootCmd.AddCommand(listReposCmd)

	var prepareCmd = &cobra.Command{
		Use:   "prepare",
		Short: "Prepare a repository ( stage changes and ensure gitignore safety)",
		RunE: func(cmd *cobra.Command, args []string) error {
			path := repoPath
			if path == "" {
				path = "."
			}
			if err := processor.EnsureGitignoreSafety(path); err != nil {
				return err
			}
			return git.StageAllChanges(path)
		},
	}
	rootCmd.AddCommand(prepareCmd)

	var summarizeCmd = &cobra.Command{
		Use:   "summarize",
		Short: "Summarize changes in a repository as JSON",
		RunE: func(cmd *cobra.Command, args []string) error {
			path := repoPath
			if path == "" {
				path = "."
			}
			fileChanges, err := processor.GetSummarizedChanges(path)
			if err != nil {
				return err
			}
			fmt.Print(fileChanges)
			return nil
		},
	}
	rootCmd.AddCommand(summarizeCmd)

	var setApiKeyCmd = &cobra.Command{
		Use:   "set-api-key [KEY]",
		Short: "Set an API key (GitHub Models or OpenRouter)",
		Long:  "Set your API key. Use --provider openrouter for an OpenRouter key, or pass a key starting with 'sk-or-' to auto-detect OpenRouter. GitHub Models keys are optional if you are authenticated with the GitHub CLI ('gh auth login').",
		RunE: func(cmd *cobra.Command, args []string) error {
			label := "API"
			selected := provider.Normalize(providerFlag)
			if selected == "openrouter" {
				label = "OpenRouter API"
			} else if selected == "github" {
				label = "GitHub API"
			}
			var key string
			if len(args) > 0 {
				key = strings.TrimSpace(args[0])
			} else {
				fmt.Print(color.CyanString("Enter %s key (will be stored securely): ", label))
				reader := bufio.NewReader(os.Stdin)
				key, _ = reader.ReadString('\n')
				key = strings.TrimSpace(key)
			}

			if key == "" {
				return fmt.Errorf("API key cannot be empty")
			}

			isOpenRouter := selected == "openrouter" || (selected != "github" && strings.HasPrefix(strings.ToLower(key), "sk-or-"))
			if isOpenRouter {
				if err := config.SetOpenRouterAPIKey(key); err != nil {
					return err
				}
				if err := config.SetProvider("openrouter"); err != nil {
					return err
				}
				color.Green("✓ OpenRouter API key saved!")
				return nil
			}

			if err := config.SetAPIKey(key); err != nil {
				return err
			}
			if selected == "github" {
				if err := config.SetProvider("github"); err != nil {
					return err
				}
			}
			color.Green("✓ GitHub API key saved!")
			return nil
		},
	}
	rootCmd.AddCommand(setApiKeyCmd)

	var rawKey bool
	var getApiKeyCmd = &cobra.Command{
		Use:   "get-api-key",
		Short: "Get stored API key",
		Run: func(cmd *cobra.Command, args []string) {
			cfg, _ := config.LoadMergedConfig(repoPath)
			orKey := ""
			if cfg.OpenRouterAPIKey != nil {
				orKey = strings.TrimSpace(*cfg.OpenRouterAPIKey)
			}
			key, _ := config.GetAPIKey()
			token := auth.GetToken(key)

			selected := provider.Normalize(providerFlag)
			showOpenRouter := selected == "openrouter" || (selected != "github" && key == "" && token == "" && orKey != "")
			if showOpenRouter {
				if rawKey {
					fmt.Print(orKey)
					return
				}
				if orKey != "" {
					masked := "****"
					if len(orKey) > 8 {
						masked = orKey[:4] + "..." + orKey[len(orKey)-4:]
					}
					color.Cyan("🔑 OpenRouter API Key: %s", color.YellowString(masked))
				} else {
					color.Yellow("ℹ️ No OpenRouter API key set.")
					color.Cyan("👉 Use 'set-api-key --provider openrouter <key>' or configure a Kylrix secret ID")
				}
				return
			}

			if rawKey {
				if token != "" {
					fmt.Print(token)
				}
				return
			}

			if key != "" {
				masked := "****"
				if len(key) > 8 {
					masked = key[:4] + "..." + key[len(key)-4:]
				}
				color.Cyan("🔑 API Key: %s", color.YellowString(masked))
			} else {
				if token != "" {
					user := auth.GetGithubUser()
					color.Green("✓ Authenticated via GitHub CLI (%s)", user)
				} else {
					color.Yellow("ℹ️ No API key set and GitHub CLI not authenticated.")
					color.Cyan("👉 Use 'set-api-key' or run 'gh auth login'")
				}
			}
		},
	}
	getApiKeyCmd.Flags().BoolVar(&rawKey, "raw", false, "Output raw token (useful for scripting)")
	rootCmd.AddCommand(getApiKeyCmd)

	var refreshModelsCmd = &cobra.Command{
		Use:   "refresh-models",
		Short: "Refresh available AI models from the configured provider",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _ := config.LoadMergedConfig(repoPath)
			resolved, err := provider.Resolve(cfg, repoPath)
			if err != nil {
				return err
			}

			if resolved.Provider == "openrouter" {
				color.Cyan("🔄 Fetching models from OpenRouter API...")
				success, msg, count, err := models.RefreshOpenRouterModelList(resolved.APIKey)
				if err != nil {
					return err
				}
				if success {
					color.Green("✓ %d OpenRouter models cached", count)
				} else {
					color.Red("✗ %s", msg)
				}
				return nil
			}

			color.Cyan("🔄 Fetching models from GitHub Models API...")
			success, msg, count, err := models.RefreshModelList(resolved.APIKey)
			if err != nil {
				return err
			}

			if success {
				color.Green("✓ %d models cached", count)
			} else {
				color.Red("✗ %s", msg)
			}
			return nil
		},
	}
	rootCmd.AddCommand(refreshModelsCmd)

	var listModelsCmd = &cobra.Command{
		Use:   "list-models",
		Short: "List available AI models",
		RunE: func(cmd *cobra.Command, args []string) error {
			available, err := models.ListAvailableModelsForProvider(providerForModelCommands())
			if err != nil {
				return err
			}
			current, _ := config.GetSelectedModel()

			color.New(color.FgCyan, color.Bold).Println("📋 Available Models:")
			for _, m := range available {
				marker := " "
				if m.ID == current {
					marker = "→"
				}
				color.Green("%s %s", marker, color.CyanString(m.Name))
				if m.FriendlyName != nil {
					color.New(color.Faint).Printf("   %s\n", *m.FriendlyName)
				}
				if m.Summary != nil {
					color.New(color.Faint).Printf("   %s\n", *m.Summary)
				}
				fmt.Println()
			}
			return nil
		},
	}
	rootCmd.AddCommand(listModelsCmd)

	var selectModelCmd = &cobra.Command{
		Use:   "select-model",
		Short: "Select default AI model",
		RunE: func(cmd *cobra.Command, args []string) error {
			available, err := models.ListAvailableModelsForProvider(providerForModelCommands())
			if err != nil || len(available) == 0 {
				return fmt.Errorf("no models available")
			}

			color.New(color.FgCyan, color.Bold).Println("🤖 Select a Model:")
			for i, m := range available {
				friendly := m.Name
				if m.FriendlyName != nil {
					friendly = *m.FriendlyName
				}
				fmt.Printf("%d. %s (%s)\n", i+1, color.CyanString(m.Name), color.New(color.Faint).Sprint(friendly))
			}

			fmt.Print(color.CyanString("\nEnter choice (1-%d): ", len(available)))
			reader := bufio.NewReader(os.Stdin)
			input, _ := reader.ReadString('\n')
			choice, err := strconv.Atoi(strings.TrimSpace(input))
			if err != nil || choice < 1 || choice > len(available) {
				return fmt.Errorf("invalid choice")
			}

			selected := available[choice-1]
			if err := config.SetSelectedModel(selected.ID); err != nil {
				return err
			}
			color.Green("✓ Selected: %s", color.CyanString(selected.Name))
			return nil
		},
	}
	rootCmd.AddCommand(selectModelCmd)

	var rawModel bool
	var getModelCmd = &cobra.Command{
		Use:   "get-model",
		Short: "Get current default model",
		Run: func(cmd *cobra.Command, args []string) {
			model, _ := config.GetSelectedModel()
			if rawModel {
				fmt.Print(model)
				return
			}
			color.Cyan("🤖 Current Model: %s", color.YellowString(model))
		},
	}
	getModelCmd.Flags().BoolVar(&rawModel, "raw", false, "Output raw model ID")
	rootCmd.AddCommand(getModelCmd)

	var toggleGitmojiCmd = &cobra.Command{
		Use:   "toggle-gitmoji",
		Short: "Enable/disable gitmoji prefixes",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _ := config.LoadConfig()
			current := false
			if cfg.EnableGitmoji != nil {
				current = *cfg.EnableGitmoji
			}
			newVal := !current
			cfg.EnableGitmoji = &newVal
			if err := config.SaveConfig(cfg); err != nil {
				return err
			}

			if newVal {
				color.Green("✓ Gitmoji enabled")
			} else {
				color.Green("✓ Gitmoji %s", color.YellowString("disabled"))
			}
			return nil
		},
	}
	rootCmd.AddCommand(toggleGitmojiCmd)

	var toggleSkipConfirmationCmd = &cobra.Command{
		Use:   "toggle-skip-confirmation",
		Short: "Enable/disable skipping commit confirmation",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _ := config.LoadConfig()
			current := false
			if cfg.SkipConfirmation != nil {
				current = *cfg.SkipConfirmation
			}
			newVal := !current
			cfg.SkipConfirmation = &newVal
			if err := config.SaveConfig(cfg); err != nil {
				return err
			}

			if newVal {
				color.Green("✓ Skip Confirmation enabled")
			} else {
				color.Green("✓ Skip Confirmation %s", color.YellowString("disabled"))
			}
			return nil
		},
	}
	rootCmd.AddCommand(toggleSkipConfirmationCmd)

	var toggleSecureModeCmd = &cobra.Command{
		Use:   "toggle-secure-mode",
		Short: "Enable/disable SECURE_MODE (detect sensitive/bulky files)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _ := config.LoadConfig()
			current := true
			if cfg.SecureMode != nil {
				current = *cfg.SecureMode
			}
			newVal := !current
			cfg.SecureMode = &newVal
			if err := config.SaveConfig(cfg); err != nil {
				return err
			}

			if newVal {
				color.Green("✓ SECURE_MODE enabled")
			} else {
				color.Green("✓ SECURE_MODE %s", color.YellowString("disabled"))
			}
			return nil
		},
	}
	rootCmd.AddCommand(toggleSecureModeCmd)

	var toggleSecurePiiCmd = &cobra.Command{
		Use:   "toggle-secure-pii",
		Short: "Enable/disable PII/Leak detection in code diffs",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _ := config.LoadConfig()
			current := true
			if cfg.SecureDetectPII != nil {
				current = *cfg.SecureDetectPII
			}
			newVal := !current
			cfg.SecureDetectPII = &newVal
			if err := config.SaveConfig(cfg); err != nil {
				return err
			}

			if newVal {
				color.Green("✓ PII detection enabled")
			} else {
				color.Green("✓ PII detection %s", color.YellowString("disabled"))
			}
			return nil
		},
	}
	rootCmd.AddCommand(toggleSecurePiiCmd)

	var toggleSecureBulkyCmd = &cobra.Command{
		Use:   "toggle-secure-bulky",
		Short: "Enable/disable sensitive/bulky file detection",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _ := config.LoadConfig()
			current := true
			if cfg.SecureDetectBulky != nil {
				current = *cfg.SecureDetectBulky
			}
			newVal := !current
			cfg.SecureDetectBulky = &newVal
			if err := config.SaveConfig(cfg); err != nil {
				return err
			}

			if newVal {
				color.Green("✓ Bulky file detection enabled")
			} else {
				color.Green("✓ Bulky file detection %s", color.YellowString("disabled"))
			}
			return nil
		},
	}
	rootCmd.AddCommand(toggleSecureBulkyCmd)

	var setSecretIDCmd = &cobra.Command{
		Use:   "set-secret-id [ID|SHARE_URL]",
		Short: "Set the Kylrix vault secret ID used to resolve API keys",
		Long:  "Store a Kylrix vault secret ID (or public share URL) in config. Autocommiter resolves it via Kylrix MCP and reads OpenRouter env vars from the secret.",
		RunE: func(cmd *cobra.Command, args []string) error {
			var id string
			if len(args) > 0 {
				id = strings.TrimSpace(args[0])
			} else {
				fmt.Print(color.CyanString("Enter Kylrix secret ID or share URL: "))
				reader := bufio.NewReader(os.Stdin)
				id, _ = reader.ReadString('\n')
				id = strings.TrimSpace(id)
			}
			if id == "" {
				return fmt.Errorf("secret ID cannot be empty")
			}
			if err := config.SetSecretID(id); err != nil {
				return err
			}
			color.Green("✓ Kylrix secret ID saved!")
			return nil
		},
	}
	rootCmd.AddCommand(setSecretIDCmd)

	var rawSecretID bool
	var getSecretIDCmd = &cobra.Command{
		Use:   "get-secret-id",
		Short: "Show the configured Kylrix secret ID",
		Run: func(cmd *cobra.Command, args []string) {
			id, _ := config.GetSecretID()
			if rawSecretID {
				fmt.Print(id)
				return
			}
			if id != "" {
				color.Cyan("🔐 Kylrix Secret ID: %s", color.YellowString(id))
			} else {
				color.Yellow("ℹ️ No Kylrix secret ID set. Use 'set-secret-id <id>' or --secret-id")
			}
		},
	}
	getSecretIDCmd.Flags().BoolVar(&rawSecretID, "raw", false, "Output raw secret ID")
	rootCmd.AddCommand(getSecretIDCmd)

	var setProviderCmd = &cobra.Command{
		Use:   "set-provider [auto|openrouter|github]",
		Short: "Set the AI provider",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				current, _ := config.GetProvider()
				color.Cyan("🤖 Current Provider: %s", color.YellowString(current))
				return nil
			}
			normalized := provider.Normalize(args[0])
			if normalized != "auto" && normalized != "openrouter" && normalized != "github" {
				return fmt.Errorf("unsupported provider %q (use auto, openrouter, or github)", args[0])
			}
			if err := config.SetProvider(normalized); err != nil {
				return err
			}
			color.Green("✓ Provider set to %s", color.CyanString(normalized))
			return nil
		},
	}
	rootCmd.AddCommand(setProviderCmd)

	var getConfigCmd = &cobra.Command{
		Use:   "get-config",
		Short: "Display current configuration",
		Run: func(cmd *cobra.Command, args []string) {
			cfg, _ := config.LoadMergedConfig(repoPath)
			color.New(color.FgCyan, color.Bold).Println("⚙️  Configuration:")

			color.Cyan("Authentication:")
			if cfg.APIKey != nil && *cfg.APIKey != "" {
				key := *cfg.APIKey
				masked := "****"
				if len(key) > 8 {
					masked = key[:4] + "..." + key[len(key)-4:]
				}
				fmt.Printf("  Manual: %s\n", color.YellowString(masked))
			} else {
				token := auth.GetToken("")
				if token != "" {
					user := auth.GetGithubUser()
					color.Green("  GitHub CLI: Authenticated (%s)", user)
				} else {
					color.Red("  Not Authenticated")
					color.New(color.Faint).Println("  (Use 'set-api-key' or 'gh auth login')")
				}
			}

			color.Cyan("\nProvider:")
			cfgProvider := "auto"
			if cfg.Provider != nil && *cfg.Provider != "" {
				cfgProvider = *cfg.Provider
			}
			fmt.Printf("  %s\n", color.YellowString(cfgProvider))

			color.Cyan("\nOpenRouter API Key:")
			if cfg.OpenRouterAPIKey != nil && *cfg.OpenRouterAPIKey != "" {
				key := *cfg.OpenRouterAPIKey
				masked := "****"
				if len(key) > 8 {
					masked = key[:4] + "..." + key[len(key)-4:]
				}
				fmt.Printf("  %s\n", color.YellowString(masked))
			} else {
				color.New(color.Faint).Println("  Not set (can be read from Kylrix secret / OPENROUTER_API_KEY)")
			}

			color.Cyan("\nKylrix Secret ID:")
			if cfg.SecretID != nil && *cfg.SecretID != "" {
				fmt.Printf("  %s\n", color.YellowString(*cfg.SecretID))
			} else {
				color.New(color.Faint).Println("  Not set (use 'set-secret-id' or --secret-id)")
			}

			color.Cyan("\nMCP (Kylrix):")
			mcpMode := "auto (cloud https://kylrix.tech/mcp, Kylrix CLI fallback, local fallback)"
			mcpURL := "https://kylrix.tech/mcp"
			if cfg.MCP != nil {
				if cfg.MCP.Mode != "" {
					mcpMode = cfg.MCP.Mode
				}
				if cfg.MCP.URL != "" {
					mcpURL = cfg.MCP.URL
				}
			}
			fmt.Printf("  Mode: %s\n", color.YellowString(mcpMode))
			fmt.Printf("  Endpoint: %s\n", color.YellowString(mcpURL))

			color.Cyan("\nSelected Model:")
			model := "gpt-4o-mini"
			if cfg.SelectedModel != nil {
				model = *cfg.SelectedModel
			}
			fmt.Printf("  %s\n", color.YellowString(model))

			color.Cyan("\nGitmoji Enabled:")
			gitmoji := false
			if cfg.EnableGitmoji != nil {
				gitmoji = *cfg.EnableGitmoji
			}
			if gitmoji {
				color.Green("  Yes")
			} else {
				color.Red("  No")
			}

			color.Cyan("\nUpdate Gitignore:")
			update := false
			if cfg.UpdateGitignore != nil {
				update = *cfg.UpdateGitignore
			}
			if update {
				color.Green("  Yes")
			} else {
				color.Red("  No")
			}

			color.Cyan("\nSkip Confirmation:")
			skip := false
			if cfg.SkipConfirmation != nil {
				skip = *cfg.SkipConfirmation
			}
			if skip {
				color.Green("  Yes")
			} else {
				color.Red("  No")
			}

			color.Cyan("\nSECURE_MODE Enabled:")
			secure := true
			if cfg.SecureMode != nil {
				secure = *cfg.SecureMode
			}
			if secure {
				color.Green("  Yes")

				// Sub-configs
				pii := true
				if cfg.SecureDetectPII != nil {
					pii = *cfg.SecureDetectPII
				}
				bulky := true
				if cfg.SecureDetectBulky != nil {
					bulky = *cfg.SecureDetectBulky
				}

				fmt.Printf("  - Detect PII/Leaks:   %s\n", formatBool(pii))
				fmt.Printf("  - Detect Bulky Files: %s\n", formatBool(bulky))
			} else {
				color.Red("  No")
			}

			color.Cyan("\nAnyisland Managed:")
			if anyisland.IsManaged() {
				color.Green("  Yes (Pulse Active)")
			} else {
				color.Red("  No")
			}

			color.Cyan("\nFork Sync Enabled:")
			forkSync := false
			if cfg.EnableForkSync != nil {
				forkSync = *cfg.EnableForkSync
			}
			if forkSync {
				target := "Current User"
				if cfg.ForkUsername != nil && *cfg.ForkUsername != "" {
					target = *cfg.ForkUsername
				}
				color.Green("  Yes (Target: %s)", target)
			} else {
				color.Red("  No")
			}
		},
	}
	rootCmd.AddCommand(getConfigCmd)

	var resetConfigCmd = &cobra.Command{
		Use:   "reset-config",
		Short: "Reset configuration to defaults",
		RunE: func(cmd *cobra.Command, args []string) error {
			defaultCfg := config.DefaultConfig()
			if err := config.SaveConfig(defaultCfg); err != nil {
				return err
			}
			color.Green("✓ Configuration reset to defaults!")
			return nil
		},
	}
	rootCmd.AddCommand(resetConfigCmd)

	var versionCmd = &cobra.Command{
		Use:   "version",
		Short: "Print the version number of autocommiter",
		Run: func(cmd *cobra.Command, args []string) {
			color.Cyan("autocommiter %s", version)
			fmt.Printf("Commit: %s\n", commit)
			fmt.Printf("Build Date: %s\n", date)
		},
	}
	rootCmd.AddCommand(versionCmd)

	var fixCmd = &cobra.Command{
		Use:   "fix",
		Short: "Repair the last commit with a different GitHub account",
		RunE: func(cmd *cobra.Command, args []string) error {
			path := repoPath
			if path == "" {
				path = "."
			}
			return processor.FixLastCommit(path, user)
		},
	}
	rootCmd.AddCommand(fixCmd)

	var cleanCmd = &cobra.Command{
		Use:   "clean",
		Short: "Remove all application data and reset configuration",
		RunE: func(cmd *cobra.Command, args []string) error {
			return performClean()
		},
	}
	rootCmd.AddCommand(cleanCmd)

	var shouldClean bool
	var uninstallCmd = &cobra.Command{
		Use:   "uninstall",
		Short: "Remove autocommiter binary",
		RunE: func(cmd *cobra.Command, args []string) error {
			return performUninstall(shouldClean)
		},
	}
	uninstallCmd.Flags().BoolVar(&shouldClean, "clean", false, "Remove autocommiter binary and all configuration data")
	rootCmd.AddCommand(uninstallCmd)

	var applyChanges bool
	var analyzeCmd = &cobra.Command{
		Use:   "analyze",
		Short: "Analyze and suggest account/config improvements",
		RunE: func(cmd *cobra.Command, args []string) error {
			return processor.AnalyzeRepo(repoPath, applyChanges)
		},
	}
	analyzeCmd.Flags().BoolVarP(&applyChanges, "apply", "a", false, "Apply suggested changes automatically")
	rootCmd.AddCommand(analyzeCmd)

	var syncCmd = &cobra.Command{
		Use:   "sync [USER]",
		Short: "Manually sync personal fork with upstream (requires 'gh' CLI)",
		RunE: func(cmd *cobra.Command, args []string) error {
			targetUser := ""
			if len(args) > 0 {
				targetUser = args[0]
			}
			return processor.SyncRepoFork(repoPath, targetUser)
		},
	}
	rootCmd.AddCommand(syncCmd)

	var toggleForkSyncCmd = &cobra.Command{
		Use:   "toggle-fork-sync",
		Short: "Enable/disable automatic fork syncing after push",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _ := config.LoadConfig()
			current := false
			if cfg.EnableForkSync != nil {
				current = *cfg.EnableForkSync
			}
			newVal := !current
			cfg.EnableForkSync = &newVal
			if err := config.SaveConfig(cfg); err != nil {
				return err
			}

			if newVal {
				color.Green("✓ Fork Sync enabled")
			} else {
				color.Green("✓ Fork Sync %s", color.YellowString("disabled"))
			}
			return nil
		},
	}
	rootCmd.AddCommand(toggleForkSyncCmd)

	var setForkUserCmd = &cobra.Command{
		Use:   "set-fork-user [USER]",
		Short: "Set default target user for fork syncing",
		RunE: func(cmd *cobra.Command, args []string) error {
			var user string
			if len(args) > 0 {
				user = args[0]
			} else {
				fmt.Print(color.CyanString("Enter target GitHub username for forks: "))
				reader := bufio.NewReader(os.Stdin)
				user, _ = reader.ReadString('\n')
				user = strings.TrimSpace(user)
			}

			if user == "" {
				return fmt.Errorf("username cannot be empty")
			}

			cfg, _ := config.LoadConfig()
			cfg.ForkUsername = &user
			if err := config.SaveConfig(cfg); err != nil {
				return err
			}
			color.Green("✓ Fork target user set to: %s", user)
			return nil
		},
	}
	rootCmd.AddCommand(setForkUserCmd)

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func providerForModelCommands() string {
	cfg, _ := config.LoadMergedConfig(repoPath)
	p := "auto"
	if cfg.Provider != nil {
		p = provider.Normalize(*cfg.Provider)
	}
	if p == "openrouter" || p == "github" {
		return p
	}
	if cfg.OpenRouterAPIKey != nil && strings.TrimSpace(*cfg.OpenRouterAPIKey) != "" {
		return "openrouter"
	}
	if cfg.SecretID != nil && strings.TrimSpace(*cfg.SecretID) != "" {
		return "openrouter"
	}
	for _, entry := range os.Environ() {
		eq := strings.Index(entry, "=")
		if eq > 0 && strings.Contains(strings.ToLower(entry[:eq]), "openrouter") && strings.TrimSpace(entry[eq+1:]) != "" {
			return "openrouter"
		}
	}
	return "github"
}

func formatBool(b bool) string {
	if b {
		return color.GreenString("Yes")
	}
	return color.RedString("No")
}

func performClean() error {
	// Clean up application data directory
	dataDir, _ := config.GetDataDir()
	if dataDir != "" {
		if _, err := os.Stat(dataDir); err == nil {
			color.Cyan("🗑️ Removing application data directory: %s", dataDir)
			err := os.RemoveAll(dataDir)
			if err != nil {
				return fmt.Errorf("failed to remove data directory: %w", err)
			}
		}
	}

	// Also clean up legacy files if they exist
	home, _ := os.UserHomeDir()
	if home != "" {
		legacyConfig := filepath.Join(home, ".autocommiter.json")
		legacyModels := filepath.Join(home, ".autocommiter.models.json")
		_ = os.Remove(legacyConfig)
		_ = os.Remove(legacyModels)
	}

	color.Green("✨ All application data and configuration have been cleared.")
	return nil
}

func performUninstall(clean bool) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("could not find executable path: %w", err)
	}

	if clean {
		if err := performClean(); err != nil {
			return err
		}
	}

	color.Red("🧼 Uninstalling autocommiter...")
	color.New(color.Faint).Printf("Removing binary at: %s\n", exe)

	err = os.Remove(exe)
	if err != nil {
		return fmt.Errorf("failed to remove binary: %w (try running with sudo)", err)
	}

	color.Green("✨ autocommiter has been uninstalled.")
	return nil
}
