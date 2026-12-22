package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHTTPClientJSON(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	var sawAuth, sawProtocol bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") == "Bearer tok" {
			sawAuth = true
		}
		if r.Header.Get("MCP-Protocol-Version") == ProtocolVersion {
			sawProtocol = true
		}
		var msg rpcMessage
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		methods = append(methods, msg.Method)
		if msg.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch msg.Method {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`, string(msg.ID))
		case "tools/call":
			if msg.Params.(map[string]any)["name"] != "echo" {
				http.Error(w, "unexpected tool", http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"hello"}]}}`, string(msg.ID))
		default:
			http.Error(w, "unexpected method", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	client := NewClient(Config{URL: server.URL, Token: "tok", Timeout: 5 * time.Second})
	defer client.Close()
	result, err := client.CallTool("echo", map[string]any{"value": "x"})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if result.Text() != "hello" {
		t.Fatalf("result text = %q", result.Text())
	}
	if !sawAuth || !sawProtocol {
		t.Fatalf("headers missing: auth=%v protocol=%v", sawAuth, sawProtocol)
	}
	wantMethods := []string{"initialize", "notifications/initialized", "tools/call"}
	if strings.Join(methods, ",") != strings.Join(wantMethods, ",") {
		t.Fatalf("methods = %v", methods)
	}
}

func TestHTTPClientSSE(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg rpcMessage
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if msg.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch msg.Method {
		case "initialize":
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{}}}\n\n", string(msg.ID))
		case "tools/call":
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"from-sse\"}]}}\n\n", string(msg.ID))
		}
	}))
	defer server.Close()

	client := NewClient(Config{URL: server.URL, Timeout: 5 * time.Second})
	defer client.Close()
	result, err := client.CallTool("anything", nil)
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if result.Text() != "from-sse" {
		t.Fatalf("result text = %q", result.Text())
	}
}

func TestHTTPClientToolError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg rpcMessage
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if msg.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch msg.Method {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"capabilities":{}}}`, string(msg.ID))
		case "tools/call":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"isError":true,"content":[{"type":"text","text":"boom"}]}}`, string(msg.ID))
		}
	}))
	defer server.Close()

	client := NewClient(Config{URL: server.URL, Timeout: 5 * time.Second})
	defer client.Close()
	_, err := client.CallTool("fail", nil)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected tool error with boom, got %v", err)
	}
}

func TestHTTPClientAuthErrorWithoutToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer server.Close()

	client := NewClient(Config{URL: server.URL, Timeout: 5 * time.Second})
	defer client.Close()
	err := client.Initialize()
	if err == nil || !strings.Contains(err.Error(), "missing Kylrix token") {
		t.Fatalf("expected missing token hint, got %v", err)
	}
}
