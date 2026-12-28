// status.go holds Info.

package engine

import (
	"slices"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

// Info says how current an answer is.
type Info struct {
	ScannedAt time.Time
	// Lost is true when changes are missing until the running scan ends.
	Lost bool
	// Late is true when the newest changes can still be missing.
	Late bool
}

func (s *session) info(r *rooted) Info {
	return Info{
		ScannedAt:    r.scannedAt,
		Lost:         s.stale.Load(),
		Late:         s.late.Load(),
	}
}

// Indexed describes one tree in memory.
type Indexed struct {
	Root       string
	Joined     []string // drives that are mounted below Root and part of it
	Total      tree.Totals
	ScannedAt  time.Time
	Took       time.Duration
	Unreadable int64
}

// Status is the state of the whole index.
type Status struct {
	TTL        time.Duration
	Rescanning bool
	Trees      []Indexed
	Running    []*IndexingError
	Unread     []string // disks that no question needed so far
	Separate   []string // usable mounts that never count into the totals of a disk
}

// Status describes what is in memory. It reads nothing from the disk. The
// answer is false when there is no index.
func (e *Engine) Status() (Status, bool) {
	e.mu.Lock()
	s := e.session
	e.mu.Unlock()
	if s == nil {
		return Status{}, false
	}

	st := Status{TTL: s.opt.TTL, Rescanning: s.scanning.Load()}
	s.taskMu.Lock()
	started := set.New[string]()
	for root, t := range s.tasks {
		started.Add(root)
		if !t.ready() {
			st.Running = append(st.Running, indexing(root, []*task{t}))
		}
	}
	s.taskMu.Unlock()

	s.mu.RLock()
	defer s.mu.RUnlock()
	for root, r := range s.trees {
		d := r.tree.Root
		st.Trees = append(st.Trees, Indexed{
			Root: root, Joined: slices.Sorted(r.joined.All()), Total: d.Total, ScannedAt: r.scannedAt, Took: r.took,
			Unreadable: countDirs(d, func(d *tree.Dir) bool { return d.Unreadable }),
		})
	}
	enter, skip := s.table.Split(s.opt.Root)
	for i, m := range enter {
		path := m.Path
		if i == 0 && fstree.IsWithin(s.opt.Root, path) {
			path = s.opt.Root
		}
		if !started.Contains(path) {
			st.Unread = append(st.Unread, path)
		}
	}
	for _, m := range skip {
		if m.Usable() && !started.Contains(m.Path) {
			st.Separate = append(st.Separate, m.Path+" ("+m.Type+")")
		}
	}
	slices.SortFunc(st.Trees, func(a, b Indexed) int { return strings.Compare(a.Root, b.Root) })
	slices.SortFunc(st.Running, func(a, b *IndexingError) int { return strings.Compare(a.Path, b.Path) })
	return st, true
}

// busy reports whether any scan runs.
func (s *session) busy() bool { return s.scanning.Load() || s.running.Load() > 0 }
