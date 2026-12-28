// Package engine owns the index. The first query scans the disk. Later queries
// read memory, which a watcher keeps current. The index goes away when no query
// arrives for the length of the TTL.
package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
	"github.com/wow-look-at-my/mcp-file-browser/internal/mounts"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

// Options configures an Engine.
type Options struct {
	Root     string
	Excludes []string
	// TTL is how long the index lives after the last query.
	TTL time.Duration
	// MaxWait bounds how long one query waits for a scan. Zero means no bound.
	MaxWait time.Duration
	// Refresh is the least time between scans for directories without a watcher.
	Refresh time.Duration
	Workers int
	// PerDirectory turns filesystem marks off, as if the process had no privileges.
	PerDirectory bool
	// readMounts replaces mounts.Read in tests.
	readMounts func() (mounts.Table, error)
}

// Engine answers queries. All methods are safe for concurrent use.
type Engine struct {
	opt Options

	mu      sync.Mutex
	session *session
	active  int
	timer   *time.Timer
}

// New checks the options. It reads nothing from the disk.
func New(opt Options) (*Engine, error) {
	root, err := filepath.Abs(opt.Root)
	if err != nil {
		return nil, err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, err
	}
	if opt.TTL <= 0 || opt.Refresh <= 0 {
		return nil, errors.New("the TTL and the refresh interval must be positive")
	}
	if _, err := fstree.NewExcluder(opt.Excludes); err != nil {
		return nil, err
	}
	opt.Root = root
	if opt.readMounts == nil {
		opt.readMounts = mounts.Read
	}
	return &Engine{opt: opt}, nil
}

// Close drops the index.
func (e *Engine) Close() {
	e.mu.Lock()
	s := e.session
	e.session = nil
	if e.timer != nil {
		e.timer.Stop()
	}
	e.mu.Unlock()
	if s != nil {
		s.close()
	}
}

// acquire returns the live session and holds off its expiry until release.
func (e *Engine) acquire() (*session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.session == nil {
		s, err := newSession(e.opt)
		if err != nil {
			return nil, err
		}
		e.session = s
	}
	e.active++
	return e.session, nil
}

func (e *Engine) release() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.active--
	if e.timer != nil {
		e.timer.Stop()
	}
	s := e.session
	e.timer = time.AfterFunc(e.opt.TTL, func() { e.expire(s) })
}

func (e *Engine) expire(s *session) {
	e.mu.Lock()
	if e.session != s || s == nil || e.active > 0 {
		e.mu.Unlock()
		return
	}
	if s.busy() {
		e.timer = time.AfterFunc(e.opt.TTL, func() { e.expire(s) })
		e.mu.Unlock()
		return
	}
	e.session = nil
	e.mu.Unlock()
	s.close()
	debug.FreeOSMemory()
}

// Live reports whether an index is in memory.
func (e *Engine) Live() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.session != nil
}

// View is what a query sees. It is valid only inside the callback.
type View struct {
	Path string
	Dir  *tree.Dir  // the directory at Path, or the parent of a file
	File *tree.File // set when Path is a file
	Info Info
}

// Query calls fn with the entry at path. Each change that finished before the
// call is visible when a watcher covers the directory.
func (e *Engine) Query(ctx context.Context, path string, progress func(entries int64), fn func(View) error) error {
	path, dir, err := e.locate(path)
	if err != nil {
		return err
	}
	s, err := e.acquire()
	if err != nil {
		return err
	}
	defer e.release()

	if err := s.prepare(ctx, dir, progress); err != nil {
		return err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	r := s.treeAt(dir)
	if r == nil {
		return fmt.Errorf("%s was unmounted", dir)
	}
	d, above, missing := r.tree.Lookup(dir)
	if d == nil && above.Unreadable {
		return fmt.Errorf("%s: permission denied when the index read it", above.Path())
	}
	if d == nil {
		return fmt.Errorf("%s is excluded from the index", filepath.Join(above.Path(), missing))
	}
	v := View{Path: path, Dir: d, Info: s.info(r)}
	if path != dir {
		if v.File = d.File(filepath.Base(path)); v.File == nil {
			return fmt.Errorf("%s is excluded from the index", path)
		}
	}
	return fn(v)
}

// prepare reads what a question about dir needs and brings it up to date. It
// plans again after that, because a mount can change what dir needs.
func (s *session) prepare(ctx context.Context, dir string, progress func(int64)) error {
	expired := s.limit()
	var before []string
	for {
		base, below, err := s.plan(dir)
		if err != nil {
			return err
		}
		needs := append([]string{base}, below...)
		if before != nil && slices.Equal(before, needs) {
			return nil
		}
		before = needs
		tasks := s.ensure(needs)
		if err := s.wait(ctx, dir, tasks, expired, progress); err != nil {
			return err
		}
		if err := tasks[0].err; err != nil {
			return err
		}
		s.sync(dir, below)
	}
}

// locate resolves path and returns the directory to look up as well.
func (e *Engine) locate(path string) (full, dir string, err error) {
	if path == "" {
		path = e.opt.Root
	}
	if full, err = filepath.Abs(path); err != nil {
		return "", "", err
	}
	if full, err = filepath.EvalSymlinks(full); err != nil {
		return "", "", err
	}
	if !fstree.IsWithin(full, e.opt.Root) {
		return "", "", fmt.Errorf("%s is outside the indexed root %s", full, e.opt.Root)
	}
	st, err := os.Lstat(full)
	if err != nil {
		return "", "", err
	}
	if st.IsDir() {
		return full, full, nil
	}
	return full, filepath.Dir(full), nil
}

// Rescan reads everything in the index again and waits for the result.
func (e *Engine) Rescan(ctx context.Context, progress func(entries int64)) error {
	s, err := e.acquire()
	if err != nil {
		return err
	}
	defer e.release()
	t := s.requestRescan()
	if err := s.wait(ctx, "the new scan", []*task{t}, s.limit(), progress); err != nil {
		return err
	}
	return t.err
}
