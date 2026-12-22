package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nathfavour/autocommiter.go/internal/netutil"
)

const ProtocolVersion = "2025-06-18"

type Config struct {
	URL       string
	Token     string
	Command   string
	Args      []string
	Env       []string
	Workspace string
	Headers   map[string]string
	Timeout   time.Duration
}

type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type ToolResult struct {
	Content []ContentBlock  `json:"content"`
	IsError bool            `json:"isError"`
	Raw     json.RawMessage `json:"-"`
}

func (r *ToolResult) Text() string {
	if r == nil {
		return ""
	}
	if len(r.Content) > 0 {
		var parts []string
		for _, block := range r.Content {
			if block.Text != "" {
				parts = append(parts, block.Text)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	if len(r.Raw) > 0 {
		var s string
		if err := json.Unmarshal(r.Raw, &s); err == nil {
			return s
		}
		return string(r.Raw)
	}
	return ""
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.max <= 0 {
		b.max = 8192
	}
	remaining := b.max - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

type Client struct {
	cfg        Config
	timeout    time.Duration
	httpClient *http.Client

	mu          sync.Mutex
	nextID      int64
	initialized bool
	sessionID   string

	// stdio transport
	isStdio bool
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  *bufio.Scanner
	stderr  *limitedBuffer

	closed bool
}

func NewClient(cfg Config) *Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	return &Client{
		cfg:        cfg,
		timeout:    timeout,
		httpClient: netutil.GetHttpClient(),
		isStdio:    strings.TrimSpace(cfg.URL) == "",
		nextID:     1,
	}
}

func (c *Client) Initialize() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ensureInitializedLocked()
}

func (c *Client) ensureInitializedLocked() error {
	if c.initialized {
		return nil
	}
	_, err := c.requestLocked("initialize", map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "autocommiter",
			"version": "1.0.0",
		},
	})
	if err != nil {
		return err
	}
	c.initialized = true
	if err := c.notifyLocked("notifications/initialized", map[string]any{}); err != nil {
		return err
	}
	return nil
}

func (c *Client) CallTool(name string, args map[string]any) (*ToolResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, fmt.Errorf("MCP client is closed")
	}
	if err := c.ensureInitializedLocked(); err != nil {
		return nil, err
	}
	result, err := c.requestLocked("tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		return nil, err
	}
	toolResult := &ToolResult{}
	if err := json.Unmarshal(result, toolResult); err != nil {
		toolResult.Raw = result
	}
	if len(toolResult.Content) == 0 && len(toolResult.Raw) == 0 {
		toolResult.Raw = result
	}
	if toolResult.IsError {
		msg := toolResult.Text()
		if msg == "" {
			msg = "tool returned an error"
		}
		return toolResult, fmt.Errorf("%s failed: %s", name, msg)
	}
	return toolResult, nil
}

func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeLocked()
}

func (c *Client) closeLocked() error {
	if c.closed {
		return nil
	}
	c.closed = true
	var firstErr error
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		if err := c.cmd.Wait(); err != nil && firstErr == nil {
			// Process was killed intentionally; ignore typical exit errors.
		}
	}
	return firstErr
}

func (c *Client) requestLocked(method string, params any) (json.RawMessage, error) {
	if c.closed {
		return nil, fmt.Errorf("MCP client is closed")
	}
	id := c.nextID
	c.nextID++
	payload := rpcMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(fmt.Sprintf("%d", id)),
		Method:  method,
		Params:  params,
	}
	if c.isStdio {
		return c.stdioRequestLocked(payload, id)
	}
	return c.httpRequestLocked(payload, &id)
}

func (c *Client) notifyLocked(method string, params any) error {
	payload := rpcMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	if c.isStdio {
		return c.stdioWriteLocked(payload)
	}
	_, err := c.httpRequestLocked(payload, nil)
	return err
}

