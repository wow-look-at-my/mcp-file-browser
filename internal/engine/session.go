// session.go holds rooted.

package engine

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
	"github.com/wow-look-at-my/mcp-file-browser/internal/mounts"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
	"github.com/wow-look-at-my/mcp-file-browser/internal/watch"
)

const (
	// settle lets a burst of events merge before the index applies them.
	settle = 200 * time.Millisecond
	// syncWait bounds how long a query waits for another change to the index.
	syncWait = 2 * time.Second
	// progressEvery is the interval between progress reports to a waiting query.
	progressEvery = 500 * time.Millisecond
	// restFactor keeps repeated scans to a small share of the time.
	restFactor = 10
)

// rooted is one indexed tree and what is known about its scan.
type rooted struct {
	tree      *tree.Tree
	scannedAt time.Time
	took      time.Duration
}

// task is a scan that queries wait for.
type task struct {
	done    chan struct{}
	started time.Time
	err     error
}

// session is one index, from the first query to the expiry.
type session struct {
	opt    Options
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	watcher  watch.Watcher
	watchErr error // why watcher is nil

	// writer holds one token. Its owner alone may change the trees.
	writer   chan struct{}
	scanning atomic.Bool
	entries  atomic.Int64
	stale    atomic.Bool // events were lost, and the next scan repairs it
	late     atomic.Bool // the newest events were not in the last answer of the watcher
	kick     chan struct{}

	// marks finds a directory by its mark. Only the writer uses it.
	marks map[string]*tree.Dir
	// skips lists the mount points that a tree leaves out, by tree root. Only the writer uses it.
	skips   map[string][]string
	exclude *fstree.Excluder

	mu    sync.RWMutex // guards the contents of the trees and the fields below
	trees map[string]*rooted
	table mounts.Table

	taskMu sync.Mutex
	tasks  map[string]*task
	again  *task
}

func newSession(opt Options) (*session, error) {
	table, err := opt.readMounts()
	if err != nil {
		return nil, fmt.Errorf("read the mount table: %w", err)
	}
	exclude, err := fstree.NewExcluder(opt.Excludes)
	if err != nil {
		return nil, err
	}
	s := &session{
		opt:     opt,
		writer:  make(chan struct{}, 1),
		kick:    make(chan struct{}, 1),
		marks:   map[string]*tree.Dir{},
		skips:   map[string][]string{},
		exclude: exclude,
		trees:   map[string]*rooted{},
		table:   table,
		tasks:   map[string]*task{},
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	if s.watcher, s.watchErr = watch.Open(opt.Root); s.watchErr != nil {
		log.Printf("no live updates: %v", s.watchErr)
	}
	s.wg.Go(s.run)
	return s, nil
}

func (s *session) close() {
	s.cancel()
	s.wg.Wait()
	if s.watcher != nil {
		s.watcher.Close()
	}
}

func (s *session) lock() { s.writer <- struct{}{} }

func (s *session) unlock() { <-s.writer }

// tryLock gives up when a scan runs or another writer holds on for too long.
func (s *session) tryLock() bool {
	if s.scanning.Load() {
		return false
	}
	select {
	case s.writer <- struct{}{}:
		return true
	case <-time.After(syncWait):
		return false
	}
}

// rootFor returns the root of the tree that holds dir. A skipped mount gets a
// tree of its own when a query asks for it.
func (s *session) rootFor(dir string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, skip := s.table.Split(s.opt.Root)
	if !slices.ContainsFunc(skip, func(m mounts.Mount) bool { return fstree.IsWithin(dir, m.Path) }) {
		return s.opt.Root, nil
	}
	m, _ := s.table.At(dir)
	if !m.Usable() {
		return "", fmt.Errorf("%s is a %s filesystem, which stores no files", m.Path, m.Type)
	}
	return m.Path, nil
}

// ensure waits until the tree at root exists. The first caller starts the scan.
func (s *session) ensure(ctx context.Context, root string, limit time.Duration, progress func(int64)) error {
	s.taskMu.Lock()
	t := s.tasks[root]
	if t == nil {
		t = &task{done: make(chan struct{}), started: time.Now()}
		s.tasks[root] = t
		s.wg.Go(func() { s.first(root, t) })
	}
	s.taskMu.Unlock()
	return s.wait(ctx, root, t, limit, progress)
}

func (s *session) first(root string, t *task) {
	defer close(t.done)
	s.lock()
	defer s.unlock()
	s.markMounts(root)
	r, err := s.scanRoot(root)
	if err != nil {
		t.err = err
		s.taskMu.Lock()
		delete(s.tasks, root)
		s.taskMu.Unlock()
		return
	}
	s.mu.Lock()
	s.trees[root] = r
	s.mu.Unlock()
	s.applyEvents()
}

func (s *session) wait(ctx context.Context, root string, t *task, limit time.Duration, progress func(int64)) error {
	select {
	case <-t.done:
		return t.err
	default:
	}
	var expired <-chan time.Time
	if limit > 0 {
		expired = time.After(limit)
	}
	tick := time.NewTicker(progressEvery)
	defer tick.Stop()
	for {
		select {
		case <-t.done:
			return t.err
		case <-ctx.Done():
			return ctx.Err()
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-expired:
			return &IndexingError{Root: root, Entries: s.entries.Load(), Elapsed: time.Since(t.started)}
		case <-tick.C:
			if progress != nil {
				progress(s.entries.Load())
			}
		}
	}
}

// requestRescan asks the background loop for a new scan of every tree.
func (s *session) requestRescan() *task {
	s.taskMu.Lock()
	if s.again == nil {
		s.again = &task{done: make(chan struct{}), started: time.Now()}
	}
	t := s.again
	s.taskMu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default:
	}
	return t
}

