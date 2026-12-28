// info.go holds Info.

package engine

import (
	"time"

	"github.com/wow-look-at-my/mcp-file-browser/internal/mounts"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

// Info describes the index behind an answer.
type Info struct {
	Root      string
	ScannedAt time.Time
	ScanTook  time.Duration
	TTL       time.Duration
	// WatchError says why no directory is watched. It is nil when a watcher runs.
	WatchError error
	// LimitReached is true when the user has too few fanotify marks.
	LimitReached bool
	// Lost is true when changes are missing until the running scan ends.
	Lost bool
	// Late is true when the newest changes can still be missing.
	Late bool
	// Scanning is true while a new scan replaces the one behind this answer.
	Scanning bool
	Skipped  []mounts.Mount

	tree *tree.Tree
}

func (s *session) info(r *rooted) Info {
	root := r.tree.Root.Name
	_, skip := s.table.Split(root)
	return Info{
		Root:         root,
		ScannedAt:    r.scannedAt,
		ScanTook:     r.took,
		TTL:          s.opt.TTL,
		WatchError:   s.watchErr,
		LimitReached: s.watcher != nil && s.watcher.LimitReached(),
		Lost:         s.stale.Load(),
		Late:         s.late.Load(),
		Scanning:     s.scanning.Load(),
		Skipped:      skip,
		tree:         r.tree,
	}
}

// Count returns how many indexed directories have no watcher and how many the
// scan was not allowed to read. It visits every directory.
func (i Info) Count() (unwatched, unreadable int64) {
	unwatched = countDirs(i.tree.Root, func(d *tree.Dir) bool { return d.Unwatched })
	unreadable = countDirs(i.tree.Root, func(d *tree.Dir) bool { return d.Unreadable })
	return unwatched, unreadable
}

// Total returns the sum over the whole tree.
func (i Info) Total() tree.Totals { return i.tree.Root.Total }

// WatchedAsWhole reports whether the root needs no mark on each directory.
func (i Info) WatchedAsWhole() bool {
	return !i.tree.Root.Unwatched && i.tree.Root.Mark == ""
}
