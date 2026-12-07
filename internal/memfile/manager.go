package memfile

import (
	"context"
	"sync"
	"time"
)

// memBarrierWaitTimeout caps how long a recall blocks on the barrier before it
// gives up and queries the index as it stands. The background memory write has
// a 120s budget, but a recall must never be hostage to the whole of it: a miss
// is recoverable (recall retries), an unbounded block is not. ctx cancellation
// (a user interrupt of the recall turn) takes precedence over this.
const memBarrierWaitTimeout = 30 * time.Second

// Manager is the barrier between background turn-summary work and recall. A turn
// summary is synthesized, written, and indexed on a detached goroutine, so a
// recall that fires immediately afterwards could otherwise read a stale or
// missing index. Recall calls Wait(ctx, project) first; the background job
// brackets itself with Begin/Done, so Wait blocks until the project's in-flight
// summaries have all landed in the index — but no longer than memBarrierWaitTimeout,
// and never past the recall's own ctx.
//
// The counter is keyed by project so a summary in one workspace never blocks
// recall in another. Readiness is signalled by closing a per-project channel
// rather than a sync.Cond, so Wait can select on it alongside ctx.Done() and a
// timer — a Cond.Wait cannot be interrupted, which is exactly the bug this
// avoids.
type Manager struct {
	mu       sync.Mutex
	inflight map[string]int
	// idle[project] is created on the first Begin of a batch and closed when
	// that batch's inflight count returns to zero. A waiter captures the current
	// channel and blocks on it; a Begin that arrives mid-wait keeps the same
	// channel, so the waiter unblocks only when the project is truly idle.
	idle map[string]chan struct{}
}

// NewManager returns a ready Manager.
func NewManager() *Manager {
	return &Manager{
		inflight: make(map[string]int),
		idle:     make(map[string]chan struct{}),
	}
}

// Begin records that a background summary for project has started. Call it
// synchronously, before launching the goroutine, so a recall that follows the
// turn immediately observes the in-flight work.
func (m *Manager) Begin(project string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.inflight[project] == 0 {
		m.idle[project] = make(chan struct{})
	}
	m.inflight[project]++
	m.mu.Unlock()
}

// Done records that a background summary for project has finished (file written
// and indexed). It wakes any waiter once the project's count reaches zero.
func (m *Manager) Done(project string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.inflight[project] > 0 {
		m.inflight[project]--
	}
	if m.inflight[project] == 0 {
		if ch := m.idle[project]; ch != nil {
			close(ch)
		}
		delete(m.idle, project)
		delete(m.inflight, project)
	}
	m.mu.Unlock()
}

// Wait blocks until no background summary for project is in flight, the wait
// budget expires, or ctx is cancelled — whichever comes first. It returns at
// once when nothing is in flight. A wait that ends early (timeout or ctx) just
// queries the index as it stands; recall treats a miss as retryable, so a
// slightly stale read is recoverable where an unbounded block is not.
func (m *Manager) Wait(ctx context.Context, project string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	ch := m.idle[project]
	m.mu.Unlock()
	if ch == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(memBarrierWaitTimeout)
	defer timer.Stop()
	select {
	case <-ch:
	case <-ctx.Done():
	case <-timer.C:
	}
}
