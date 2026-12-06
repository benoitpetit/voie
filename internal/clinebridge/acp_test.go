package clinebridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeAgent struct {
	mu        sync.Mutex
	written   bytes.Buffer
	responses chan string
	script    []string
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{responses: make(chan string, 32)}
}

func (a *fakeAgent) Write(p []byte) (int, error) {
	a.mu.Lock()
	n, err := a.written.Write(p)
	if err == nil && strings.Contains(string(p), `"method"`) && len(a.script) > 0 {
		a.responses <- a.script[0] + "\n"
		a.script = a.script[1:]
	}
	a.mu.Unlock()
	return n, err
}

func (a *fakeAgent) Read(p []byte) (int, error) {
	line, ok := <-a.responses
	if !ok {
		return 0, context.Canceled
	}
	return copy(p, line), nil
}

// push queues one or more responses, delivered in order of incoming requests.
func (a *fakeAgent) push(lines ...string) {
	a.mu.Lock()
	a.script = append(a.script, lines...)
	a.mu.Unlock()
}

func (a *fakeAgent) pushNow(line string) { a.responses <- line + "\n" }

func (a *fakeAgent) sent() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.written.String()
}

// slowFallbackAgent rejects the camelCase method and answers the snake_case
// fallback slower than the old 500 ms deadline, the way Hermes ACP does when
// it resolves a model through its gateway.
type slowFallbackAgent struct {
	mu        sync.Mutex
	written   bytes.Buffer
	responses chan string
}

func newSlowFallbackAgent() *slowFallbackAgent {
	return &slowFallbackAgent{responses: make(chan string, 8)}
}

func (a *slowFallbackAgent) Write(p []byte) (int, error) {
	var message struct {
		ID     int    `json:"id"`
		Method string `json:"method"`
	}
	_ = json.Unmarshal(p, &message)
	a.mu.Lock()
	a.written.Write(p)
	a.mu.Unlock()
	if message.Method == "session/setConfigOption" {
		a.responses <- fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"error":{"code":-32601,"message":"Method not found"}}`+"\n", message.ID)
		return len(p), nil
	}
	go func() {
		time.Sleep(700 * time.Millisecond)
		a.responses <- fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{}}`+"\n", message.ID)
	}()
	return len(p), nil
}

func (a *slowFallbackAgent) Read(p []byte) (int, error) {
	line, ok := <-a.responses
	if !ok {
		return 0, context.Canceled
	}
	return copy(p, line), nil
}

func (a *slowFallbackAgent) sent() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.written.String()
}

func TestSetModelWaitsForSlowSnakeCaseFallback(t *testing.T) {
	agent := newSlowFallbackAgent()
	client := NewClient(agent, agent)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := client.SetModel(ctx, "s1", "nous:openai/gpt-6-luna"); err != nil {
		t.Fatalf("SetModel failed on a slow ACP fallback: %v", err)
	}
	if !strings.Contains(agent.sent(), "session/set_config_option") {
		t.Fatalf("snake_case fallback was not attempted:\n%s", agent.sent())
	}
}

