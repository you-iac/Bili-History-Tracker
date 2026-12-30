// Package taskqueue 提供有界的进程内任务队列。消息在处理器确认前保留，退出后不恢复。
// 业务处理器负责幂等接管和持久化。接口与生命周期见 docs/client-download-intake.md。
package taskqueue

import (
	"context"
	"errors"
	"sync"
	"time"
)

var (
	ErrFull    = errors.New("任务队列已满，请稍后重试")
	ErrClosed  = errors.New("任务队列已关闭")
	ErrInvalid = errors.New("无效的队列消息或操作")
	ErrStale   = errors.New("任务已取消或本次领取已失效")
)

type State string

const (
	Pending State = "等待中"
	Running State = "运行中"
	Paused  State = "已暂停"
	Failed  State = "失败"
)

// Message 的载荷在发布后只读。相同 Key 在队列内只保留一个请求。
type Message[T any] struct {
	ID, Key, Kind string
	Version       uint
	Payload       T
	Created       time.Time
	Due           time.Time
}

type Entry[T any] struct {
	Message[T]
	State    State
	Reason   string
	Attempts int
	Priority bool
}

// Token 只对同一个队列的一次领取有效。
type Token struct {
	ID         string
	Generation uint64
}
type Delivery[T any] struct {
	Entry[T]
	Token Token
	// Context 在本次投递被取消、撤回或结束时取消，不能作为已接管任务的上下文。
	Context context.Context
}

// Queue 的方法可并发调用。Receive 阻塞等待，其他操作不等待容量和消费者。
type Queue[T any] interface {
	Publish(Message[T]) (Entry[T], bool, error)
	Receive(context.Context) (Delivery[T], error)
	Current(Token) bool
	Ack(Token) error
	Retry(Token, time.Time, string) error
	Defer(Token, time.Time, string) error
	Fail(Token, string) error
	Lookup(string) (Entry[T], bool)
	List() []Entry[T]
	Control(string, string) error
	Close()
}

type record[T any] struct {
	Entry[T]
	token  Token
	cancel context.CancelFunc
}

type memory[T any] struct {
	validate   func(Message[T]) bool
	mu         sync.Mutex
	closed     bool
	limit      int
	generation uint64
	entries    map[string]*record[T]
	order      []string
	wake       chan struct{}
}

// NewMemory 创建一个队列实例。容量包括在途、暂停、失败和等待重试的消息。
// validate 可由调用者提供，用于按具体载荷限制大小或版本。校验函数应纯读且可并发。
func NewMemory[T any](limit int, validate func(Message[T]) bool) Queue[T] {
	return &memory[T]{validate: validate, limit: limit, entries: make(map[string]*record[T]), wake: make(chan struct{})}
}

// 在锁内广播变化，等待方重新检查就绪条件，通道不携带消息。
func (q *memory[T]) notify() { close(q.wake); q.wake = make(chan struct{}) }

func (q *memory[T]) Publish(m Message[T]) (Entry[T], bool, error) {
	if q.validate != nil && !q.validate(m) {
		return Entry[T]{}, false, ErrInvalid
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return Entry[T]{}, false, ErrClosed
	}
	if m.ID == "" || m.Key == "" {
		return Entry[T]{}, false, ErrInvalid
	}
	if old := q.entries[m.ID]; old != nil && old.Key != m.Key {
		return Entry[T]{}, false, ErrInvalid
	}
	for _, r := range q.entries {
		if r.Key == m.Key {
			return r.Entry, true, nil
		}
	}
	if len(q.order) >= q.limit {
		return Entry[T]{}, false, ErrFull
	}
	if m.Created.IsZero() {
		m.Created = time.Now()
	}
	e := Entry[T]{Message: m, State: Pending}
	q.entries[m.ID] = &record[T]{Entry: e}
	q.order = append(q.order, m.ID)
	q.notify()
	return e, false, nil
}

