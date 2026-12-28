// scan.go holds blockUnit.

package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"time"

	"golang.org/x/sys/unix"

	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

// blockUnit is the unit of st_blocks, whatever the filesystem block size is.
const blockUnit = 512

// builder is the sink of a walk. It builds a detached tree.
type builder struct {
	s *session
	// open holds the directories that the walk has not delivered yet.
	open map[string]*tree.Dir
}

// AddDir runs before the walk reads any of the subdirectories in entries. So a
// mark that is set here sees every change that the walk itself misses.
func (b *builder) AddDir(path string, entries []fstree.Entry) {
	d := b.open[path]
	delete(b.open, path)
	files := 0
	for i := range entries {
		if !entries[i].IsDir {
			files++
		}
	}
	d.Files = make([]tree.File, 0, files)
	d.Dirs = make([]*tree.Dir, 0, len(entries)-files)
	for i := range entries {
		e := &entries[i]
		if !e.IsDir {
			d.Files = append(d.Files, tree.File{
				Name: e.Name, Blocks: int64(e.Stat.Blocks), Size: e.Stat.Size, Ino: e.Stat.Ino, Multi: e.Stat.Nlink > 1,
			})
			continue
		}
		c := &tree.Dir{Name: e.Name, Blocks: int64(e.Stat.Blocks), Size: e.Stat.Size, Dev: e.Stat.Dev, Ino: e.Stat.Ino}
		b.s.mark(c, e.Full)
		b.open[e.Full] = c
		d.Dirs = append(d.Dirs, c)
	}
	d.SortEntries()
}

// mark puts a watch on a directory, or records that it has none.
func (s *session) mark(d *tree.Dir, path string) {
	if s.watcher == nil {
		d.Unwatched = true
		return
	}
	mark, err := s.watcher.MarkDir(path, d.Dev)
	d.Mark, d.Unwatched = mark, err != nil
	if mark != "" {
		s.marks[mark] = d
	}
}

// unmark forgets the marks of a detached subtree. The kernel drops its own
// side when the directory is deleted.
func (s *session) unmark(root *tree.Dir) {
	root.Walk(func(d *tree.Dir) bool {
		if d.Mark != "" && s.marks[d.Mark] == d {
			delete(s.marks, d.Mark)
		}
		return true
	})
}

func dirFromStat(name string, st *unix.Stat_t) *tree.Dir {
	return &tree.Dir{Name: name, Blocks: int64(st.Blocks) * blockUnit, Size: st.Size, Dev: uint64(st.Dev), Ino: st.Ino}
}

// scan reads the directory at path and everything below it. The caller holds
// the writer token. root names the tree that the result goes into.
func (s *session) scan(root, path, name string) (*tree.Dir, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, fmt.Errorf("%s is not a directory", path)
	}
	top := dirFromStat(name, &st)
	s.mark(top, path)
	b := &builder{s: s, open: map[string]*tree.Dir{path: top}}

	base := s.entries.Load()
	_, err := fstree.Walk(s.ctx, b, []string{path}, fstree.Options{
		Excludes:     s.opt.Excludes,
		FullLiterals: s.skipped(root),
		Workers:      s.opt.Workers,
		Stat:         true,
		Progress:     func(n int, _ bool) { s.entries.Store(base + int64(n)) },
	})
	if err != nil {
		return nil, err
	}
	// What the walk did not deliver is empty or unreadable.
	for path, d := range b.open {
		f, err := os.Open(path)
		if err == nil {
			f.Close()
		}
		if errors.Is(err, fs.ErrPermission) {
			// Another scan would find nothing new here.
			d.Unreadable, d.Unwatched = true, false
		}
	}
	return top, nil
}

// skipped lists the mount points that the tree at root leaves out.
func (s *session) skipped(root string) []string {
	if paths, ok := s.skips[root]; ok {
		return paths
	}
	_, skip := s.table.Split(root)
	paths := make([]string, len(skip))
	for i, m := range skip {
		paths[i] = m.Path
	}
	s.skips[root] = paths
	return paths
}

func (s *session) scanRoot(root string) (*rooted, error) {
	s.scanning.Store(true)
	defer s.scanning.Store(false)
	s.entries.Store(0)
	start := time.Now()
	d, err := s.scan(root, root, root)
	if err != nil {
		return nil, err
	}
	return &rooted{tree: tree.New(d), scannedAt: start, took: time.Since(start)}, nil
}

// markMounts watches each filesystem under root as a whole where that works.
// The other filesystems get a mark on each directory during the scan.
func (s *session) markMounts(root string) {
	enter, _ := s.table.Split(root)
	for i, m := range enter {
		if i == 0 {
			m.Path = root
		}
		s.markMount(m.Path)
	}
}

func (s *session) markMount(path string) {
	if s.watcher == nil || s.opt.PerDirectory {
		return
	}
	if err := s.watcher.MarkFilesystem(path); err != nil && !errors.Is(err, unix.EPERM) {
		log.Printf("watch each directory instead: %v", err)
	}
}
