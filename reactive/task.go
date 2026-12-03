package reactive

import (
	"context"
	"sync"
)

// TaskStatus describes the lifecycle state of a non-blocking extended Task.
type TaskStatus string

const (
	TaskIdle      TaskStatus = "idle"
	TaskRunning   TaskStatus = "running"
	TaskSucceeded TaskStatus = "succeeded"
	TaskFailed    TaskStatus = "failed"
	TaskCancelled TaskStatus = "cancelled"
)

// TaskState holds an immutable snapshot of a Task's progress and outcome.
type TaskState[T any] struct {
	Status   TaskStatus
	Progress float64
	Result   T
	Err      error
}

// Task executes long-running work outside the reactive flush (such as slow
// simulations, external API calls, or model inference) and re-enters the
// reactive Graph via a Signal[TaskState[T]] when progress or completion occurs.
type Task[T any] struct {
	id     string
	state  *Signal[TaskState[T]]
	mu     sync.Mutex
	runSeq uint64
	cancel context.CancelFunc
	done   chan struct{}
}

// NewTask registers an asynchronous Task in g backed by a Signal named id.
func NewTask[T any](g *Graph, id string) *Task[T] {
	sig := NewSignalWithEqual(g, id, TaskState[T]{Status: TaskIdle}, nil)
	return &Task[T]{
		id:    id,
		state: sig,
	}
}

// ID returns the task's node ID in the Graph.
func (t *Task[T]) ID() string { return t.id }

// State reads the current TaskState and tracks a reactive dependency on it.
func (t *Task[T]) State(r *ReadCtx) TaskState[T] {
	return t.state.Get(r)
}

// Start cancels any previous in-flight run of this task and starts fn in a
// background goroutine. fn receives a cancellable context and a reportProgress
// callback (0.0..1.0).
func (t *Task[T]) Start(parent context.Context, fn func(ctx context.Context, reportProgress func(float64)) (T, error)) {
	if parent == nil {
		parent = context.Background()
	}

	t.mu.Lock()
	if t.cancel != nil {
		t.cancel()
	}
	t.runSeq++
	mySeq := t.runSeq
	runCtx, cancel := context.WithCancel(parent)
	t.cancel = cancel
	done := make(chan struct{})
	t.done = done
	t.mu.Unlock()

	t.state.Set(TaskState[T]{Status: TaskRunning, Progress: 0})

	isCurrent := func() bool {
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.runSeq == mySeq
	}

	go func() {
		defer close(done)
		defer cancel()

		reportProgress := func(p float64) {
			if runCtx.Err() != nil || !isCurrent() {
				return
			}
			if p < 0 {
				p = 0
			}
			if p > 1 {
				p = 1
			}
			t.state.Set(TaskState[T]{Status: TaskRunning, Progress: p})
		}

		res, err := fn(runCtx, reportProgress)
		if !isCurrent() {
			return
		}
		if runCtx.Err() != nil {
			t.state.Set(TaskState[T]{Status: TaskCancelled, Err: runCtx.Err()})
			return
		}
		if err != nil {
			t.state.Set(TaskState[T]{Status: TaskFailed, Err: err})
			return
		}
		t.state.Set(TaskState[T]{Status: TaskSucceeded, Progress: 1, Result: res})
	}()
}

// Cancel requests cancellation of the currently running invocation, if any.
func (t *Task[T]) Cancel() {
	t.mu.Lock()
	cancel := t.cancel
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Wait blocks until the latest Start invocation finishes or ctx is cancelled.
func (t *Task[T]) Wait(ctx context.Context) error {
	t.mu.Lock()
	done := t.done
	t.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
