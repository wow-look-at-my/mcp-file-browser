// events.go holds maxHeld.

package engine

import (
	"cmp"
	"log"
	"slices"

	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
	"github.com/wow-look-at-my/mcp-file-browser/internal/watch"
)

type watchDir = watch.Dir

// maxHeld bounds the changes that wait for a running scan. More counts as lost events.
const maxHeld = 1 << 20

// sync brings the index up to date for a query of dir, and joins the trees
// below it. It reports whether the mount table changed.
func (s *session) sync(dir string, below []string) (mountsChanged bool) {
	if s.separate(below) {
		s.lock() // Without the join, the totals would leave a drive out.
	} else if !s.tryLock() {
		return false
	}
	defer s.unlock()
	if s.updateMounts() {
		return true
	}
	s.applyEvents()
	s.join(below)
	if r := s.treeAt(dir); r != nil {
		if d, _, _ := r.tree.Lookup(dir); d != nil && d.Unwatched {
			s.relist(r, d, dir)
		}
	}
	return false
}

// applyEvents moves the watcher's changes into the trees. The caller holds the
// writer token.
func (s *session) applyEvents() {
	if s.watcher == nil {
		return
	}
	c := s.watcher.Take()
	s.late.Store(c.Late)
	if c.Lost {
		s.lostEvents()
	}
	s.applyChanges(c.Dirs)
}

func (s *session) lostEvents() {
	if s.stale.Swap(true) {
		return
	}
	log.Print("change events were lost; scan again")
	s.requestRescan()
}

func (s *session) applyChanges(changes map[watchDir]map[string]bool) {
	for _, d := range s.collect(changes) {
		if s.ctx.Err() != nil {
			return
		}
		s.applyPath(d)
	}
}

// collect turns marks into paths. Parents come first, because the scan of a
// new parent covers its children.
func (s *session) collect(changes map[watchDir]map[string]bool) []dirty {
	list := make([]dirty, 0, len(changes))
	for dir, names := range changes {
		path := dir.Path
		if dir.Mark != "" {
			d := s.marks[dir.Mark]
			if d == nil {
				s.hold(dir, names)
				continue
			}
			path = d.Path()
		} else if s.scanCovers(path) {
			s.hold(dir, names)
			continue
		}
		list = append(list, dirty{path, names})
	}
	slices.SortFunc(list, func(a, b dirty) int { return cmp.Compare(a.path, b.path) })
	return list
}

// scanCovers reports whether a running first scan owns path.
func (s *session) scanCovers(path string) bool {
	for root := range s.scans {
		if !fstree.IsWithin(path, root) {
			continue
		}
		if r := s.treeAt(path); r == nil || len(r.tree.Root.Name) < len(root) {
			return true
		}
	}
	return false
}

// hold keeps a change that belongs to a tree under construction. Without a
// running scan, nobody indexes the directory.
func (s *session) hold(dir watchDir, names map[string]bool) {
	if len(s.scans) == 0 {
		return
	}
	have := s.held[dir]
	if have == nil {
		have = map[string]bool{}
		s.held[dir] = have
	}
	for n, entry := range names {
		if _, ok := have[n]; !ok {
			s.heldNames++
		}
		have[n] = have[n] || entry
	}
	if s.heldNames > maxHeld {
		s.held, s.heldNames = map[watchDir]map[string]bool{}, 0
		s.lostEvents()
	}
}
