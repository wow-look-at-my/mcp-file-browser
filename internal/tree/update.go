// update.go holds Update.

package tree

import (
	"slices"
	"strings"
)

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
	fresh := &Dir{Dev: d.Dev}
	fresh.SetFiles(u.Files)
	fresh.SetDirs(u.Dirs)
	t.adopt(multiNames(fresh))

	touched := u.names()
	delta := Totals{Blocks: u.Blocks - d.Blocks, Size: u.Size - d.Size}
	d.Blocks, d.Size = u.Blocks, u.Size

	detached, inPlace := t.takeOut(d, touched, fresh, &delta)
	for f := range fresh.Files {
		delta.add(f.totals())
	}
	for _, c := range fresh.Dirs {
		c.sum()
		c.Parent = d
		delta.add(c.Total)
		delta.Dirs++
	}
	bubble(d, delta)

	if inPlace {
		for f := range fresh.Files {
			i, _ := d.files.find(f.Name)
			d.files.records[i].put(&f)
		}
	} else {
		d.merge(touched, fresh)
	}

	var linked []multiName
	for _, n := range multiNamesIn(fresh, nil) {
		n.dir = d
		linked = append(linked, n)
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
			dropped = append(dropped, multiName{Key{d.Dev, f.Ino}, d, f.Blocks, f.Size})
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
	files := make([]File, 0, d.files.len()+fresh.files.len())
	next := 0
	for f := range d.Files {
		if touched[f.Name] {
			continue
		}
		for next < fresh.files.len() && fresh.files.at(next).Name < f.Name {
			files = append(files, fresh.files.at(next))
			next++
		}
		files = append(files, f)
	}
	for ; next < fresh.files.len(); next++ {
		files = append(files, fresh.files.at(next))
	}
	d.files = newFileList(files)

	d.Dirs = slices.DeleteFunc(d.Dirs, func(c *Dir) bool { return touched[c.Name] })
	if len(fresh.Dirs) == 0 {
		return
	}
	d.Dirs = append(d.Dirs, fresh.Dirs...)
	slices.SortFunc(d.Dirs, func(a, b *Dir) int { return strings.Compare(a.Name, b.Name) })
}
