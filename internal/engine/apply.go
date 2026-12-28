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

