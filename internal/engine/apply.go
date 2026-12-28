// apply.go holds dirty.

package engine

import (
	"cmp"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"

	"github.com/wow-look-at-my/go-containers/set"
	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
	"github.com/wow-look-at-my/mcp-file-browser/internal/mounts"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
	"github.com/wow-look-at-my/mcp-file-browser/internal/watch"
)

// dirty is a directory with entries to look at again. A true value means that
// the entry is a directory that came or went.
type dirty struct {
	path  string
	names map[string]bool
}

// sync brings the index up to date for a query of dir.
func (s *session) sync(root, dir string) {
	if !s.tryLock() {
		return
	}
	defer s.unlock()
	s.updateMounts()
	s.applyEvents()
	r := s.trees[root]
	if r == nil {
		return
	}
	if d, _, _ := r.tree.Lookup(dir); d != nil && d.Unwatched {
		s.relist(r, d, dir)
	}
}

// applyEvents moves the watcher's changes into the trees. The caller holds the
// writer token.
func (s *session) applyEvents() {
	if s.watcher == nil {
		return
	}
	c := s.watcher.Take()
	s.late.Store(c.Late)
	if c.Lost && !s.stale.Swap(true) {
		log.Print("the kernel dropped events; scan again")
		s.requestRescan()
	}
	for _, d := range s.collect(c) {
		if s.ctx.Err() != nil {
			return
		}
		s.applyPath(d)
	}
}

// collect turns marks into paths. Parents come first, because the scan of a
// new parent covers its children.
func (s *session) collect(c watch.Changes) []dirty {
	list := make([]dirty, 0, len(c.Dirs))
	for dir, names := range c.Dirs {
		path := dir.Path
		if dir.Mark != "" {
			d := s.marks[dir.Mark]
			if d == nil {
				continue
			}
			path = d.Path()
		}
		list = append(list, dirty{path, names})
	}
	slices.SortFunc(list, func(a, b dirty) int { return cmp.Compare(a.path, b.path) })
	return list
}

// treeAt returns the indexed tree that holds path, or nil.
func (s *session) treeAt(path string) *rooted {
	var best *rooted
	for root, r := range s.trees {
		if fstree.IsWithin(path, root) && (best == nil || len(root) > len(best.tree.Root.Name)) {
			best = r
		}
	}
	return best
}

func (s *session) applyPath(c dirty) {
	r := s.treeAt(c.path)
	if r == nil {
		return
	}
	d, above, missing := r.tree.Lookup(c.path)
	if d != nil {
		s.apply(r, d, c.path, c.names)
		return
	}
	s.apply(r, above, above.Path(), map[string]bool{missing: false})
}

// apply looks at the named entries of d on the disk and stores what is there.
func (s *session) apply(r *rooted, d *tree.Dir, path string, names map[string]bool) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return // The parent's own event removes d.
	}
	u := tree.Update{Blocks: int64(st.Blocks) * blockUnit, Size: st.Size}
	root := r.tree.Root.Name
	skips := s.skipped(root)
	var again []*tree.Dir
	for name, entry := range names {
		full := filepath.Join(path, name)
		if name == "" || name == "." || s.exclude.Match(name, full) {
			continue
		}
		err := unix.Lstat(full, &st)
		if slices.Contains(skips, full) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) {
			u.Gone = append(u.Gone, name)
			continue
		}
		if err != nil {
			continue
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			u.Files = append(u.Files, tree.File{
				Name: name, Blocks: int64(st.Blocks) * blockUnit, Size: st.Size, Ino: st.Ino, Multi: st.Nlink > 1,
			})
			continue
		}
		if c := d.Child(name); c != nil && s.same(c, full, &st, entry) {
			if entry {
				again = append(again, c)
			}
			continue
		}
		c, err := s.scan(root, full, name)
		if err != nil {
			continue // The directory is gone again, and its event waits.
		}
		u.Dirs = append(u.Dirs, c)
	}
	s.mu.Lock()
	detached := r.tree.Apply(d, u)
	s.mu.Unlock()
	for _, c := range detached {
		s.unmark(c)
	}
	for _, c := range again {
		s.relist(r, c, filepath.Join(path, c.Name))
	}
}

// same reports whether the directory on the disk is the one in the index. A
// filesystem reuses inode numbers, but a mark holds the generation as well.
func (s *session) same(c *tree.Dir, path string, st *unix.Stat_t, entry bool) bool {
	if c.Ino != st.Ino || c.Dev != uint64(st.Dev) {
		return false
	}
	if !entry || c.Mark == "" {
		return true
	}
	mark, err := s.watcher.MarkDir(path, c.Dev)
	return err == nil && mark == c.Mark
}

// relist compares every entry of d with the disk, one level deep.
func (s *session) relist(r *rooted, d *tree.Dir, path string) {
	names := make(map[string]bool, len(d.Files)+len(d.Dirs))
	for i := range d.Files {
		names[d.Files[i].Name] = false
	}
	for _, c := range d.Dirs {
		names[c.Name] = false
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return
	}
	for _, e := range entries {
		if _, known := names[e.Name()]; !known {
			names[e.Name()] = false
		}
	}
	s.apply(r, d, path, names)
}

// updateMounts applies mounts and unmounts since the last call.
func (s *session) updateMounts() {
	table, err := s.opt.readMounts()
	if err != nil {
		log.Printf("read the mount table: %v", err)
		return
	}
	if slices.Equal(table.Mounts, s.table.Mounts) {
		return
	}
	old := s.table
	s.mu.Lock()
	s.table = table
	s.mu.Unlock()
	clear(s.skips)
	for root, r := range s.trees {
		if m, ok := table.At(root); root != s.opt.Root && (!ok || m.Path != root) {
			s.mu.Lock()
			delete(s.trees, root)
			s.mu.Unlock()
			s.unmark(r.tree.Root)
			s.forget(root)
			continue
		}
		s.remount(r, root, old, table)
	}
}

// remount reads each mount point again whose place in the tree changed.
func (s *session) remount(r *rooted, root string, old, now mounts.Table) {
	place := func(t mounts.Table) map[mounts.Mount]bool {
		enter, skip := t.Split(root)
		at := make(map[mounts.Mount]bool, len(enter)+len(skip))
		for _, m := range enter {
			at[m] = true
		}
		for _, m := range skip {
			at[m] = false
		}
		return at
	}
	before, after := place(old), place(now)
	changed := set.New[string]()
	for m, entered := range after {
		if was, ok := before[m]; ok && was == entered {
			continue
		}
		changed.Add(m.Path)
		if entered {
			s.markMount(m.Path)
		}
	}
	for m := range before {
		if _, ok := after[m]; !ok {
			changed.Add(m.Path)
		}
	}
	for path := range changed.All() {
		if path == root {
			continue
		}
		if d, _, _ := r.tree.Lookup(filepath.Dir(path)); d != nil {
			s.apply(r, d, filepath.Dir(path), map[string]bool{filepath.Base(path): false})
		}
	}
}
