// build.go holds builder.

package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wow-look-at-my/go-containers/set"
	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

// builder is the sink of a walk. It builds a detached tree. The tag of each
// directory is its *tree.Dir, so the workers share nothing.
type builder struct {
	s   *session
	top *tree.Dir
}

func (b *builder) dir(tag any) *tree.Dir {
	if tag == nil {
		return b.top
	}
	return tag.(*tree.Dir)
}

// AddDir runs before the walk reads any of the subdirectories in entries. So a
// mark that is set here sees every change that the walk itself misses.
func (b *builder) AddDir(_ string, tag any, entries []fstree.Entry) {
	count := 0
	for i := range entries {
		if entries[i].IsDir {
			count++
		}
	}
	files := make([]tree.File, 0, len(entries)-count)
	dirs := make([]*tree.Dir, 0, count)
	for i := range entries {
		e := &entries[i]
		if !e.IsDir {
			files = append(files, tree.File{
				Name: e.Name, Blocks: int64(e.Stat.Blocks), Size: e.Stat.Size, Ino: e.Stat.Ino, Multi: e.Stat.Nlink > 1,
			})
			continue
		}
		c := &tree.Dir{Name: e.Name, Blocks: int64(e.Stat.Blocks), Size: e.Stat.Size, Dev: e.Stat.Dev, Ino: e.Stat.Ino}
		b.s.mark(c, e.Full)
		e.Tag = c
		dirs = append(dirs, c)
	}
	d := b.dir(tag)
	d.SetFiles(files)
	d.SetDirs(dirs)
}

func (b *builder) DirError(_ string, tag any, err error) {
	if errors.Is(err, fs.ErrPermission) {
		// Another scan would find nothing new here.
		d := b.dir(tag)
		d.Unreadable, d.Unwatched = true, false
	}
}

// mark puts a watch on a directory, or records that it has none.
func (s *session) mark(d *tree.Dir, path string) {
	if s.watcher == nil {
		d.Unwatched = true
		return
	}
	mark, err := s.watcher.MarkDir(path, d.Dev)
	d.Mark, d.Unwatched = mark, err != nil
}

// remember makes the marks of a new subtree known. The caller holds the writer token.
func (s *session) remember(root *tree.Dir) {
	root.Walk(func(d *tree.Dir) bool {
		if d.Mark != "" {
			s.marks[d.Mark] = d
		}
		return true
	})
}

// scan reads the directory at path and everything below it, except for skips.
// It counts entries as it goes. It changes nothing in the session, so scans of
// several drives run side by side.
func (s *session) scan(path, name string, skips []string, entries *atomic.Int64) (*tree.Dir, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, fmt.Errorf("%s is not a directory", path)
	}
	top := &tree.Dir{Name: name, Blocks: int64(st.Blocks) * blockUnit, Size: st.Size, Dev: uint64(st.Dev), Ino: st.Ino}
	s.mark(top, path)
	opt := fstree.Options{Excludes: s.opt.Excludes, FullLiterals: skips, Workers: s.opt.Workers, Stat: true}
	if entries != nil {
		opt.Progress = func(n int, _ bool) { entries.Store(int64(n)) }
	}
	if _, err := fstree.WalkParallel(s.ctx, &builder{s: s, top: top}, []string{path}, opt); err != nil {
		return nil, err
	}
	return top, nil
}

func (s *session) scanRoot(root string, skips []string, entries *atomic.Int64) (*rooted, error) {
	start := time.Now()
	d, err := s.scan(root, root, skips, entries)
	if err != nil {
		return nil, err
	}
	return &rooted{tree: tree.New(d), joined: set.New[string](), scannedAt: start, took: time.Since(start)}, nil
}

// markMount watches the filesystem at path as a whole where that works.
// Otherwise the scan marks each directory.
func (s *session) markMount(path string) {
	if s.watcher == nil || s.opt.PerDirectory {
		return
	}
	if err := s.watcher.MarkFilesystem(path); err != nil && !errors.Is(err, unix.EPERM) {
		log.Printf("watch each directory instead: %v", err)
	}
}

// usedInodes estimates the number of entries on the filesystem at path. It
// answers zero for a filesystem that does not say, such as btrfs.
func usedInodes(path string) int64 {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0
	}
	return max(0, int64(st.Files)-int64(st.Ffree))
}

// first builds the tree that t waits for. It holds the writer token only at
// the start and at the end, so queries of other drives go on.
func (s *session) first(t *task) {
	defer close(t.done)
	s.lock()
	s.scans[t.root] = t
	skips := s.skipped(t.root)
	s.markMount(t.root)
	s.unlock()

	r, err := s.scanRoot(t.root, skips, &t.entries)
	s.finish(t, r, err)
}

// finish puts the result of a first scan in place and catches up on the changes
// that happened meanwhile.
func (s *session) finish(t *task, r *rooted, err error) {
	s.lock()
	defer s.unlock()
	delete(s.scans, t.root)
	s.running.Add(-1)

	if err != nil {
		t.err = err
		s.forget(t.root)
	} else {
		s.mu.Lock()
		s.trees[t.root] = r
		s.mu.Unlock()
		s.remember(r.tree.Root)
	}
	held := s.held
	s.held, s.heldNames = map[watchDir]map[string]bool{}, 0
	s.applyChanges(held)
	s.applyEvents()
}

// rescan builds every tree again. Queries read the present trees meanwhile.
func (s *session) rescan() time.Duration {
	start := time.Now()
	s.lock()
	defer s.unlock()
	s.scanning.Store(true)
	defer s.scanning.Store(false)

	s.taskMu.Lock()
	t := s.again
	s.again = nil
	s.taskMu.Unlock()
	if t == nil {
		t = newTask("")
	}
	defer close(t.done)

	s.updateMounts()
	fresh := make(map[string]*rooted, len(s.trees))
	for root, old := range s.trees {
		r, err := s.scanRoot(root, s.skipped(root), &t.entries)
		if s.ctx.Err() != nil {
			t.err = s.ctx.Err()
			return 0
		}
		if err != nil {
			log.Printf("drop %s from the index: %v", root, err)
			s.forget(root)
			continue
		}
		r.joined = old.joined
		fresh[root] = r
	}
	s.mu.Lock()
	s.trees = fresh
	s.mu.Unlock()
	clear(s.marks)
	for _, r := range fresh {
		s.remember(r.tree.Root)
	}
	s.stale.Store(false)
	s.applyEvents()
	return time.Since(start)
}
