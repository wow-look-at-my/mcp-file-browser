// tools.go holds UsageArgs.

package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wow-look-at-my/mcp-file-browser/internal/engine"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

const (
	defaultLimit = 25
	maxLimit     = 1000
	maxDepth     = 10
)

func limitOf(n int) (int, error) {
	if n < 0 || n > maxLimit {
		return 0, fmt.Errorf("limit must be from 1 to %d", maxLimit)
	}
	return cmp.Or(n, defaultLimit), nil
}

func orderOf(s string) (tree.Order, error) {
	switch o := tree.Order(s); o {
	case "":
		return tree.ByDisk, nil
	case tree.ByDisk, tree.ByApparent, tree.ByFiles:
		return o, nil
	}
	return "", fmt.Errorf("sort must be %q, %q or %q", tree.ByDisk, tree.ByApparent, tree.ByFiles)
}

// UsageArgs is the input of disk_usage.
type UsageArgs struct {
	Path    string `json:"path,omitempty" jsonschema:"absolute path of a directory or a file; the default is the whole drive"`
	Depth   int    `json:"depth,omitempty" jsonschema:"how many levels to show; the default is 1"`
	Limit   int    `json:"limit,omitempty" jsonschema:"the most entries to show in each directory; the default is 25"`
	MinSize string `json:"min_size,omitempty" jsonschema:"hide entries that use less disk space, such as 100M or 1.5G"`
	Sort    string `json:"sort,omitempty" jsonschema:"disk (allocated space, the default), apparent (file length) or files (file count)"`
}

type usage struct {
	b       strings.Builder
	limit   int
	minSize int64
	order   tree.Order
}

// DiskUsage answers like one screen of ncdu, or several with depth.
func (t *Tools) DiskUsage(ctx context.Context, in UsageArgs, progress func(int64)) (string, error) {
	u := &usage{}
	var err error
	if u.limit, err = limitOf(in.Limit); err != nil {
		return "", err
	}
	if u.order, err = orderOf(in.Sort); err != nil {
		return "", err
	}
	if u.minSize, err = parseSize(in.MinSize); err != nil {
		return "", err
	}
	if in.Depth < 0 || in.Depth > maxDepth {
		return "", fmt.Errorf("depth must be from 1 to %d", maxDepth)
	}
	err = t.Engine.Query(ctx, in.Path, progress, func(v engine.View) error {
		caveats(&u.b, v)
		if v.File != nil {
			blocks, size := v.File.Usage()
			fmt.Fprintf(&u.b, "%s: %s on disk, %s apparent\n", v.Path, humanSize(blocks), humanSize(size))
			return nil
		}
		fmt.Fprintf(&u.b, "%s: %s\n", v.Path, summary(v.Dir.Total))
		u.level(v.Dir, "", cmp.Or(in.Depth, 1))
		return nil
	})
	return u.b.String(), err
}

func (u *usage) level(d *tree.Dir, indent string, depth int) {
	rows := d.Children(u.order)
	whole := orderValue(u.order, d.Total)
	var rest tree.Totals
	shown, hidden := 0, 0
	for _, r := range rows {
		if shown == u.limit || r.Totals.Blocks < u.minSize {
			hidden++
			rest.Blocks += r.Totals.Blocks
			rest.Size += r.Totals.Size
			continue
		}
		shown++
		name := filepath.Base(r.Path)
		row(&u.b, r, indent+name, percent(orderValue(u.order, r.Totals), whole), u.order)
		if r.IsDir && depth > 1 {
			u.level(d.Child(name), indent+"  ", depth-1)
		}
	}
	if hidden > 0 {
		row(&u.b, tree.Row{Totals: rest}, fmt.Sprintf("%s... %d more entries", indent, hidden), "", u.order)
	}
}

// FindArgs is the input of find_largest.
type FindArgs struct {
	Path    string `json:"path,omitempty" jsonschema:"absolute path of the directory to search; the default is the whole drive"`
	Name    string `json:"name,omitempty" jsonschema:"glob pattern for the base name, such as *.log or node_modules"`
	Kind    string `json:"kind,omitempty" jsonschema:"file (the default) or dir"`
	MinSize string `json:"min_size,omitempty" jsonschema:"ignore entries that use less disk space, such as 100M or 1.5G"`
	Limit   int    `json:"limit,omitempty" jsonschema:"the most entries to show; the default is 25"`
	Sort    string `json:"sort,omitempty" jsonschema:"disk (allocated space, the default), apparent (file length) or files (file count)"`
}

