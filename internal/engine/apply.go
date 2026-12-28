// apply.go holds dirty.

package engine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"

	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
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
	if d != nil && d.Batch == s.batch {
		return // A scan read it after the change.
	}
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

	skips := s.skipped(r.tree.Root.Name)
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
		c := d.Child(name)
		// A new directory can get the inode number of a deleted one.
		if c != nil && c.Ino == st.Ino && c.Dev == uint64(st.Dev) && (!entry || c.Batch == s.batch) {
			continue
		}
		fresh, err := s.scan(full, name, skips, s.batch, nil)
		if err != nil {
			continue // The directory is gone again, and its event waits.
		}
		u.Dirs = append(u.Dirs, fresh)
	}
	s.mu.Lock()
	r.tree.Apply(d, u)
	s.mu.Unlock()
}

