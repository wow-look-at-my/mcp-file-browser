// render.go holds humanSize.

package server

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/mcp-file-browser/internal/engine"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

const unitStep = 1024

// humanSize writes a byte count with a binary unit, as ncdu does.
func humanSize(n int64) string {
	if n < unitStep {
		return strconv.FormatInt(n, 10) + " B"
	}
	v := float64(n)
	unit := ""
	for _, unit = range []string{"KiB", "MiB", "GiB", "TiB", "PiB"} {
		v /= unitStep
		if v < unitStep {
			break
		}
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + " " + unit
}

var sizeUnits = map[string]int64{"": 1, "B": 1, "K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40, "P": 1 << 50}

// parseSize reads "500M", "1.5GiB" or a plain byte count.
func parseSize(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	digits := strings.TrimRight(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ ")
	unit := strings.ToUpper(strings.TrimSpace(s[len(digits):]))
	if len(unit) > 1 {
		unit = strings.TrimSuffix(strings.TrimSuffix(unit, "B"), "I")
	}
	scale, ok := sizeUnits[unit]
	v, err := strconv.ParseFloat(digits, 64)
	if err != nil || !ok || v < 0 {
		return 0, fmt.Errorf("%q is not a size; write one like 500M or 1.5G", s)
	}
	return int64(v * float64(scale)), nil
}

func percent(part, whole int64) string {
	if whole <= 0 {
		return "-"
	}
	return strconv.FormatFloat(100*float64(part)/float64(whole), 'f', 1, 64) + "%"
}

func summary(t tree.Totals) string {
	return fmt.Sprintf("%s on disk, %s apparent, %d files, %d directories", humanSize(t.Blocks), humanSize(t.Size), t.Files, t.Dirs)
}

// row writes one aligned line. Directories end in a slash.
func row(b *strings.Builder, r tree.Row, name, share string, order tree.Order) {
	shown := r.Totals.Blocks
	if order == tree.ByApparent {
		shown = r.Totals.Size
	}
	fmt.Fprintf(b, "%11s %6s  %s", humanSize(shown), share, name)
	if r.IsDir {
		b.WriteString("/")
		fmt.Fprintf(b, "  (%d files)", r.Totals.Files)
	}
	if r.Unreadable {
		b.WriteString("  [permission denied]")
	}
	b.WriteString("\n")
}

func orderValue(o tree.Order, t tree.Totals) int64 {
	switch o {
	case tree.ByApparent:
		return t.Size
	case tree.ByFiles:
		return t.Files
	}
	return t.Blocks
}

// limitWarning names the better fix first: as root, one watch covers a filesystem.
const limitWarning = "WARNING: too few fanotify marks to watch every directory, so changes in some of them show late. Run the server as root, or raise /proc/sys/fs/fanotify/max_user_marks.\n"

// caveats writes what makes the answer less than current. It writes nothing
// for an index that a watcher keeps complete.
func caveats(b *strings.Builder, v engine.View) {
	age := time.Since(v.Info.ScannedAt).Round(time.Second)
	if v.Info.Late {
		b.WriteString("WARNING: the system reports changes late. A change of the last seconds can be missing.\n")
	}
	if v.Info.Lost {
		b.WriteString("WARNING: the kernel dropped change events. These numbers can be wrong until the running scan ends.\n")
	}
	if v.Info.WatchError != nil {
		fmt.Fprintf(b, "WARNING: no live updates (%v). This is the state from %s ago. Use status with rescan for a new one.\n", v.Info.WatchError, age)
		return
	}
	if v.Dir.Unwatched {
		fmt.Fprintf(b, "WARNING: this directory has no watcher. Totals of its subdirectories are from %s ago.\n", age)
	}
	if v.Info.LimitReached {
		b.WriteString(limitWarning)
	}
}
