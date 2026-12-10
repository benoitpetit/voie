package a2a

import (
	"context"
	"sort"
	"sync"
	"time"
)

const (
	taskTTL          = time.Hour
	maxStoredTasks   = 256
	maxTasksPerOwner = 32
)

type taskEntry struct {
	task    Task
	owner   string
	cancel  context.CancelFunc
	updated time.Time
	pending bool
}

type taskStore struct {
	mu    sync.Mutex
	tasks map[string]*taskEntry
}

func newTaskStore() *taskStore {
	return &taskStore{tasks: make(map[string]*taskEntry)}
}

func (s *taskStore) key(id, owner string) string { return owner + "|" + id }

// find resolves a task by its public id and owner.
func (s *taskStore) find(id, owner string) *taskEntry {
	return s.tasks[s.key(id, owner)]
}

// reserve allocates a task slot without exposing it yet. The caller attaches
// the real conversation context before the task becomes visible, so a failed
// conversation lookup cannot leave a task with the wrong contextId.
func (s *taskStore) reserve(id, owner string, ctx context.Context, cancel context.CancelFunc) (*taskEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.removeExpired(now)
	key := s.key(id, owner)
	if s.tasks[key] != nil {
		return nil, false
	}
	if s.countOwnerLocked(owner) >= maxTasksPerOwner {
		return nil, false
	}
	if len(s.tasks) >= maxStoredTasks {
		var oldestKey string
		var oldest *taskEntry
		for key, entry := range s.tasks {
			if !terminalTaskState(entry.task.Status.State) {
				continue
			}
			if oldest == nil || entry.updated.Before(oldest.updated) {
				oldestKey, oldest = key, entry
			}
		}
		if oldest == nil {
			return nil, false
		}
		delete(s.tasks, oldestKey)
	}
	entry := &taskEntry{
		task: Task{
			ID:        id,
			ContextID: "",
			Status: TaskStatus{
				State:     "TASK_STATE_SUBMITTED",
				Timestamp: timestamp(),
			},
		},
		owner:   owner,
		cancel:  cancel,
		updated: now,
		pending: true,
	}
	_ = ctx
	s.tasks[key] = entry
	return entry, true
}

// commitContext makes a reserved task visible with its real conversation ID.
func (s *taskStore) commitContext(id, owner, contextID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.find(id, owner)
	if entry == nil || !entry.pending {
		return false
	}
	entry.task.ContextID = contextID
	entry.pending = false
	entry.updated = time.Now()
	return true
}

// release removes a reserved task that never became visible.
func (s *taskStore) release(id, owner string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tasks, s.key(id, owner))
}

func (s *taskStore) countOwnerLocked(owner string) int {
	count := 0
	for _, entry := range s.tasks {
		if entry.owner == owner {
			count++
		}
	}
	return count
}

// create is the test/helper constructor: a task is immediately visible with
// its id as placeholder context. Production paths use reserve/commitContext.
func (s *taskStore) create(id, owner string, ctx context.Context, cancel context.CancelFunc) (*taskEntry, bool) {
	entry, ok := s.reserve(id, owner, ctx, cancel)
	if !ok {
		return nil, false
	}
	if !s.commitContext(id, owner, id) {
		s.release(id, owner)
		return nil, false
	}
	return entry, true
}

func (s *taskStore) removeExpired(now time.Time) {
	for key, entry := range s.tasks {
		if now.Sub(entry.updated) <= taskTTL {
			continue
		}
		if entry.cancel != nil {
			entry.cancel()
		}
		delete(s.tasks, key)
	}
}

func terminalTaskState(state string) bool {
	switch state {
	case "TASK_STATE_COMPLETED", "TASK_STATE_FAILED", "TASK_STATE_CANCELED":
		return true
	default:
		return false
	}
}

func (s *taskStore) setStatus(id, owner, state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.find(id, owner); entry != nil {
		entry.task.Status = TaskStatus{State: state, Timestamp: timestamp()}
		entry.updated = time.Now()
	}
}

// setStatusIf transitions only when the task is still in one of the expected
// states. This prevents a late completion error from overwriting CANCELED.
func (s *taskStore) setStatusIf(id, owner, state string, allowed ...string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.find(id, owner)
	if entry == nil {
		return false
	}
	for _, current := range allowed {
		if entry.task.Status.State != current {
			continue
		}
		entry.task.Status = TaskStatus{State: state, Timestamp: timestamp()}
		entry.updated = time.Now()
		return true
	}
	return false
}

func (s *taskStore) setTask(id, owner string, task Task) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.find(id, owner); entry != nil {
		entry.task = task
		entry.updated = time.Now()
	}
}

// complete transitions a running task to COMPLETED and stores its final task
// in one step. It refuses to overwrite CANCELED or FAILED states, so a cancel
// that arrives during completion cannot be lost.
func (s *taskStore) complete(id, owner string, task Task) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.find(id, owner)
	if entry == nil || entry.pending {
		return false
	}
	switch entry.task.Status.State {
	case "TASK_STATE_WORKING", "TASK_STATE_SUBMITTED":
	default:
		return false
	}
	task.Status.State = "TASK_STATE_COMPLETED"
	task.Status.Timestamp = timestamp()
	entry.task = task
	entry.updated = time.Now()
	return true
}

func (s *taskStore) appendHistory(id, owner string, message Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.find(id, owner); entry != nil {
		entry.task.History = append(entry.task.History, message)
		entry.updated = time.Now()
	}
}

func (s *taskStore) get(id, owner string) (Task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeExpired(time.Now())
	entry := s.find(id, owner)
	if entry == nil || entry.pending {
		return Task{}, false
	}
	return entry.task, true
}

func (s *taskStore) list(owner, contextID, state string) []Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeExpired(time.Now())
	out := make([]Task, 0, len(s.tasks))
	for _, entry := range s.tasks {
		if entry.pending || entry.owner != owner {
			continue
		}
		if contextID != "" && entry.task.ContextID != contextID {
			continue
		}
		if state != "" && entry.task.Status.State != state {
			continue
		}
		out = append(out, entry.task)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *taskStore) cancel(id, owner string) (Task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeExpired(time.Now())
	entry := s.find(id, owner)
	if entry == nil {
		return Task{}, false
	}
	if entry.pending {
		// The task was reserved but not visible yet; make the cancellation
		// observable instead of leaving a pending entry that GetTask hides.
		entry.pending = false
		entry.task.ContextID = ""
	}
	if entry.cancel != nil {
		entry.cancel()
	}
	entry.task.Status = TaskStatus{State: "TASK_STATE_CANCELED", Timestamp: timestamp()}
	entry.updated = time.Now()
	task := entry.task
	return task, true
}

func timestamp() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}
