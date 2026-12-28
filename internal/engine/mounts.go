// mounts.go holds plan.

package engine

import (
	"cmp"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"

	"github.com/wow-look-at-my/go-containers/set"
	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
	"github.com/wow-look-at-my/mcp-file-browser/internal/mounts"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

// plan names the filesystems that a question about dir needs. base holds dir
// itself. below lists the disks that are mounted somewhere under dir. No other
// drive is read.
func (s *session) plan(dir string) (base string, below []string, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	root := s.opt.Root
	enter, skip := s.table.Split(root)
	if slices.ContainsFunc(skip, func(m mounts.Mount) bool { return fstree.IsWithin(dir, m.Path) }) {
		m, _ := s.table.At(dir)
		if !m.Usable() {
			return "", nil, fmt.Errorf("%s is a %s filesystem, which stores no files", m.Path, m.Type)
		}
		root = m.Path
		enter, _ = s.table.Split(root)
	}
	base = root
	for _, m := range enter {
		switch {
		case !fstree.IsWithin(m.Path, root) || m.Path == root:
		case fstree.IsWithin(dir, m.Path):
			if len(m.Path) > len(base) {
				base = m.Path
			}
		case fstree.IsWithin(m.Path, dir) && isDir(m.Path):
			below = append(below, m.Path)
		}
	}
	return base, below, nil
}

// isDir is false for the mount of a single file, as containers have.
func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// skipped lists the mount points that the tree at root leaves out. That is
// every one below root whose own tree is not part of it yet.
func (s *session) skipped(root string) []string {
	if paths, ok := s.skips[root]; ok {
		return paths
	}
	r := s.trees[root]
	paths := []string{}
	for _, m := range s.table.Mounts {
		if m.Path != root && fstree.IsWithin(m.Path, root) && (r == nil || !r.joined.Contains(m.Path)) {
			paths = append(paths, m.Path)
		}
	}
	s.skips[root] = paths
	return paths
}

// separate reports whether one of the paths still has a tree of its own.
func (s *session) separate(paths []string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.ContainsFunc(paths, func(p string) bool { return s.trees[p] != nil })
}

// join puts the trees at paths into the trees around them, so that the totals
// above a mount point include it. The caller holds the writer token.
func (s *session) join(paths []string) {
	slices.SortFunc(paths, func(a, b string) int { return cmp.Compare(len(a), len(b)) })
	for _, path := range paths {
		r := s.trees[path]
		if r == nil || path == s.opt.Root {
			continue
		}
		around := s.treeAt(filepath.Dir(path))
		if around == nil {
			continue
		}
		d, _, _ := around.tree.Lookup(filepath.Dir(path))
		if d == nil {
			continue // The mount point is excluded, or in a directory that nobody may read.
		}
		s.mu.Lock()
		r.tree.Root.Name = filepath.Base(path)
		around.tree.Apply(d, tree.Update{Dirs: []*tree.Dir{r.tree.Root}, Blocks: d.Blocks, Size: d.Size})
		around.joined.Add(path)
		for p := range r.joined.All() {
			around.joined.Add(p)
		}
		delete(s.trees, path)
		s.mu.Unlock()
		clear(s.skips)
	}
}

// updateMounts applies mounts and unmounts since the last call, and reports
// whether there were any.
func (s *session) updateMounts() bool {
	table, err := s.opt.readMounts()
	if err != nil {
		log.Printf("read the mount table: %v", err)
		return false
	}
	if slices.Equal(table.Mounts, s.table.Mounts) {
		return false
	}
	changed := set.New[string]()
	for _, pair := range [][2][]mounts.Mount{{s.table.Mounts, table.Mounts}, {table.Mounts, s.table.Mounts}} {
		for _, m := range pair[0] {
			if !slices.Contains(pair[1], m) {
				changed.Add(m.Path)
			}
		}
	}
	paths := slices.SortedFunc(changed.All(), func(a, b string) int { return cmp.Compare(len(a), len(b)) })
	s.mu.Lock()
	s.table = table
	for _, path := range paths {
		if path == s.opt.Root {
			continue
		}
		s.forget(path)
		if r := s.trees[path]; r != nil {
			delete(s.trees, path)
			s.unmark(r.tree.Root)
		}
		for _, r := range s.trees {
			r.joined.Remove(path)
		}
	}
	s.mu.Unlock()
	clear(s.skips)
	// The place of a mount point in the tree around it is stale now.
	for _, path := range paths {
		dir := filepath.Dir(path)
		if r := s.treeAt(dir); r != nil && path != s.opt.Root {
			if d, _, _ := r.tree.Lookup(dir); d != nil {
				s.apply(r, d, dir, map[string]bool{filepath.Base(path): false})
			}
		}
	}
	return true
}

func (s *session) isMount(path string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, _ := s.table.At(path)
	return m.Path == path
}
