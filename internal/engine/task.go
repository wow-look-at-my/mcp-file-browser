// task.go holds task.

package engine

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"
)

// task is a scan that queries wait for.
type task struct {
	root     string
	done     chan struct{}
	started  time.Time
	entries  atomic.Int64
	expected int64 // zero when the filesystem does not say
	err      error // set before done closes
}

func newTask(root string) *task {
	return &task{root: root, done: make(chan struct{}), started: time.Now()}
}

func (t *task) ready() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

// IndexingError means that the scan still runs. The same query succeeds later.
type IndexingError struct {
	Path     string
	Entries  int64
	Expected int64 // zero when unknown
	Elapsed  time.Duration
}

func (e *IndexingError) Error() string {
	elapsed := e.Elapsed.Round(time.Second)
	if e.Expected < e.Entries || e.Entries == 0 {
		return fmt.Sprintf("%s is not ready: %d entries read in %s", e.Path, e.Entries, elapsed)
	}
	left := time.Duration(float64(e.Elapsed) * float64(e.Expected-e.Entries) / float64(e.Entries))
	return fmt.Sprintf("%s is not ready: %d%% done, %d of about %d entries in %s, about %s left",
		e.Path, 100*e.Entries/e.Expected, e.Entries, e.Expected, elapsed, left.Round(time.Second))
}

// indexing describes how far the scans are.
func indexing(path string, tasks []*task) *IndexingError {
	e := &IndexingError{Path: path}
	known := true
	for _, t := range tasks {
		e.Entries += t.entries.Load()
		e.Expected += t.expected
		known = known && t.expected > 0
		e.Elapsed = max(e.Elapsed, time.Since(t.started))
	}
	if !known {
		e.Expected = 0
	}
	return e
}

// ensure starts the scans of the filesystems at roots that have none yet.
func (s *session) ensure(roots []string) []*task {
	s.taskMu.Lock()
	defer s.taskMu.Unlock()
	tasks := make([]*task, len(roots))
	for i, root := range roots {
		t := s.tasks[root]
		if t == nil {
			t = newTask(root)
			if s.isMount(root) {
				t.expected = usedInodes(root)
			}
			s.tasks[root] = t
			s.running.Add(1)
			s.wg.Go(func() { s.first(t) })
		}
		tasks[i] = t
	}
	return tasks
}

// wait returns when every task is done, or with an IndexingError when expired
// fires first.
func (s *session) wait(ctx context.Context, path string, tasks []*task, expired <-chan time.Time, progress func(int64)) error {
	tick := time.NewTicker(progressEvery)
	defer tick.Stop()
	for _, t := range tasks {
		for !t.ready() {
			select {
			case <-t.done:
			case <-ctx.Done():
				return ctx.Err()
			case <-s.ctx.Done():
				return s.ctx.Err()
			case <-expired:
				return indexing(path, tasks)
			case <-tick.C:
				if progress != nil {
					progress(indexing(path, tasks).Entries)
				}
			}
		}
	}
	return nil
}

// limit returns the channel that ends the wait of one query.
func (s *session) limit() <-chan time.Time {
	if s.opt.MaxWait <= 0 {
		return nil
	}
	return time.After(s.opt.MaxWait)
}
