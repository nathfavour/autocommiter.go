package kylrix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/nathfavour/autocommiter.go/internal/config"
	"github.com/nathfavour/autocommiter.go/internal/mcp"
)

const DefaultMCPURL = "https://kylrix.tech/mcp"

type Candidate struct {
	Name   string
	Value  string
	Source string
}

func kylrixHome() string {
	if override := strings.TrimSpace(os.Getenv("KYLRIX_HOME")); override != "" {
		return override
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".kylrix")
}

// DiscoverToken looks for a Kylrix PAT/agent token in config, environment, and
// the local Kylrix CLI credential files.
func DiscoverToken(cfg config.MCPConfig) string {
	if token := strings.TrimSpace(cfg.Token); token != "" {
		return token
	}
	for _, name := range []string{"KYLRIX_API_KEY", "KYLRIX_PAT", "KYLRIX_TOKEN", "KYLRIX_API_TOKEN"} {
		if token := strings.TrimSpace(os.Getenv(name)); token != "" {
			return token
		}
	}

	home := kylrixHome()
	if home != "" {
		for _, rel := range []string{
			filepath.Join("credentials", "pat.key"),
			filepath.Join("credentials", "user.key"),
			filepath.Join("credentials", "workspace.key"),
		} {
			if b, err := os.ReadFile(filepath.Join(home, rel)); err == nil {
				if token := strings.TrimSpace(string(b)); token != "" {
					return token
				}
			}
		}

		if token := tokenFromCLIConfig(filepath.Join(home, "config.json")); token != "" {
			return token
		}

		agentsDir := filepath.Join(home, "agents")
		if entries, err := os.ReadDir(agentsDir); err == nil {
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
					continue
				}
				b, err := os.ReadFile(filepath.Join(agentsDir, entry.Name()))
				if err != nil {
					continue
				}
				var parsed struct {
					AgentToken string `json:"agentToken"`
				}
				if json.Unmarshal(b, &parsed) == nil {
					if token := strings.TrimSpace(parsed.AgentToken); token != "" {
						return token
					}
				}
			}
		}
	}
	return ""
}