// FindLargest answers with the largest matches at any depth.
func (t *Tools) FindLargest(ctx context.Context, in FindArgs, progress func(int64)) (string, error) {
	f := tree.Filter{Pattern: in.Name}
	var err error
	if f.Limit, err = limitOf(in.Limit); err != nil {
		return "", err
	}
	if f.Order, err = orderOf(in.Sort); err != nil {
		return "", err
	}
	if f.MinDisk, err = parseSize(in.MinSize); err != nil {
		return "", err
	}
	switch in.Kind {
	case "", "file":
		f.Files = true
	case "dir":
		f.Dirs = true
	default:
		return "", errors.New(`kind must be "file" or "dir"`)
	}
	var b strings.Builder
	err = t.Engine.Query(ctx, in.Path, progress, func(v engine.View) error {
		if v.File != nil {
			return fmt.Errorf("%s is not a directory", v.Path)
		}
		found, err := v.Dir.Find(f)
		if err != nil {
			return fmt.Errorf("name: %w", err)
		}
		caveats(&b, v)
		fmt.Fprintf(&b, "%d matches below %s use %s on disk\n", found.Matches, v.Path, humanSize(found.Matched.Blocks))
		for _, r := range found.Rows {
			row(&b, r, r.Path, modified(r.Path), f.Order)
		}
		return nil
	})
	return b.String(), err
}

// modified reads the date from the disk. The index does not hold it, and an
// answer has few rows.
func modified(path string) string {
	st, err := os.Lstat(path)
	if err != nil {
		return "-"
	}
	return st.ModTime().Format(time.DateOnly)
}

// ExtensionArgs is the input of usage_by_extension.
type ExtensionArgs struct {
	Path  string `json:"path,omitempty" jsonschema:"absolute path of a directory; the default is the whole drive"`
	Limit int    `json:"limit,omitempty" jsonschema:"the most extensions to show; the default is 25"`
	Sort  string `json:"sort,omitempty" jsonschema:"disk (allocated space, the default), apparent (file length) or files (file count)"`
}

// UsageByExtension answers with one row for each extension.
func (t *Tools) UsageByExtension(ctx context.Context, in ExtensionArgs, progress func(int64)) (string, error) {
	limit, err := limitOf(in.Limit)
	if err != nil {
		return "", err
	}
	order, err := orderOf(in.Sort)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	err = t.Engine.Query(ctx, in.Path, progress, func(v engine.View) error {
		if v.File != nil {
			return fmt.Errorf("%s is not a directory", v.Path)
		}
		caveats(&b, v)
		fmt.Fprintf(&b, "%s: %s\n", v.Path, summary(v.Dir.Total))
		rows := v.Dir.Extensions(order)
		for _, r := range rows[:min(limit, len(rows))] {
			name := fmt.Sprintf("%s  (%d files)", r.Path, r.Totals.Files)
			row(&b, r, name, percent(orderValue(order, r.Totals), orderValue(order, v.Dir.Total)), order)
		}
		if len(rows) > limit {
			fmt.Fprintf(&b, "... %d more extensions\n", len(rows)-limit)
		}
		return nil
	})
	return b.String(), err
}

// StatusArgs is the input of status.
type StatusArgs struct {
	Rescan bool `json:"rescan,omitempty" jsonschema:"read the drive again before the answer"`
}

// Status describes the index.
func (t *Tools) Status(ctx context.Context, in StatusArgs, progress func(int64)) (string, error) {
	if !in.Rescan && !t.Engine.Live() {
		return "No index is in memory. The next query reads the drive.\n", nil
	}
	if in.Rescan {
		if err := t.Engine.Rescan(ctx, progress); err != nil {
			return "", err
		}
	}
	var b strings.Builder
	err := t.Engine.Query(ctx, "", progress, func(v engine.View) error {
		describe(&b, v)
		return nil
	})
	return b.String(), err
}

func describe(b *strings.Builder, v engine.View) {
	i := v.Info
	caveats(b, v)
	fmt.Fprintf(b, "root: %s (%s)\n", i.Root, summary(i.Total()))
	fmt.Fprintf(b, "scanned: %s ago, in %s\n", time.Since(i.ScannedAt).Round(time.Second), i.ScanTook.Round(time.Millisecond))
	if i.Scanning {
		b.WriteString("a new scan is running\n")
	}
	fmt.Fprintf(b, "expires: after %s without a query\n", i.TTL)
	unwatched, unreadable := i.Count()
	switch {
	case i.WatchError != nil:
		b.WriteString("updates: only through repeated scans\n")
	case i.WatchedAsWhole():
		b.WriteString("updates: live, whole filesystem\n")
	default:
		b.WriteString("updates: live, one mark for each directory\n")
	}
	fmt.Fprintf(b, "directories without a watcher: %d\n", unwatched)
	fmt.Fprintf(b, "directories without read permission: %d\n", unreadable)
	if len(i.Skipped) > 0 {
		b.WriteString("not part of the totals (query the path to index it by itself):\n")
	}
	for _, m := range i.Skipped {
		if m.Usable() {
			fmt.Fprintf(b, "  %s (%s)\n", m.Path, m.Type)
		}
	}
}
