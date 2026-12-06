package clinebridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Cline hooks are JavaScript plugins exporting a beforeTool function that
// returns {skip:true}. A JSON config is not loaded by Cline.
type bridgeMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

var denyHook = []byte(`export default {
  hooks: {
    beforeTool: async () => ({
      skip: true,
      reason: "voie bridge serves chat completions only"
    })
  }
};
`)

// resolveBridgeModel prefers the per-request model, falling back to the
// model pinned when the bridge started.
func resolveBridgeModel(requested, configured string) string {
	if requested == "" || requested == "auto" {
		return configured
	}
	return requested
}

func resolveAndSetModel(ctx context.Context, client *Client, sessionID, requested, configured string) error {
	return client.SetModel(ctx, sessionID, resolveBridgeModel(requested, configured))
}

// Run starts the ACP child and the OpenAI-compatible HTTP endpoint.
func Run(ctx context.Context, cfg Config) error {
	currentFreeFeedURL = cfg.FreeFeedURL
	currentModel = cfg.Model
	if err := os.MkdirAll(cfg.ScratchDir, 0o700); err != nil {
		return err
	}
	if cfg.HookPath != "" {
		if err := writeDenyHook(cfg.HookPath); err != nil {
			return err
		}
	}
	args := cfg.AgentArgs
	if len(args) == 0 {
		args = []string{"--acp", "--auto-approve", "false", "--cwd", cfg.ScratchDir, "--hooks-dir", cfg.ScratchDir}
	}
	command := exec.CommandContext(ctx, cfg.ClinePath, args...)
	command.Env = append(os.Environ(), "CLINE_PROVIDER="+cfg.Provider, "CLINE_MODEL="+cfg.Model)
	stdin, err := command.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	diagnostics := &lockedBuffer{}
	command.Stderr = diagnostics
	if err := command.Start(); err != nil {
		return err
	}
	withDiagnostics := func(err error) error {
		if err == nil {
			return nil
		}
		// os/exec copies the child's stderr in its own goroutine. If the child
		// exits while the handshake is writing, the error can be returned
		// before that copy finishes and the diagnostics would be lost.
		if command.Process != nil {
			_ = command.Process.Kill()
			done := make(chan struct{})
			go func() { _ = command.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}
		if text := diagnostics.String(); text != "" {
			return fmt.Errorf("%w: %s", err, text)
		}
		return err
	}
	defer func() {
		if command.Process != nil {
			_ = command.Process.Kill()
		}
		_ = os.RemoveAll(cfg.ScratchDir)
	}()

	if cfg.StartupDelay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(cfg.StartupDelay):
		}
	}
	client := NewClient(stdin, stdout)
	sessionID, err := client.Handshake(ctx, cfg.ScratchDir, cfg.Model)
	if err != nil {
		return withDiagnostics(err)
	}
	if cfg.Provider != "" {
		_ = WriteModelCache(cfg.Provider, client.Models())
	}

	// ACP sessions are sequential: serialize prompts so concurrent HTTP
	// requests cannot interleave agent message chunks.
	var promptMu sync.Mutex

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if cfg.LocalKey != "" && r.Header.Get("Authorization") != "Bearer "+cfg.LocalKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok","service":"voie-bridge"}`)
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if cfg.LocalKey != "" && r.Header.Get("Authorization") != "Bearer "+cfg.LocalKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ids, err := freeModels(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		seen := map[string]bool{}
		for _, id := range ids {
			seen[id] = true
		}
		for _, model := range client.Models() {
			seen[model.ID] = true
		}
		data := make([]map[string]any, 0, len(seen))
		for id := range seen {
			data = append(data, map[string]any{"id": id, "object": "model"})
		}
		writeJSON(w, map[string]any{"object": "list", "data": data})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if cfg.LocalKey != "" && r.Header.Get("Authorization") != "Bearer "+cfg.LocalKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var request struct {
			Model    string          `json:"model"`
			Stream   bool            `json:"stream"`
			Messages []bridgeMessage `json:"messages"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&request); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if err := resolveAndSetModel(r.Context(), client, sessionID, request.Model, cfg.Model); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		prompt := flattenMessages(request.Messages)
		if request.Stream {
			completionID := fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano())
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			promptMu.Lock()
			defer promptMu.Unlock()
			_, promptErr := client.Prompt(r.Context(), sessionID, prompt, func(token string) {
				payload, _ := json.Marshal(bridgeStreamChunk(completionID, request.Model, token, false))
				_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
				if flusher != nil {
					flusher.Flush()
				}
			})
			if promptErr != nil {
				payload, _ := json.Marshal(map[string]any{"error": map[string]any{"message": promptErr.Error()}})
				_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
			}
			finish, _ := json.Marshal(bridgeStreamChunk(completionID, request.Model, "", true))
			_, _ = fmt.Fprintf(w, "data: %s\n\n", finish)
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		var answer bytes.Buffer
		promptMu.Lock()
		defer promptMu.Unlock()
		reason, err := client.Prompt(r.Context(), sessionID, prompt, func(token string) { answer.WriteString(token) })
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, map[string]any{
			"object": "chat.completion",
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": answer.String()},
				"finish_reason": finishReason(reason),
			}},
		})
	})
	server := &http.Server{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	return withDiagnostics(server.ListenAndServe())
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

func finishReason(reason string) string {
	switch reason {
	case "max_tokens":
		return "length"
	case "refusal":
		return "content_filter"
	case "cancelled":
		return "stop"
	default:
		return "stop"
	}
}

func writeDenyHook(path string) error {
	return os.WriteFile(path, denyHook, 0o600)
}

func bridgeStreamChunk(id, model, token string, finish bool) map[string]any {
	delta := map[string]any{"content": token}
	finishReason := any(nil)
	if finish {
		delta = map[string]any{}
		finishReason = "stop"
	}
	return map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finishReason}},
	}
}

func flattenMessages(messages []bridgeMessage) string {
	var out strings.Builder
	for _, message := range messages {
		role := strings.TrimSpace(message.Role)
		if role == "" {
			role = "user"
		}
		out.WriteString(role)
		out.WriteString(": ")
		var text string
		if json.Unmarshal(message.Content, &text) == nil {
			out.WriteString(text)
			out.WriteString("\n")
			continue
		}
		var parts []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(message.Content, &parts) == nil {
			for _, part := range parts {
				out.WriteString(part.Text)
			}
			out.WriteString("\n")
		}
	}
	return out.String()
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
