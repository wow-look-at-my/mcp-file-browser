// query.go holds Row.

package tree

import (
	"cmp"
	"container/heap"
	"github.com/wow-look-at-my/go-containers/set"
	"path/filepath"
	"slices"
	"strings"
)

// Row is one entry of an answer.
type Row struct {
	Path       string
	IsDir      bool
	Unreadable bool
	Totals     Totals
}

// Order names the value that rows are sorted by, largest first.
type Order string

const (
	ByDisk     Order = "disk"
	ByApparent Order = "apparent"
	ByFiles    Order = "files"
)

func (o Order) value(t Totals) int64 {
	switch o {
	case ByApparent:
		return t.Size
	case ByFiles:
		return t.Files
	}
	return t.Blocks
}

func fileRow(dir string, f *File) Row {
	blocks, size := f.Usage()
	return Row{Path: filepath.Join(dir, f.Name), Totals: Totals{Files: 1, Blocks: blocks, Size: size}}
}

func dirRow(path string, d *Dir) Row {
	return Row{Path: path, IsDir: true, Unreadable: d.Unreadable, Totals: d.Total}
}

// compareRows puts the largest row first. Equal rows go in path order.
func compareRows(o Order) func(a, b Row) int {
	return func(a, b Row) int {
		return cmp.Or(cmp.Compare(o.value(b.Totals), o.value(a.Totals)), strings.Compare(a.Path, b.Path))
	}
}

// Children returns the entries directly in d, largest first.
func (d *Dir) Children(o Order) []Row {
	path := d.Path()
	rows := make([]Row, 0, len(d.Dirs)+len(d.Files))
	for _, c := range d.Dirs {
		rows = append(rows, dirRow(filepath.Join(path, c.Name), c))
	}
	for i := range d.Files {
		rows = append(rows, fileRow(path, &d.Files[i]))
	}
	slices.SortFunc(rows, compareRows(o))
	return rows
}

// Filter selects entries for Find.
type Filter struct {
	Pattern string // a filepath.Match pattern on the base name; empty matches all
	Files   bool
	Dirs    bool
	MinDisk int64
	Limit   int
	Order   Order
}

// Found is the answer of Find. Matched is the sum over every match, not over
// Rows alone.
type Found struct {
	Rows    []Row
	Matches int64
	Matched Totals
}

// rowHeap keeps the smallest row on top.
type rowHeap struct {
	rows  []Row
	order Order
}

func (h *rowHeap) Len() int           { return len(h.rows) }
func (h *rowHeap) Less(i, j int) bool { return compareRows(h.order)(h.rows[i], h.rows[j]) > 0 }
func (h *rowHeap) Swap(i, j int)      { h.rows[i], h.rows[j] = h.rows[j], h.rows[i] }
func (h *rowHeap) Push(x any)         { h.rows = append(h.rows, x.(Row)) }
func (h *rowHeap) Pop() any {
	last := h.rows[len(h.rows)-1]
	h.rows = h.rows[:len(h.rows)-1]
	return last
}

type finder struct {
	Filter
	best  rowHeap
	found Found
	seen  map[*link]bool
}

// Find returns the largest entries below d that pass the filter.
func (d *Dir) Find(f Filter) (Found, error) {
	if _, err := filepath.Match(f.Pattern, ""); err != nil {
		return Found{}, err
	}
	s := &finder{Filter: f, best: rowHeap{order: f.Order}, seen: map[*link]bool{}}
	s.scan(d, d.Path(), false)
	slices.SortFunc(s.best.rows, compareRows(f.Order))
	s.found.Rows = s.best.rows
	return s.found, nil
}

func (s *finder) matches(name string, blocks int64) bool {
	if blocks < s.MinDisk {
		return false
	}
	if s.Pattern == "" {
		return true
	}
	ok, _ := filepath.Match(s.Pattern, name)
	return ok
}

// wanted reports whether a row with this value belongs in the answer. It
// spares the caller a path join for the many rows that do not.
func (s *finder) wanted(value int64) bool {
	return len(s.best.rows) < s.Limit || s.Limit > 0 && value >= s.Order.value(s.best.rows[0].Totals)
}

func (s *finder) keep(r Row) {
	heap.Push(&s.best, r)
	if len(s.best.rows) > s.Limit {
		heap.Pop(&s.best)
	}
}

func (s *finder) scan(d *Dir, path string, inside bool) {
	if s.Files {
		for i := range d.Files {
			s.file(&d.Files[i], path)
		}
	}
	for _, c := range d.Dirs {
		if c.Total.Blocks < s.MinDisk {
			continue
		}
		full := filepath.Join(path, c.Name)
		hit := s.Dirs && s.matches(c.Name, c.Total.Blocks)
		if hit {
			s.found.Matches++
			if !inside && !s.Files {
				s.found.Matched.add(c.Total)
			}
			if s.wanted(s.Order.value(c.Total)) {
				s.keep(dirRow(full, c))
			}
		}
		s.scan(c, full, inside || hit)
	}
}

func (s *finder) file(f *File, dir string) {
	blocks, size := f.Usage()
	if !s.matches(f.Name, blocks) {
		return
	}
	s.found.Matches++
	t := Totals{Files: 1, Blocks: blocks, Size: size}
	if s.wanted(s.Order.value(t)) {
		s.keep(fileRow(dir, f))
	}
	if f.link != nil && s.seen[f.link] {
		t.Blocks, t.Size = 0, 0
	}
	if f.link != nil {
		s.seen[f.link] = true
	}
	s.found.Matched.add(t)
}

// Extensions returns the usage below d for each file name extension.
func (d *Dir) Extensions(o Order) []Row {
	sums := map[string]*Totals{}
	seen := set.New[*link]()
	d.Walk(func(d *Dir) bool {
		for i := range d.Files {
			f := &d.Files[i]
			ext := extension(f.Name)
			t := sums[ext]
			if t == nil {
				t = &Totals{}
				sums[strings.Clone(ext)] = t
			}
			t.Files++
			if f.link != nil && seen.Contains(f.link) {
				continue
			}
			if f.link != nil {
				seen.Add(f.link)
			}
			blocks, size := f.Usage()
			t.Blocks += blocks
			t.Size += size
		}
		return true
	})
	rows := make([]Row, 0, len(sums))
	for ext, t := range sums {
		rows = append(rows, Row{Path: ext, Totals: *t})
	}
	slices.SortFunc(rows, compareRows(o))
	return rows
}

// NoExtension is the group of names that have no extension.
const NoExtension = "(none)"

func extension(name string) string {
	// A leading dot marks a hidden file, not an extension.
	i := strings.LastIndexByte(name, '.')
	if i <= 0 || i == len(name)-1 {
		return NoExtension
	}
	return name[i:]
}