func (q *memory[T]) Receive(ctx context.Context) (Delivery[T], error) {
	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return Delivery[T]{}, ErrClosed
		}
		if ctx.Err() != nil {
			q.mu.Unlock()
			return Delivery[T]{}, ctx.Err()
		}
		now := time.Now()
		var next time.Time
		for _, id := range q.order {
			r := q.entries[id]
			if r.State != Pending {
				continue
			}
			if r.Due.After(now) {
				if next.IsZero() || r.Due.Before(next) {
					next = r.Due
				}
				continue
			}
			q.generation++
			r.token = Token{id, q.generation}
			r.State, r.Reason, r.Due = Running, "", time.Time{}
			work, cancel := context.WithCancel(ctx)
			r.cancel = cancel
			d := Delivery[T]{r.Entry, r.token, work}
			q.mu.Unlock()
			return d, nil
		}
		wake := q.wake
		q.mu.Unlock()
		var timer *time.Timer
		var due <-chan time.Time
		if !next.IsZero() {
			timer = time.NewTimer(time.Until(next))
			due = timer.C
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-due:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}
func (q *memory[T]) valid(t Token) bool {
	r := q.entries[t.ID]
	return !q.closed && r != nil && r.State == Running && t == r.token
}
func (q *memory[T]) Current(t Token) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.valid(t)
}

func (q *memory[T]) remove(id string) {
	delete(q.entries, id)
	for i, v := range q.order {
		if v == id {
			q.order = append(q.order[:i], q.order[i+1:]...)
			return
		}
	}
}
func (q *memory[T]) finish(t Token, state State, due time.Time, reason string, attempt bool) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.valid(t) {
		return ErrStale
	}
	r := q.entries[t.ID]
	r.cancel()
	r.cancel = nil
	if state == "" {
		q.remove(t.ID)
	} else {
		r.State, r.Reason, r.Due = state, reason, due
		if attempt {
			r.Attempts++
		}
	}
	q.notify()
	return nil
}
func (q *memory[T]) Ack(t Token) error { return q.finish(t, "", time.Time{}, "", false) }
func (q *memory[T]) Retry(t Token, due time.Time, reason string) error {
	return q.finish(t, Pending, due, reason, true)
}
func (q *memory[T]) Fail(t Token, reason string) error {
	return q.finish(t, Failed, time.Time{}, reason, false)
}
func (q *memory[T]) Lookup(id string) (Entry[T], bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if r := q.entries[id]; r != nil {
		return r.Entry, true
	}
	return Entry[T]{}, false
}
func (q *memory[T]) List() []Entry[T] {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Entry[T], 0, len(q.order))
	for _, id := range q.order {
		out = append(out, q.entries[id].Entry)
	}
	return out
}

func (q *memory[T]) Control(id, action string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return ErrClosed
	}
	r := q.entries[id]
	if r == nil {
		return ErrInvalid
	}
	switch {
	case action == "cancel":
		if r.cancel != nil {
			r.cancel()
		}
		q.remove(id)
	case action == "pause" && (r.State == Pending || r.State == Running):
		if r.cancel != nil {
			r.cancel()
			r.cancel = nil
		}
		r.State = Paused
	case action == "resume" && r.State == Paused:
		r.State = Pending
	case action == "retry" && r.State == Failed:
		r.State, r.Due, r.Reason, r.Attempts = Pending, time.Time{}, "", 0
	case action == "top" && r.State == Pending:
		for i, v := range q.order {
			if v == id {
				copy(q.order[1:i+1], q.order[:i])
				q.order[0] = id
				break
			}
		}
		r.Priority = true
	default:
		return ErrInvalid
	}
	q.notify()
	return nil
}

func (q *memory[T]) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.closed {
		q.closed = true
		for _, r := range q.entries {
			if r.cancel != nil {
				r.cancel()
			}
		}
		clear(q.entries)
		q.order = nil
		q.notify()
	}
}

// Defer 仅推迟领取，共享限流等等待不占用单条消息的重试次数。
func (q *memory[T]) Defer(t Token, due time.Time, reason string) error {
	return q.finish(t, Pending, due, reason, false)
}