// run applies events while no query is there to do it. The kernel queue and
// the pending set stay small that way.
func (s *session) run() {
	var changed <-chan struct{}
	if s.watcher != nil {
		changed = s.watcher.Signal()
	}
	refresh := time.NewTimer(s.opt.Refresh)
	defer refresh.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-changed:
			if !s.sleep(settle) {
				return
			}
			s.lock()
			s.applyEvents()
			s.unlock()
		case <-s.kick:
			s.rescan()
		case <-refresh.C:
			took := time.Duration(0)
			if s.unwatched() {
				took = s.rescan()
			}
			refresh.Reset(max(s.opt.Refresh, restFactor*took))
		}
	}
}

func (s *session) sleep(d time.Duration) bool {
	select {
	case <-s.ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// unwatched reports whether any indexed directory has no watcher.
func (s *session) unwatched() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.trees {
		if countDirs(r.tree.Root, func(d *tree.Dir) bool { return d.Unwatched }) > 0 {
			return true
		}
	}
	return false
}

func countDirs(root *tree.Dir, match func(*tree.Dir) bool) int64 {
	var n int64
	root.Walk(func(d *tree.Dir) bool {
		if match(d) {
			n++
		}
		return true
	})
	return n
}

// rescan builds every tree again while queries keep the ones.
func (s *session) rescan() time.Duration {
	start := time.Now()
	s.lock()
	defer s.unlock()

	s.taskMu.Lock()
	t := s.again
	s.again = nil
	s.taskMu.Unlock()
	if t != nil {
		defer close(t.done)
	}

	s.updateMounts()
	s.marks = map[string]*tree.Dir{}
	fresh := make(map[string]*rooted, len(s.trees))
	for root := range s.trees {
		r, err := s.scanRoot(root)
		if s.ctx.Err() != nil {
			if t != nil {
				t.err = s.ctx.Err()
			}
			return 0
		}
		if err != nil {
			log.Printf("drop %s from the index: %v", root, err)
			s.forget(root)
			continue
		}
		fresh[root] = r
	}
	s.mu.Lock()
	s.trees = fresh
	s.mu.Unlock()
	s.stale.Store(false)
	s.applyEvents()
	return time.Since(start)
}

// forget lets the next query for root scan it again.
func (s *session) forget(root string) {
	s.taskMu.Lock()
	delete(s.tasks, root)
	s.taskMu.Unlock()
}