func tokenFromCLIConfig(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var parsed struct {
		Token         string `json:"token"`
		CurrentServer string `json:"currentServer"`
		Servers       map[string]struct {
			ActiveAccountID string `json:"activeAccountId"`
			Accounts        map[string]struct {
				Token string `json:"token"`
			} `json:"accounts"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return ""
	}
	if server, ok := parsed.Servers[parsed.CurrentServer]; ok {
		if account, ok := server.Accounts[server.ActiveAccountID]; ok && strings.TrimSpace(account.Token) != "" {
			return strings.TrimSpace(account.Token)
		}
	}
	serverKeys := make([]string, 0, len(parsed.Servers))
	for key := range parsed.Servers {
		serverKeys = append(serverKeys, key)
	}
	sort.Strings(serverKeys)
	for _, key := range serverKeys {
		server := parsed.Servers[key]
		if account, ok := server.Accounts[server.ActiveAccountID]; ok && strings.TrimSpace(account.Token) != "" {
			return strings.TrimSpace(account.Token)
		}
		accountKeys := make([]string, 0, len(server.Accounts))
		for accountKey := range server.Accounts {
			accountKeys = append(accountKeys, accountKey)
		}
		sort.Strings(accountKeys)
		for _, accountKey := range accountKeys {
			if token := strings.TrimSpace(server.Accounts[accountKey].Token); token != "" {
				return token
			}
		}
	}
	return strings.TrimSpace(parsed.Token)
}

func resolveCloudURL(cfg config.MCPConfig) (string, error) {
	raw := strings.TrimSpace(cfg.URL)
	if raw == "" {
		if base := strings.TrimSpace(os.Getenv("KYLRIX_API_URL")); base != "" {
			raw = base
		} else if base := strings.TrimSpace(os.Getenv("KYLRIX_BASE_URL")); base != "" {
			raw = base
		} else {
			raw = DefaultMCPURL
		}
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid Kylrix MCP URL %q: %w", raw, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("unsupported Kylrix MCP URL scheme %q", parsed.Scheme)
	}
	path := strings.TrimRight(parsed.Path, "/")
	if path == "" {
		parsed.Path = "/mcp"
	} else if !strings.HasSuffix(path, "/mcp") {
		parsed.Path = path + "/mcp"
	} else {
		parsed.Path = path
	}
	return parsed.String(), nil
}

// ResolveSecret fetches the vault item and returns its environment variables.
// Auto mode tries cloud MCP (https://kylrix.tech/mcp) first, then the already
// authenticated Kylrix CLI session, then local `kylrix mcp` stdio.
func ResolveSecret(secretRef string, mcpCfg config.MCPConfig) (map[string]string, error) {
	secretRef = strings.TrimSpace(secretRef)
	if secretRef == "" {
		return nil, fmt.Errorf("secret id is empty")
	}
	mode := strings.ToLower(strings.TrimSpace(mcpCfg.Mode))
	switch mode {
	case "local", "stdio":
		return resolveViaLocal(secretRef, mcpCfg)
	case "cloud", "http", "remote":
		return resolveViaCloud(secretRef, mcpCfg)
	case "cli", "command":
		return resolveViaCLI(secretRef, mcpCfg)
	case "", "auto":
		env, cloudErr := resolveViaCloud(secretRef, mcpCfg)
		if cloudErr == nil {
			return env, nil
		}
		env, cliErr := resolveViaCLI(secretRef, mcpCfg)
		if cliErr == nil {
			return env, nil
		}
		env, localErr := resolveViaLocal(secretRef, mcpCfg)
		if localErr == nil {
			return env, nil
		}
		return nil, fmt.Errorf("cloud MCP failed: %v; Kylrix CLI failed: %v; local MCP fallback failed: %v", cloudErr, cliErr, localErr)
	default:
		return nil, fmt.Errorf("unknown MCP mode %q (use auto, cloud, cli, or local)", mcpCfg.Mode)
	}
}

func resolveViaCloud(secretRef string, mcpCfg config.MCPConfig) (map[string]string, error) {
	endpoint, err := resolveCloudURL(mcpCfg)
	if err != nil {
		return nil, err
	}
	token := DiscoverToken(mcpCfg)
	client := mcp.NewClient(mcp.Config{
		URL:       endpoint,
		Token:     token,
		Workspace: strings.TrimSpace(mcpCfg.Workspace),
		Timeout:   30 * time.Second,
	})
	defer client.Close()
	return resolveViaClient(client, secretRef)
}

func resolveViaLocal(secretRef string, mcpCfg config.MCPConfig) (map[string]string, error) {
	token := DiscoverToken(mcpCfg)
	var env []string
	if token != "" {
		env = append(env, "KYLRIX_API_KEY="+token, "KYLRIX_API_TOKEN="+token)
	}
	if ws := strings.TrimSpace(mcpCfg.Workspace); ws != "" {
		env = append(env, "KYLRIX_WORKSPACE_ID="+ws)
	}
	command := strings.TrimSpace(mcpCfg.Command)
	args := append([]string(nil), mcpCfg.Args...)
	client := mcp.NewClient(mcp.Config{
		Command: command,
		Args:    args,
		Env:     env,
		Timeout: 45 * time.Second,
	})
	defer client.Close()
	return resolveViaClient(client, secretRef)
}

func cliCommand(mcpCfg config.MCPConfig) string {
	if override := strings.TrimSpace(os.Getenv("KYLRIX_CLI")); override != "" {
		return override
	}
	if cmd := strings.TrimSpace(mcpCfg.Command); cmd != "" && filepath.Base(cmd) == "kylrix" {
		return cmd
	}
	return "kylrix"
}

func cliBaseURL(mcpCfg config.MCPConfig) string {
	raw := strings.TrimSpace(mcpCfg.URL)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	parsed.Path = strings.TrimSuffix(strings.TrimRight(parsed.Path, "/"), "/mcp")
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/")
}

func cliUsesAET(mcpCfg config.MCPConfig) bool {
	if token := strings.TrimSpace(mcpCfg.Token); token != "" {
		return strings.HasPrefix(token, "kyl_aet_")
	}
	return strings.HasPrefix(strings.TrimSpace(os.Getenv("KYLRIX_AGENT_KEY")), "kyl_aet_")
}

func cliEnv(mcpCfg config.MCPConfig) []string {
	env := append([]string(nil), os.Environ()...)
	env = append(env, "KYLRIX_NO_AUTO_UPDATE=1", "NO_COLOR=1")
	if token := strings.TrimSpace(mcpCfg.Token); token != "" {
		if strings.HasPrefix(token, "kyl_aet_") {
			env = append(env, "KYLRIX_AGENT_KEY="+token, "KYLRIX_API_KEY=")
		} else {
			env = append(env, "KYLRIX_API_KEY="+token, "KYLRIX_AGENT_KEY=")
		}
	}
	return env
}

func cliGlobalArgs(mcpCfg config.MCPConfig) []string {
	var args []string
	if base := cliBaseURL(mcpCfg); base != "" {
		args = append(args, "-u", base)
	}
	if ws := strings.TrimSpace(mcpCfg.Workspace); ws != "" {
		args = append(args, "-w", ws)
	}
	return args
}

func CLIAvailable(mcpCfg config.MCPConfig) bool {
	_, err := exec.LookPath(cliCommand(mcpCfg))
	return err == nil
}

func runKylrixCLI(command string, args []string, env []string, dir string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Env = env
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%s timed out after %s", command, timeout)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			detail := strings.TrimSpace(string(exitErr.Stderr))
			if len(detail) > 400 {
				detail = detail[:400] + "..."
			}
			if detail != "" {
				return nil, fmt.Errorf("%v: %s", err, detail)
			}
		}
		return nil, err
	}
	return out, nil
}

func parseInjectedOpenRouterEnv(output string) map[string]string {
	result := map[string]string{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		key := line[:eq]
		if !isEnvVarName(key) || !strings.Contains(strings.ToLower(key), "openrouter") {
			continue
		}
		result[key] = line[eq+1:]
	}
	return result
}

func isEnvVarName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' {
			continue
		}
		if i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

func envDumpCommand() []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/c", "set"}
	}
	return []string{"env"}
}

// resolveViaCLI leverages an already-authenticated Kylrix CLI session. It first
// reads the resolved env bundle via `kylrix env get --json`, then falls back to
// `kylrix env run ... -- env` injection (needed for agent-key/AET sessions).
func resolveViaCLI(secretRef string, mcpCfg config.MCPConfig) (map[string]string, error) {
	command := cliCommand(mcpCfg)
	env := cliEnv(mcpCfg)
	globalArgs := cliGlobalArgs(mcpCfg)

	var getErr error
	if !cliUsesAET(mcpCfg) {
		args := append(append([]string(nil), globalArgs...), "env", "get", secretRef, "--json")
		out, err := runKylrixCLI(command, args, env, "", 30*time.Second)
		if err == nil {
			parsed := ParseEnvContent(string(out))
			if len(parsed) > 0 {
				return parsed, nil
			}
			err = fmt.Errorf("CLI returned no environment variables")
		}
		getErr = err
	}

	runArgs := append(append([]string(nil), globalArgs...), "env", "run", secretRef, "--")
	runArgs = append(runArgs, envDumpCommand()...)
	out, runErr := runKylrixCLI(command, runArgs, env, "", 45*time.Second)
	if runErr == nil {
		injected := parseInjectedOpenRouterEnv(string(out))
		if len(injected) > 0 {
			return injected, nil
		}
		runErr = fmt.Errorf("CLI injected no OpenRouter variables")
	}
	if cliUsesAET(mcpCfg) || getErr == nil {
		if runErr != nil {
			return nil, runErr
		}
		return nil, fmt.Errorf("Kylrix CLI did not expose environment variables")
	}
	return nil, fmt.Errorf("kylrix env get failed: %v; kylrix env run injection failed: %v", getErr, runErr)
}

// ResolveProjectEnvViaCLI lets the Kylrix CLI auto-resolve the environment
// bundle for repoRoot (kylrix.json, SECRETS_ID, or repo identity matching) and
// injects its variables into a short-lived child process.
func ResolveProjectEnvViaCLI(repoRoot string, mcpCfg config.MCPConfig) (map[string]string, error) {
	command := cliCommand(mcpCfg)
	env := cliEnv(mcpCfg)
	args := append(append([]string(nil), cliGlobalArgs(mcpCfg)...), "env", "run", "--")
	args = append(args, envDumpCommand()...)
	out, err := runKylrixCLI(command, args, env, repoRoot, 45*time.Second)
	if err != nil {
		return nil, err
	}
	injected := parseInjectedOpenRouterEnv(string(out))
	if len(injected) == 0 {
		return nil, fmt.Errorf("Kylrix CLI injected no OpenRouter variables for this project")
	}
	return injected, nil
}

func resolveViaClient(client *mcp.Client, secretRef string) (map[string]string, error) {
	var result *mcp.ToolResult
	var err error
	if looksLikePublicRef(secretRef) {
		result, err = client.CallTool("resolve_public_vault_secret", map[string]any{
			"idOrShareUrl": secretRef,
			"format":       "env",
		})
		if err != nil {
			vaultResult, vaultErr := client.CallTool("get_vault_item", map[string]any{
				"id":     secretRef,
				"format": "env",
			})
			if vaultErr != nil {
				return nil, err
			}
			result = vaultResult
		}
	} else {
		result, err = client.CallTool("get_vault_item", map[string]any{
			"id":     secretRef,
			"format": "env",
		})
		if err != nil {
			publicResult, publicErr := client.CallTool("resolve_public_vault_secret", map[string]any{
				"idOrShareUrl": secretRef,
				"format":       "env",
			})
			if publicErr != nil {
				return nil, err
			}
			result = publicResult
		}
	}

	env, err := ParseSecretPayload(result.Text())
	if err != nil {
		return nil, err
	}
	if len(env) == 0 {
		return nil, fmt.Errorf("secret %q resolved but contained no environment variables", secretRef)
	}
	return env, nil
}

func looksLikePublicRef(ref string) bool {
	lower := strings.ToLower(ref)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return true
	}
	return strings.Contains(ref, "#") || strings.Contains(ref, "/")
}

// ParseEnvContent parses dotenv text, a JSON object, or a Kylrix custom-field
// array into key/value pairs.
func ParseEnvContent(raw string) map[string]string {
	result := map[string]string{}
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if trimmed == "" {
		return result
	}

	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			for key, value := range parsed {
				if key == "" || key == "SECRETS_ID" {
					continue
				}
				result[key] = stringifyValue(value)
			}
			return result
		}
	}

	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		var parsed []any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			for _, entry := range parsed {
				record, ok := entry.(map[string]any)
				if !ok {
					continue
				}
				key := firstString(record, "label", "key", "name")
				if key == "" || key == "SECRETS_ID" || strings.HasPrefix(key, "#") {
					continue
				}
				result[key] = stringifyValue(record["value"])
			}
			if len(result) > 0 {
				return result
			}
		}
	}

	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		eq := strings.Index(line, "=")
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		value := strings.TrimSpace(line[eq+1:])
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}
		if key == "" || key == "SECRETS_ID" {
			continue
		}
		result[key] = value
	}
	return result
}

// ParseSecretPayload extracts environment variables from a Kylrix vault item
// response payload (JSON or plain env text).
func ParseSecretPayload(raw string) (map[string]string, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if trimmed == "" {
		return nil, fmt.Errorf("empty secret payload")
	}

	var asString string
	if strings.HasPrefix(trimmed, "\"") && json.Unmarshal([]byte(trimmed), &asString) == nil {
		return ParseSecretPayload(asString)
	}

	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			out := map[string]string{}
			mergeSecretValue(parsed, out)
			if len(out) > 0 {
				return out, nil
			}
		}
	}

	env := ParseEnvContent(trimmed)
	if len(env) == 0 && strings.HasPrefix(strings.TrimSpace(trimmed), "sk-or-") && !strings.ContainsAny(trimmed, " \n") {
		env["OPENROUTER_API_KEY"] = strings.TrimSpace(trimmed)
	}
	return env, nil
}

func mergeSecretValue(parsed any, out map[string]string) {
	switch v := parsed.(type) {
	case map[string]any:
		mergeSecretMap(v, out)
	case []any:
		for _, entry := range v {
			if record, ok := entry.(map[string]any); ok {
				key := firstString(record, "label", "key", "name")
				if key != "" && key != "SECRETS_ID" {
					out[key] = stringifyValue(record["value"])
				}
			}
		}
	}
}

func mergeSecretMap(record map[string]any, out map[string]string) {
	merge := func(newVars map[string]string) {
		for key, value := range newVars {
			if key != "" && key != "SECRETS_ID" {
				out[key] = value
			}
		}
	}

	if content, ok := record["content"].([]any); ok {
		for _, block := range content {
			blockMap, ok := block.(map[string]any)
			if !ok {
				continue
			}
			if text, _ := blockMap["text"].(string); strings.TrimSpace(text) != "" {
				if nested, err := ParseSecretPayload(text); err == nil {
					merge(nested)
				}
			}
		}
	}

	for _, key := range []string{"data", "result"} {
		if nested, ok := record[key]; ok {
			mergeSecretValue(nested, out)
		}
	}

	for _, field := range []string{"envText", "env_text"} {
		if text, _ := record[field].(string); strings.TrimSpace(text) != "" {
			merge(ParseEnvContent(text))
		}
	}

	for _, field := range []string{"customFields", "custom_fields"} {
		if value, ok := record[field]; ok {
			merge(ParseCustomFields(value))
		}
	}

	if notes, _ := record["notes"].(string); strings.TrimSpace(notes) != "" {
		if strings.Contains(notes, "=") {
			merge(ParseEnvContent(notes))
		}
	}

	secretValue := firstNonEmptyString(record, "secret", "password", "value")
	itemName := firstNonEmptyString(record, "name", "title", "username", "url")
	if secretValue != "" {
		if strings.Contains(secretValue, "\n") && strings.Contains(secretValue, "=") {
			merge(ParseEnvContent(secretValue))
		} else if strings.HasPrefix(secretValue, "sk-or-") || strings.Contains(strings.ToLower(itemName), "openrouter") || strings.Contains(strings.ToLower(stringifyValue(record["notes"])), "openrouter") {
			out["OPENROUTER_API_KEY"] = secretValue
		}
	}

	for key, value := range record {
		if _, alreadyHandled := out[key]; alreadyHandled {
			continue
		}
		if strings.Contains(strings.ToLower(key), "openrouter") {
			if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
				out[key] = strings.TrimSpace(s)
			}
		}
	}
}

func ParseCustomFields(value any) map[string]string {
	out := map[string]string{}
	switch v := value.(type) {
	case string:
		if nested := ParseEnvContent(v); len(nested) > 0 {
			for k, val := range nested {
				out[k] = val
			}
		}
	case map[string]any:
		for key, val := range v {
			if key != "" && key != "SECRETS_ID" {
				out[key] = stringifyValue(val)
			}
		}
	case []any:
		for _, entry := range v {
			record, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			key := firstString(record, "label", "key", "name")
			if key == "" || key == "SECRETS_ID" || strings.HasPrefix(key, "#") {
				continue
			}
			out[key] = stringifyValue(record["value"])
		}
	}
	return out
}

// ExtractOpenRouterCandidates returns env vars whose name mentions openrouter,
// ordered with the canonical OPENROUTER_API_KEY first.
func ExtractOpenRouterCandidates(env map[string]string, source string) []Candidate {
	var candidates []Candidate
	for name, value := range env {
		lower := strings.ToLower(name)
		if !strings.Contains(lower, "openrouter") {
			continue
		}
		v := strings.TrimSpace(value)
		if v == "" {
			continue
		}
		candidates = append(candidates, Candidate{Name: name, Value: v, Source: source})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		pi, pj := candidatePriority(candidates[i].Name), candidatePriority(candidates[j].Name)
		if pi != pj {
			return pi < pj
		}
		return candidates[i].Name < candidates[j].Name
	})
	return candidates
}

func candidatePriority(name string) int {
	lower := strings.ToLower(name)
	switch {
	case lower == "openrouter_api_key":
		return 0
	case strings.Contains(lower, "api_key"):
		return 1
	case strings.Contains(lower, "key"):
		return 2
	case strings.Contains(lower, "token"):
		return 3
	default:
		return 4
	}
}

// DiscoverSecretIDs resolves secret IDs from config, environment, dotenv files,
// or a kylrix.json manifest. Config and explicit CLI flags win.
func DiscoverSecretIDs(repoRoot string, cfg config.Config) []string {
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		for _, existing := range ids {
			if existing == id {
				return
			}
		}
		ids = append(ids, id)
	}

	if cfg.SecretID != nil {
		add(*cfg.SecretID)
	}
	add(os.Getenv("SECRETS_ID"))

	if repoRoot == "" {
		repoRoot = "."
	}
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		absRoot = repoRoot
	}
	for _, file := range []string{".env.local", ".env"} {
		if id := readSecretsIDFromFile(filepath.Join(absRoot, file)); id != "" {
			add(id)
		}
	}

	for _, id := range manifestSecretIDs(absRoot) {
		add(id)
	}
	return ids
}

func readSecretsIDFromFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "export ")
		if !strings.HasPrefix(line, "SECRETS_ID") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		if key != "SECRETS_ID" {
			continue
		}
		value := strings.TrimSpace(line[eq+1:])
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func manifestSecretIDs(dir string) []string {
	manifestPath := ""
	for current := dir; ; current = filepath.Dir(current) {
		candidate := filepath.Join(current, "kylrix.json")
		if _, err := os.Stat(candidate); err == nil {
			manifestPath = candidate
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
	}
	if manifestPath == "" {
		return nil
	}
	b, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil
	}
	var manifest struct {
		SecretID  string   `json:"secretId"`
		SecretIDs []string `json:"secretIds"`
		Env       map[string]struct {
			SecretID  string   `json:"secretId"`
			SecretIDs []string `json:"secretIds"`
		} `json:"env"`
	}
	if err := json.Unmarshal(b, &manifest); err != nil {
		return nil
	}
	var ids []string
	if manifest.SecretID != "" {
		ids = append(ids, manifest.SecretID)
	}
	ids = append(ids, manifest.SecretIDs...)

	envName := strings.TrimSpace(os.Getenv("KYLRIX_ENV"))
	if envName == "" {
		envName = "development"
	}
	entry, ok := manifest.Env[envName]
	if !ok && len(manifest.Env) > 0 {
		keys := make([]string, 0, len(manifest.Env))
		for key := range manifest.Env {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		entry = manifest.Env[keys[0]]
	}
	if ok || len(manifest.Env) > 0 {
		if entry.SecretID != "" {
			ids = append(ids, entry.SecretID)
		}
		ids = append(ids, entry.SecretIDs...)
	}
	return ids
}

func stringifyValue(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64, bool:
		b, _ := json.Marshal(x)
		return string(b)
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprintf("%v", x)
		}
		return string(b)
	}
}

func firstString(record map[string]any, keys ...string) string {
	for _, key := range keys {
		if s, ok := record[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func firstNonEmptyString(record map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := record[key]; ok {
			if s := strings.TrimSpace(stringifyValue(value)); s != "" {
				return s
			}
		}
	}
	return ""
}
