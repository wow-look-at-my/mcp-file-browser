// files.go holds File.

package tree

import (
	"slices"
	"strings"
)

// File is one name that is not a directory.
type File struct {
	Name   string
	Blocks int64
	Size   int64
	Ino    uint64
	Multi  bool // the inode has several names
}

func (f *File) totals() Totals {
	if f.Multi {
		return Totals{Files: 1}
	}
	return Totals{Files: 1, Blocks: f.Blocks, Size: f.Size}
}

// record is a stored File. It holds no pointer, so the garbage collector never
// looks at the files, and a drive can hold many millions of them.
type record struct {
	size   int64
	blocks int64 // the bitwise complement when the inode has several names
	ino    uint64
	start  uint32 // the name, in fileList.names
	length uint32
}

// fileList holds the files of one directory in name order.
type fileList struct {
	names   string
	records []record
}

// newFileList stores files, which must be in name order.
func newFileList(files []File) fileList {
	if len(files) == 0 {
		return fileList{}
	}
	size := 0
	for i := range files {
		size += len(files[i].Name)
	}
	var names strings.Builder
	names.Grow(size)
	records := make([]record, len(files))
	for i := range files {
		f := &files[i]
		records[i] = record{start: uint32(names.Len()), length: uint32(len(f.Name))}
		records[i].put(f)
		names.WriteString(f.Name)
	}
	return fileList{names: names.String(), records: records}
}

func (r *record) put(f *File) {
	r.size, r.blocks, r.ino = f.Size, f.Blocks, f.Ino
	if f.Multi {
		r.blocks = ^f.Blocks
	}
}

func (l *fileList) len() int { return len(l.records) }

func (l *fileList) name(r *record) string { return l.names[r.start : r.start+r.length] }

func (l *fileList) at(i int) File {
	r := &l.records[i]
	f := File{Name: l.name(r), Blocks: r.blocks, Size: r.size, Ino: r.ino}
	if r.blocks < 0 {
		f.Blocks, f.Multi = ^r.blocks, true
	}
	return f
}

func (l *fileList) find(name string) (int, bool) {
	return slices.BinarySearchFunc(l.records, name, func(r record, name string) int { return strings.Compare(l.name(&r), name) })
}

// resize gives every name of a linked inode in the list the same bytes.
func (l *fileList) resize(ino uint64, blocks, size int64) {
	for i := range l.records {
		if r := &l.records[i]; r.ino == ino && r.blocks < 0 {
			r.blocks, r.size = ^blocks, size
		}
	}
}

// SetFiles replaces the files of a detached directory. It sorts files.
func (d *Dir) SetFiles(files []File) {
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	d.files = newFileList(files)
}

// SetDirs replaces the subdirectories of a detached directory. It sorts dirs.
func (d *Dir) SetDirs(dirs []*Dir) {
	slices.SortFunc(dirs, func(a, b *Dir) int { return strings.Compare(a.Name, b.Name) })
	d.Dirs = dirs
}

// Files calls yield for each file, in name order.
func (d *Dir) Files(yield func(File) bool) {
	for i := range d.files.records {
		if !yield(d.files.at(i)) {
			return
		}
	}
}

// File returns the file with the given name, or nil.
func (d *Dir) File(name string) *File {
	i, ok := d.files.find(name)
	if !ok {
		return nil
	}
	f := d.files.at(i)
	return &f
}
