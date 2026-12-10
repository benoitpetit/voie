package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/voie/internal/app"
	sqlitestore "github.com/benoitpetit/voie/internal/storage/sqlite"
)

const regressionOwner = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type regressionBlockingProvider struct {
	started chan struct{}
	release chan struct{}
}

func (p *regressionBlockingProvider) GetInfo() app.ProviderInfo {
	return app.ProviderInfo{Name: "test", Working: true, DefaultModel: "m", SupportedModels: []string{"m"}, SupportsStream: true}
}

func (p *regressionBlockingProvider) SupportsModel(model string) bool { return model == "m" }

func (p *regressionBlockingProvider) ChatCompletion(ctx context.Context, _ []app.Message, _ string) (*app.ChatCompletionResponse, error) {
	close(p.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (p *regressionBlockingProvider) ChatCompletionStream(ctx context.Context, _ []app.Message, _ string, _ func(string)) error {
	<-ctx.Done()
	return ctx.Err()
}

func newRegressionFixture(t *testing.T) (*Handler, *sqlitestore.Store, *regressionBlockingProvider) {
	t.Helper()
	store, err := sqlitestore.NewSQLiteStore(t.TempDir()+"/conv.db", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	provider := &regressionBlockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	registry := app.NewRegistry()
	registry.Register("test", provider)
	service, err := app.NewService(registry, app.ServiceOptions{Conversations: store})
	if err != nil {
		t.Fatal(err)
	}
	return NewHandler(service), store, provider
}

func regressionDo(t *testing.T, handler *Handler, method, id, body, authorization, scope string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/a2a", strings.NewReader(body))
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	if scope != "" {
		req.Header.Set("X-Voie-Conversation-Scope", scope)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	var out map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", recorder.Body.String(), err)
	}
	return out
}

func regressionSend(t *testing.T, handler *Handler, messageID, contextID string) map[string]any {
	t.Helper()
	contextField := ""
	if contextID != "" {
		contextField = fmt.Sprintf(`"contextId":%q,`, contextID)
	}
	body := fmt.Sprintf(
		`{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":%q,%s"role":"ROLE_USER","parts":[{"text":"hi"}],"metadata":{"model":"m"}}}}`,
		messageID, contextField,
	)
	return regressionDo(t, handler, "SendMessage", "1", body, "Bearer regression-token", regressionOwner)
}

func regressionTask(t *testing.T, handler *Handler, messageID string) map[string]any {
	t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"GetTask","params":{"id":%q}}`, messageID)
	result := regressionDo(t, handler, "GetTask", "2", body, "Bearer regression-token", regressionOwner)
	if result["error"] != nil {
		t.Fatalf("GetTask(%q) error = %v", messageID, result["error"])
	}
	task, ok := result["result"].(map[string]any)
	if !ok {
		t.Fatalf("GetTask(%q) result = %v", messageID, result["result"])
	}
	return task
}

func regressionWaitWorking(t *testing.T, handler *Handler, messageID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		task := regressionTask(t, handler, messageID)
		if status, _ := task["status"].(map[string]any); status["state"] == "TASK_STATE_WORKING" {
			return task
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %q never reached WORKING: %v", messageID, task)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSendMessageExposesRealContextWhileWorking(t *testing.T) {
	handler, _, provider := newRegressionFixture(t)
	conversation, err := handler.service.CreateConversation(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan map[string]any, 1)
	go func() { done <- regressionSend(t, handler, "task-context", conversation.ID) }()
	select {
	case <-provider.started:
	case <-time.After(3 * time.Second):
		t.Fatal("provider was not reached")
	}

	task := regressionWaitWorking(t, handler, "task-context")
	if got := task["contextId"]; got != conversation.ID {
		t.Errorf("in-flight task contextId = %v, want %q", got, conversation.ID)
	}

	// Clean up the in-flight request without asserting the final state here.
	regressionDo(t, handler, "CancelTask", "3", `{"jsonrpc":"2.0","id":3,"method":"CancelTask","params":{"id":"task-context"}}`, "Bearer regression-token", regressionOwner)
	close(provider.release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("SendMessage did not finish after cancellation")
	}
}

func TestCancelTaskWinsOverCompletionError(t *testing.T) {
	handler, _, provider := newRegressionFixture(t)

	done := make(chan map[string]any, 1)
	go func() { done <- regressionSend(t, handler, "task-cancel", "") }()
	select {
	case <-provider.started:
	case <-time.After(3 * time.Second):
		t.Fatal("provider was not reached")
	}

	cancel := regressionDo(t, handler, "CancelTask", "2", `{"jsonrpc":"2.0","id":2,"method":"CancelTask","params":{"id":"task-cancel"}}`, "Bearer regression-token", regressionOwner)
	if cancel["error"] != nil {
		t.Fatalf("CancelTask error = %v", cancel["error"])
	}
	close(provider.release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("SendMessage did not finish after cancellation")
	}

	task := regressionTask(t, handler, "task-cancel")
	if status, _ := task["status"].(map[string]any); status["state"] != "TASK_STATE_CANCELED" {
		t.Errorf("final status = %v, want TASK_STATE_CANCELED", status["state"])
	}
}

func TestTaskStoreRejectsMoreThanPerOwnerLimit(t *testing.T) {
	store := newTaskStore()
	const owner = "owner-a"
	for i := 0; i < 32; i++ {
		id := fmt.Sprintf("owned-%02d", i)
		store.create(id, owner, context.Background(), nil)
		store.setStatus(id, owner, "TASK_STATE_WORKING")
	}
	if _, ok := store.create("overflow", owner, context.Background(), nil); ok {
		t.Fatalf("owner %q exceeded the per-owner task limit", owner)
	}
	if _, ok := store.create("other", "owner-b", context.Background(), nil); !ok {
		t.Fatal("a different owner was rejected while the global cap had room")
	}
}

func TestSendMessageDoesNotCreateConversationAtCapacity(t *testing.T) {
	handler, store, _ := newRegressionFixture(t)
	for i := 0; i < maxStoredTasks; i++ {
		owner := fmt.Sprintf("filler-%03d", i)
		handler.store.create(fmt.Sprintf("filler-%03d", i), owner, context.Background(), nil)
		handler.store.setStatus(fmt.Sprintf("filler-%03d", i), owner, "TASK_STATE_WORKING")
	}

	before := len(conversationsForTest(t, store))
	result := regressionSend(t, handler, "overflow-task", "")
	if result["error"] == nil {
		t.Fatalf("expected SendMessage to fail at global capacity, got %v", result["result"])
	}
	after := len(conversationsForTest(t, store))
	if after != before {
		t.Fatalf("failed SendMessage created %d conversation(s) before failing capacity check", after-before)
	}
}

func conversationsForTest(t *testing.T, store *sqlitestore.Store) []app.ConversationSummary {
	t.Helper()
	summaries, err := store.List(context.Background(), 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	return summaries
}

func TestOwnerHashIgnoresBearerWhitespaceAndSchemeCase(t *testing.T) {
	handler := NewHandler(a2aTestService(t))
	spaced := httptest.NewRequest(http.MethodPost, "/a2a", nil)
	spaced.Header.Set("Authorization", "Bearer  regression-token")
	spaced.Header.Set("X-Voie-Conversation-Scope", regressionOwner)
	owner := ownerFor(spaced)
	handler.store.create("same", owner, context.Background(), nil)

	result := regressionDo(t, handler, "GetTask", "2", `{"jsonrpc":"2.0","id":2,"method":"GetTask","params":{"id":"same"}}`, "Bearer regression-token", regressionOwner)
	if result["error"] != nil {
		t.Fatalf("task not found with normalized bearer token: %v", result["error"])
	}
}

func TestTaskStoreCompleteDoesNotOverwriteCanceled(t *testing.T) {
	store := newTaskStore()
	store.create("task", "owner", context.Background(), nil)
	store.setStatus("task", "owner", "TASK_STATE_WORKING")
	if _, ok := store.cancel("task", "owner"); !ok {
		t.Fatal("cancel failed")
	}
	final := Task{ID: "task", ContextID: "context", Status: TaskStatus{State: "TASK_STATE_COMPLETED"}}
	if store.complete("task", "owner", final) {
		t.Fatal("complete overwrote a canceled task")
	}
	stored, ok := store.get("task", "owner")
	if !ok || stored.Status.State != "TASK_STATE_CANCELED" {
		t.Fatalf("stored task = %+v (found %v), want canceled", stored, ok)
	}
}

func TestCancelPendingTaskIsVisible(t *testing.T) {
	store := newTaskStore()
	if _, ok := store.reserve("pending-task", "owner", context.Background(), nil); !ok {
		t.Fatal("reserve failed")
	}
	if _, ok := store.get("pending-task", "owner"); ok {
		t.Fatal("pending task was visible before commit")
	}
	if _, ok := store.cancel("pending-task", "owner"); !ok {
		t.Fatal("cancel failed")
	}
	stored, ok := store.get("pending-task", "owner")
	if !ok || stored.Status.State != "TASK_STATE_CANCELED" {
		t.Fatalf("stored task = %+v (found %v), want canceled", stored, ok)
	}
}
