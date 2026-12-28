// Package tree holds a directory tree in memory with a running total on every
// directory. Totals follow du: each inode counts one time per directory.
package tree

import (
	"github.com/wow-look-at-my/go-containers/set"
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

// File is one name that is not a directory.
type File struct {
	Name   string
	Blocks int64
	Size   int64
	Ino    uint64
	Multi  bool // the inode has several names
	link   *link
}

// Usage returns the allocated and apparent bytes of the inode.
func (f *File) Usage() (blocks, size int64) {
	if f.link != nil {
		return f.link.blocks, f.link.size
	}
	return f.Blocks, f.Size
}

func (f *File) totals() Totals {
	if f.Multi {
		return Totals{Files: 1}
	}
	return Totals{Files: 1, Blocks: f.Blocks, Size: f.Size}
}

// Dir is one directory. Dirs and Files are sorted by name.
type Dir struct {
	Name       string // the full path for a root
	Parent     *Dir
	Dirs       []*Dir
	Files      []File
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

func compareFile(f File, name string) int { return strings.Compare(f.Name, name) }

// Child returns the subdirectory with the given name, or nil.
func (d *Dir) Child(name string) *Dir {
	i, ok := slices.BinarySearchFunc(d.Dirs, name, compareDir)
	if !ok {
		return nil
	}
	return d.Dirs[i]
}

// File returns the file with the given name, or nil.
func (d *Dir) File(name string) *File {
	i, ok := slices.BinarySearchFunc(d.Files, name, compareFile)
	if !ok {
		return nil
	}
	return &d.Files[i]
}

// SortEntries puts Dirs and Files in name order, which every lookup needs.
func (d *Dir) SortEntries() {
	slices.SortFunc(d.Dirs, func(a, b *Dir) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(d.Files, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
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
	for i := range d.Files {
		d.Total.add(d.Files[i].totals())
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

// multiName is one name of an inode with several names.
type multiName struct {
	key  Key
	file *File
	dir  *Dir
}

func multiNames(root *Dir) []multiName {
	var out []multiName
	root.Walk(func(d *Dir) bool {
		for i := range d.Files {
			if f := &d.Files[i]; f.Multi {
				out = append(out, multiName{Key{d.Dev, f.Ino}, f, d})
			}
		}
		return true
	})
	return out
}

func byKey(names []multiName) map[Key][]multiName {
	groups := map[Key][]multiName{}
	for _, n := range names {
		groups[n.key] = append(groups[n.key], n)
	}
	return groups
}

// spread adds delta to every ancestor of dirs, one time each. An ancestor that
// also holds a name in kept gets nothing.
func (t *Tree) spread(delta Totals, kept, dirs []*Dir) {
	t.stamp++
	for _, k := range kept {
		for a := k; a != nil && a.stamp != t.stamp; a = a.Parent {
			a.stamp = t.stamp
		}
	}
	for _, d := range dirs {
		for a := d; a != nil && a.stamp != t.stamp; a = a.Parent {
			a.stamp = t.stamp
			a.Total.add(delta)
		}
	}
}

func (t *Tree) linkAll(names []multiName) {
	for key, group := range byKey(names) {
		f := group[0].file
		l := t.links[key]
		if l == nil {
			l = &link{blocks: f.Blocks, size: f.Size}
			t.links[key] = l
		}
		if l.blocks != f.Blocks || l.size != f.Size {
			t.spread(Totals{Blocks: f.Blocks - l.blocks, Size: f.Size - l.size}, nil, l.dirs)
			l.blocks, l.size = f.Blocks, f.Size
		}
		dirs := make([]*Dir, len(group))
		for i, n := range group {
			n.file.link = l
			dirs[i] = n.dir
		}
		t.spread(Totals{Blocks: l.blocks, Size: l.size}, l.dirs, dirs)
		l.dirs = append(l.dirs, dirs...)
	}
}

func (t *Tree) unlinkAll(names []multiName) {
	for key, group := range byKey(names) {
		l := group[0].file.link
		gone := make(map[*Dir]int, len(group))
		dirs := make([]*Dir, len(group))
		for i, n := range group {
			gone[n.dir]++
			dirs[i] = n.dir
			n.file.link = nil
		}
		l.dirs = slices.DeleteFunc(l.dirs, func(d *Dir) bool {
			gone[d]--
			return gone[d] >= 0
		})
		t.spread(Totals{Blocks: -l.blocks, Size: -l.size}, l.dirs, dirs)
		if len(l.dirs) == 0 {
			delete(t.links, key)
		}
	}
}

// adopt finds names that were stored while their inode had one name. The
// kernel reports a new hard link under the new name only.
func (t *Tree) adopt(names []multiName) {
	unknown := set.New[Key]()
	for _, n := range names {
		if t.links[n.key] == nil {
			unknown.Add(n.key)
		}
	}
	if unknown.Len() == 0 {
		return
	}
	var found []multiName
	t.Root.Walk(func(d *Dir) bool {
		for i := range d.Files {
			f := &d.Files[i]
			if key := (Key{d.Dev, f.Ino}); !f.Multi && unknown.Contains(key) {
				found = append(found, multiName{key, f, d})
			}
		}
		return true
	})
	for _, n := range found {
		bubble(n.dir, Totals{Blocks: -n.file.Blocks, Size: -n.file.Size})
		n.file.Multi = true
	}
	t.linkAll(found)
}

// Update is a set of changes to the entries of one directory.
type Update struct {
	Files        []File   // new or changed files
	Dirs         []*Dir   // detached directories to put in place
	Gone         []string // names that no longer exist
	Blocks, Size int64    // the directory's own bytes
}

func (u *Update) names() map[string]bool {
	touched := make(map[string]bool, len(u.Files)+len(u.Dirs)+len(u.Gone))
	for i := range u.Files {
		touched[u.Files[i].Name] = true
	}
	for _, c := range u.Dirs {
		touched[c.Name] = true
	}
	for _, n := range u.Gone {
		touched[n] = true
	}
	return touched
}

// Apply changes the entries of d and returns the directories it detached.
func (t *Tree) Apply(d *Dir, u Update) []*Dir {
	fresh := &Dir{Dev: d.Dev, Files: u.Files, Dirs: u.Dirs}
	fresh.SortEntries()
	t.adopt(multiNames(fresh))

	touched := u.names()
	delta := Totals{Blocks: u.Blocks - d.Blocks, Size: u.Size - d.Size}
	d.Blocks, d.Size = u.Blocks, u.Size

	detached, inPlace := t.takeOut(d, touched, fresh, &delta)
	for i := range fresh.Files {
		delta.add(fresh.Files[i].totals())
	}
	for _, c := range fresh.Dirs {
		c.sum()
		c.Parent = d
		delta.add(c.Total)
		delta.Dirs++
	}
	bubble(d, delta)

	if inPlace {
		for _, f := range fresh.Files {
			*d.File(f.Name) = f
		}
	} else {
		d.merge(touched, fresh)
	}

	var linked []multiName
	for i := range fresh.Files {
		if f := d.File(fresh.Files[i].Name); f.Multi {
			linked = append(linked, multiName{Key{d.Dev, f.Ino}, f, d})
		}
	}
	for _, c := range fresh.Dirs {
		linked = append(linked, multiNames(c)...)
	}
	t.linkAll(linked)
	return detached
}

// takeOut subtracts the touched entries of d. It reports inPlace when fresh
// holds the same file names and no directory is involved.
func (t *Tree) takeOut(d *Dir, touched map[string]bool, fresh *Dir, delta *Totals) (detached []*Dir, inPlace bool) {
	var dropped []multiName
	inPlace = true
	for n := range touched {
		if c := d.Child(n); c != nil {
			detached = append(detached, c)
			dropped = append(dropped, multiNames(c)...)
		}
		f := d.File(n)
		if f == nil || fresh.File(n) == nil {
			inPlace = false
		}
		if f == nil {
			continue
		}
		delta.add(f.totals().negated())
		if f.Multi {
			dropped = append(dropped, multiName{Key{d.Dev, f.Ino}, f, d})
		}
	}
	t.unlinkAll(dropped)
	for _, c := range detached {
		delta.add(c.Total.negated())
		delta.Dirs--
	}
	return detached, inPlace
}

// merge takes the touched names out of d and puts the entries of fresh in.
func (d *Dir) merge(touched map[string]bool, fresh *Dir) {
	files := make([]File, 0, len(d.Files)+len(fresh.Files))
	next := fresh.Files
	for _, f := range d.Files {
		if touched[f.Name] {
			continue
		}
		for len(next) > 0 && next[0].Name < f.Name {
			files = append(files, next[0])
			next = next[1:]
		}
		files = append(files, f)
	}
	d.Files = append(files, next...)

	d.Dirs = slices.DeleteFunc(d.Dirs, func(c *Dir) bool { return touched[c.Name] })
	if len(fresh.Dirs) == 0 {
		return
	}
	d.Dirs = append(d.Dirs, fresh.Dirs...)
	slices.SortFunc(d.Dirs, func(a, b *Dir) int { return strings.Compare(a.Name, b.Name) })
}
