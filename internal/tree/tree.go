// Package tree holds a directory tree in memory with a running total on every
// directory. Totals follow du: each inode counts one time per directory.
package tree

import (
	"path/filepath"
	"slices"
	"strings"
)

// Totals is the sum over everything below a directory, the directory included.
type Totals struct {
	Blocks int64 // allocated bytes
	Size   int64 // apparent bytes
	Files  int64 // names that are not directories
	Dirs   int64 // directories, without the directory itself
}

func (t *Totals) add(o Totals) {
	t.Blocks += o.Blocks
	t.Size += o.Size
	t.Files += o.Files
	t.Dirs += o.Dirs
}

func (t Totals) negated() Totals {
	return Totals{Blocks: -t.Blocks, Size: -t.Size, Files: -t.Files, Dirs: -t.Dirs}
}

// Key identifies one inode.
type Key struct {
	Dev, Ino uint64
}

// link is an inode with several names. Its bytes count once in each directory
// that holds at least one of the names.
type link struct {
	blocks, size int64
	dirs         []*Dir // one element per name
}

// Dir is one directory. Dirs is sorted by name.
type Dir struct {
	Name       string // the full path for a root
	Parent     *Dir
	Dirs       []*Dir
	files      fileList
	Blocks     int64 // the directory's own allocated bytes
	Size       int64 // the directory's own apparent bytes
	Dev, Ino   uint64
	Total      Totals
	Unreadable bool
	Unwatched  bool   // no watcher reports changes in the directory
	Mark       string // the watcher's name for a directory it marked by itself
	stamp      uint32
}

// Path returns the absolute path.
func (d *Dir) Path() string {
	if d.Parent == nil {
		return d.Name
	}
	var parts []string
	for a := d; a != nil; a = a.Parent {
		parts = append(parts, a.Name)
	}
	slices.Reverse(parts)
	return filepath.Join(parts...)
}

func compareDir(d *Dir, name string) int { return strings.Compare(d.Name, name) }

// Child returns the subdirectory with the given name, or nil.
func (d *Dir) Child(name string) *Dir {
	i, ok := slices.BinarySearchFunc(d.Dirs, name, compareDir)
	if !ok {
		return nil
	}
	return d.Dirs[i]
}



// Walk calls fn for d and every directory below it. A false answer skips the
// directories below that one.
func (d *Dir) Walk(fn func(*Dir) bool) {
	if !fn(d) {
		return
	}
	for _, c := range d.Dirs {
		c.Walk(fn)
	}
}

// Tree is one indexed root. It does no locking of its own.
type Tree struct {
	Root  *Dir
	links map[Key]*link
	stamp uint32
}

// New takes a detached directory as the root of a tree.
func New(root *Dir) *Tree {
	t := &Tree{Root: root, links: map[Key]*link{}}
	root.sum()
	t.linkAll(multiNames(root))
	return t
}

// Lookup returns the directory at path. When path is not a known directory it
// returns nil, the deepest known ancestor, and the name missing below that.
func (t *Tree) Lookup(path string) (found, ancestor *Dir, missing string) {
	d := t.Root
	for name := range strings.SplitSeq(strings.TrimPrefix(path, t.Root.Name), string(filepath.Separator)) {
		if name == "" {
			continue
		}
		c := d.Child(name)
		if c == nil {
			return nil, d, name
		}
		d = c
	}
	return d, nil, ""
}

// sum fills Total below d. linkAll adds the bytes of an inode with several names.
func (d *Dir) sum() {
	d.Total = Totals{Blocks: d.Blocks, Size: d.Size}
	for f := range d.Files {
		d.Total.add(f.totals())
	}
	for _, c := range d.Dirs {
		c.Parent = d
		c.sum()
		d.Total.add(c.Total)
		d.Total.Dirs++
	}
}

func bubble(d *Dir, delta Totals) {
	for a := d; a != nil; a = a.Parent {
		a.Total.add(delta)
	}
}

