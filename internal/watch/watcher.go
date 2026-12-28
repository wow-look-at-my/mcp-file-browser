// Package watch reports which directory entries changed on a whole drive. Linux
// answers through fanotify, and macOS through FSEvents.
//
// An event only says that an entry is dirty. The kernel merges events and
// drops their order, so the reader must lstat the entry.
package watch

import (
	"errors"
	"runtime"
)

// ErrLimit means that the user has no fanotify marks left.
var ErrLimit = errors.New("the limit in /proc/sys/fs/fanotify/max_user_marks is reached")

// Changes is what happened since the last Take.
type Changes struct {
	// Dirs maps a directory to its dirty entry names. A true value means that the entry is a directory that came or went.
	Dirs map[Dir]map[string]bool
	// Lost is true when events are missing and only a new scan helps.
	Lost bool
	// Late is true when the newest events can still be on their way.
	Late bool
}

// Dir names a changed directory. Exactly one field is set.
type Dir struct {
	Path string
	Mark string
}

// Watcher collects changes. All methods are safe for concurrent use.
type Watcher interface {
	// Signal receives a value after new changes arrive.
	Signal() <-chan struct{}
	// Take returns every change that happened before the call.
	Take() Changes
	// MarkFilesystem watches the whole filesystem that holds path.
	MarkFilesystem(path string) error
	// MarkDir watches the entries of one directory. The mark is empty when the watcher covers the directory already.
	MarkDir(path string, dev uint64) (mark string, err error)
	// LimitReached reports whether a mark failed for lack of quota.
	LimitReached() bool
	Close()
}

// Open starts a watcher for the tree at root.
func Open(root string) (Watcher, error) {
	switch runtime.GOOS {
	case "darwin":
		return openFSEvents(root)
	case "linux":
		return openFanotify()
	}
	return nil, errors.New("no watcher for " + runtime.GOOS)
}
