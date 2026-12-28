// session.go holds rooted.

package engine

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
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
	joined    set.Set[string] // mount points whose trees are part of this one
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
	scanning atomic.Bool  // a rescan runs
	running  atomic.Int32 // first scans that run
	stale    atomic.Bool  // events were lost, and the next scan repairs it
	late     atomic.Bool  // the newest events were not in the last answer of the watcher
	kick     chan struct{}

	// marks finds a directory by its mark. Only the writer uses it.
	marks map[string]*tree.Dir
	// skips lists the mount points that a tree leaves out, by tree root. Only the writer uses it.
	skips   map[string][]string
	exclude *fstree.Excluder
	// scans holds the first scans that run, by root. held keeps the changes under them. Only the writer uses them.
	scans     map[string]*task
	held      map[watchDir]map[string]bool
	heldNames int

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
		scans:   map[string]*task{},
		held:    map[watchDir]map[string]bool{},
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

// requestRescan asks the background loop for a new scan of every tree.
func (s *session) requestRescan() *task {
	s.taskMu.Lock()
	if s.again == nil {
		s.again = newTask("")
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

// forget lets the next query for root scan it again.
func (s *session) forget(root string) {
	s.taskMu.Lock()
	delete(s.tasks, root)
	s.taskMu.Unlock()
}
