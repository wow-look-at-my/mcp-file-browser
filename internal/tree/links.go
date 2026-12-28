// links.go holds multiName.

package tree

import (
	"slices"

	"github.com/wow-look-at-my/go-containers/set"
)

// multiName is one name of an inode with several names.
type multiName struct {
	key          Key
	dir          *Dir
	blocks, size int64
}

func multiNamesIn(d *Dir, out []multiName) []multiName {
	for f := range d.Files {
		if f.Multi {
			out = append(out, multiName{Key{d.Dev, f.Ino}, d, f.Blocks, f.Size})
		}
	}
	return out
}

func multiNames(root *Dir) []multiName {
	var out []multiName
	root.Walk(func(d *Dir) bool {
		out = multiNamesIn(d, out)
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
		// The last lstat of the inode counts for all of its names.
		last := group[len(group)-1]
		l := t.links[key]
		if l == nil {
			l = &link{blocks: last.blocks, size: last.size}
			t.links[key] = l
		}
		if l.blocks != last.blocks || l.size != last.size {
			t.spread(Totals{Blocks: last.blocks - l.blocks, Size: last.size - l.size}, nil, l.dirs)
			l.blocks, l.size = last.blocks, last.size
			for _, d := range l.dirs {
				d.files.resize(key.Ino, l.blocks, l.size)
			}
		}
		dirs := make([]*Dir, len(group))
		for i, n := range group {
			dirs[i] = n.dir
			if n.blocks != l.blocks || n.size != l.size {
				n.dir.files.resize(key.Ino, l.blocks, l.size)
			}
		}
		t.spread(Totals{Blocks: l.blocks, Size: l.size}, l.dirs, dirs)
		l.dirs = append(l.dirs, dirs...)
	}
}

func (t *Tree) unlinkAll(names []multiName) {
	for key, group := range byKey(names) {
		l := t.links[key]
		gone := make(map[*Dir]int, len(group))
		dirs := make([]*Dir, len(group))
		for i, n := range group {
			gone[n.dir]++
			dirs[i] = n.dir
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
		for i := range d.files.records {
			r := &d.files.records[i]
			if key := (Key{d.Dev, r.ino}); r.blocks >= 0 && unknown.Contains(key) {
				found = append(found, multiName{key, d, r.blocks, r.size})
				bubble(d, Totals{Blocks: -r.blocks, Size: -r.size})
				r.blocks = ^r.blocks
			}
		}
		return true
	})
	t.linkAll(found)
}