func TestHandshakeSequence(t *testing.T) {
	agent := newFakeAgent()
	client := NewClient(agent, agent)
	agent.push(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	agent.push(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s1"}}`)
	agent.push(`{"jsonrpc":"2.0","id":3,"result":{}}`)

	sessionID, err := client.Handshake(context.Background(), "/tmp/scratch", "cline-free/test-model")
	if err != nil {
		t.Fatal(err)
	}
	if sessionID != "s1" {
		t.Errorf("sessionID = %q", sessionID)
	}
	sent := agent.sent()
	for _, method := range []string{"initialize", "session/new", "session/setConfigOption"} {
		if !strings.Contains(sent, method) {
			t.Errorf("request sequence missing %q:\n%s", method, sent)
		}
	}
	if strings.Contains(sent, `"authenticate"`) {
		t.Errorf("authenticate must be skipped when credentials already exist:\n%s", sent)
	}
}

func TestHandshakeToleratesMissingSetConfigOption(t *testing.T) {
	agent := newFakeAgent()
	client := NewClient(agent, agent)
	agent.push(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	agent.push(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s1"}}`)
	agent.push(`{"jsonrpc":"2.0","id":3,"error":{"code":-32601,"message":"Method not found"}}`)
	sessionID, err := client.Handshake(context.Background(), "/tmp/scratch", "cline-free/model-a")
	if err != nil {
		t.Fatalf("handshake failed on an unsupported optional method: %v", err)
	}
	if sessionID != "s1" {
		t.Errorf("sessionID = %q", sessionID)
	}
}

func TestCollectsAgentMessageChunks(t *testing.T) {
	agent := newFakeAgent()
	client := NewClient(agent, agent)
	agent.push(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	agent.push(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s1"}}`)
	agent.push(`{"jsonrpc":"2.0","id":3,"result":{}}`)
	if _, err := client.Handshake(context.Background(), "/tmp/scratch", "m"); err != nil {
		t.Fatal(err)
	}

	agent.pushNow(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"Hel"}}}}`)
	agent.pushNow(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"lo"}}}}`)
	agent.push(`{"jsonrpc":"2.0","id":4,"result":{"stopReason":"end_turn"}}`)

	var answer strings.Builder
	reason, err := client.Prompt(context.Background(), "s1", "hi", func(token string) { answer.WriteString(token) })
	if err != nil {
		t.Fatal(err)
	}
	if reason != "end_turn" {
		t.Errorf("stopReason = %q, want end_turn", reason)
	}
	if got, want := answer.String(), "Hello"; got != want {
		t.Errorf("answer = %q, want %q", got, want)
	}
}

func TestPermissionRequestsAreDenied(t *testing.T) {
	agent := newFakeAgent()
	client := NewClient(agent, agent)
	agent.pushNow(`{"jsonrpc":"2.0","id":9,"method":"session/request_permission","params":{"sessionId":"s1","options":[{"optionId":"opt-allow","kind":"allow_once"},{"optionId":"opt-reject","kind":"reject_once"}]}}`)
	agent.push(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	agent.push(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s1"}}`)
	agent.push(`{"jsonrpc":"2.0","id":3,"result":{}}`)
	if _, err := client.Handshake(context.Background(), "/tmp/scratch", "m"); err != nil {
		t.Fatal(err)
	}
	sent := agent.sent()
	if !strings.Contains(sent, `"optionId":"opt-reject"`) {
		t.Errorf("permission denial did not use the offered reject option:\n%s", sent)
	}
	if strings.Contains(sent, `"optionId":"reject_once"`) {
		t.Errorf("hardcoded optionId leaked:\n%s", sent)
	}
}

func TestSetModelSendsConfigOption(t *testing.T) {
	agent := newFakeAgent()
	client := NewClient(agent, agent)
	agent.push(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	if err := client.SetModel(context.Background(), "s1", "other"); err != nil {
		t.Fatal(err)
	}
	sent := agent.sent()
	for _, want := range []string{"session/setConfigOption", `"configId":"model"`, `"value":"other"`} {
		if !strings.Contains(sent, want) {
			t.Errorf("SetModel request missing %q:\n%s", want, sent)
		}
	}
}

func TestResolveBridgeModel(t *testing.T) {
	for _, tc := range []struct{ requested, configured, want string }{
		{"", "cb-auto", "cb-auto"},
		{"auto", "cb-auto", "cb-auto"},
		{"other", "cb-auto", "other"},
	} {
		if got := resolveBridgeModel(tc.requested, tc.configured); got != tc.want {
			t.Errorf("resolveBridgeModel(%q,%q) = %q, want %q", tc.requested, tc.configured, got, tc.want)
		}
	}
}

func TestBridgeUsesRequestedModel(t *testing.T) {
	agent := newFakeAgent()
	client := NewClient(agent, agent)
	agent.push(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	if err := resolveAndSetModel(context.Background(), client, "s1", "other", "cb-auto"); err != nil {
		t.Fatal(err)
	}
	sent := agent.sent()
	if !strings.Contains(sent, `"value":"other"`) || strings.Contains(sent, `"value":"cb-auto"`) {
		t.Fatalf("requested model was not applied:\n%s", sent)
	}
}

func TestPromptCollectsChunksAfterResponse(t *testing.T) {
	agent := newFakeAgent()
	client := NewClient(agent, agent)
	agent.push(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)
	go func() {
		time.Sleep(30 * time.Millisecond)
		agent.pushNow(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"TAIL"}}}}`)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var text string
	if _, err := client.Prompt(ctx, "s1", "hi", func(token string) { text += token }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "TAIL") {
		t.Fatalf("Prompt text = %q, want the trailing agent chunk", text)
	}
}

func TestPromptReturnsWhenAgentExitsDuringGrace(t *testing.T) {
	agent := newFakeAgent()
	client := NewClient(agent, agent)
	agent.push(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)
	go func() {
		time.Sleep(30 * time.Millisecond)
		agent.mu.Lock()
		close(agent.responses)
		agent.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		_, _ = client.Prompt(ctx, "s1", "hi", nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt hung after the agent closed stdout during the grace window")
	}
}

func TestSetModelFallsBackToSnakeCaseMethod(t *testing.T) {
	agent := newFakeAgent()
	client := NewClient(agent, agent)
	agent.push(`{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"not found"}}`)
	agent.push(`{"jsonrpc":"2.0","id":2,"result":{}}`)
	if err := client.SetModel(context.Background(), "s1", "gpt-6-luna"); err != nil {
		t.Fatalf("SetModel with snake_case fallback: %v", err)
	}
	sent := agent.sent()
	if !strings.Contains(sent, "session/setConfigOption") || !strings.Contains(sent, "session/set_config_option") {
		t.Fatalf("both method names must be tried: %s", sent)
	}
}