func (c *Client) httpRequestLocked(payload rpcMessage, expectID *int64) (json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", ProtocolVersion)
	if c.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	}
	if c.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", c.sessionID)
	}
	if c.cfg.Workspace != "" {
		req.Header.Set("X-Kylrix-Workspace-Id", c.cfg.Workspace)
	}
	for k, v := range c.cfg.Headers {
		if k != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("MCP request to %s failed: %w", c.cfg.URL, err)
	}
	defer resp.Body.Close()

	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		c.sessionID = sid
	}

	if expectID == nil {
		if resp.StatusCode >= 400 {
			errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return nil, fmt.Errorf("MCP notification failed with status %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		detail := strings.TrimSpace(string(errBody))
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			if c.cfg.Token == "" {
				return nil, fmt.Errorf("MCP authentication failed (status %d): missing Kylrix token. Run 'kylrix login' or set KYLRIX_API_KEY / mcp.token. %s", resp.StatusCode, detail)
			}
			return nil, fmt.Errorf("MCP authentication failed (status %d): %s", resp.StatusCode, detail)
		}
		return nil, fmt.Errorf("MCP request failed with status %d: %s", resp.StatusCode, detail)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(contentType, "text/event-stream") {
		return readSSEResponse(resp.Body, *expectID)
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(respBody)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("MCP server returned an empty response")
	}
	var msg rpcMessage
	if err := json.Unmarshal(trimmed, &msg); err != nil {
		return nil, fmt.Errorf("failed to decode MCP response: %w", err)
	}
	if msg.Error != nil {
		return nil, fmt.Errorf("MCP error %d: %s", msg.Error.Code, msg.Error.Message)
	}
	return msg.Result, nil
}

func readSSEResponse(body io.Reader, expectID int64) (json.RawMessage, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)
	var lastErr error
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal([]byte(data), &msg); err != nil {
			lastErr = err
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("MCP error %d: %s", msg.Error.Code, msg.Error.Message)
		}
		if idMatches(msg.ID, expectID) {
			return msg.Result, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("MCP SSE response did not include a response for request %d", expectID)
}

func (c *Client) ensureStdioStartedLocked() error {
	if c.cmd != nil {
		return nil
	}
	command := strings.TrimSpace(c.cfg.Command)
	args := append([]string(nil), c.cfg.Args...)
	if command == "" {
		command = "kylrix"
	}
	if filepath.Base(command) == "kylrix" && len(args) == 0 {
		args = []string{"mcp"}
	}

	cmd := exec.Command(command, args...)
	env := append([]string(nil), os.Environ()...)
	env = append(env, c.cfg.Env...)
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	stderr := &limitedBuffer{max: 8192}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("failed to start local MCP command %q: %w", command, err)
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)

	c.cmd = cmd
	c.stdin = stdin
	c.stdout = scanner
	c.stderr = stderr
	return nil
}

func (c *Client) stdioWriteLocked(payload rpcMessage) error {
	if err := c.ensureStdioStartedLocked(); err != nil {
		return err
	}
	line, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if _, err := c.stdin.Write(line); err != nil {
		return fmt.Errorf("failed to write to local MCP server: %w", err)
	}
	return nil
}

func (c *Client) stdioRequestLocked(payload rpcMessage, expectID int64) (json.RawMessage, error) {
	if err := c.stdioWriteLocked(payload); err != nil {
		return nil, err
	}

	type readResult struct {
		msg *rpcMessage
		err error
	}
	ch := make(chan readResult, 1)
	go func() {
		for c.stdout.Scan() {
			line := strings.TrimSpace(c.stdout.Text())
			if line == "" {
				continue
			}
			var msg rpcMessage
			if err := json.Unmarshal([]byte(line), &msg); err != nil {
				continue
			}
			if idMatches(msg.ID, expectID) {
				ch <- readResult{msg: &msg}
				return
			}
		}
		if err := c.stdout.Err(); err != nil {
			ch <- readResult{err: err}
			return
		}
		ch <- readResult{err: fmt.Errorf("local MCP server closed stdout")}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			errMsg := res.err.Error()
			if c.stderr != nil && strings.TrimSpace(c.stderr.String()) != "" {
				errMsg += ": " + strings.TrimSpace(c.stderr.String())
			}
			return nil, fmt.Errorf("%s", errMsg)
		}
		if res.msg.Error != nil {
			return nil, fmt.Errorf("MCP error %d: %s", res.msg.Error.Code, res.msg.Error.Message)
		}
		return res.msg.Result, nil
	case <-time.After(c.timeout):
		_ = c.closeLocked()
		return nil, fmt.Errorf("timed out waiting for local MCP server response after %s", c.timeout)
	}
}

func idMatches(raw json.RawMessage, want int64) bool {
	if len(raw) == 0 {
		return false
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return false
	}
	switch n := v.(type) {
	case float64:
		return int64(n) == want
	case string:
		return n == fmt.Sprintf("%d", want)
	default:
		return false
	}
}
