// status.go holds Status.

package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/wow-look-at-my/mcp-file-browser/internal/engine"
)

// Status describes the index. It starts no scan unless the caller asks for one.
func (t *Tools) Status(ctx context.Context, in StatusArgs, progress func(int64)) (string, error) {
	if in.Rescan {
		if err := t.Engine.Rescan(ctx, progress); err != nil {
			return "", err
		}
	}
	st, live := t.Engine.Status()
	if !live {
		return "No index is in memory. The next query reads the drive that it names.\n", nil
	}
	var b strings.Builder
	describe(&b, st)
	return b.String(), nil
}

func describe(b *strings.Builder, st engine.Status) {
	if st.WatchError != nil {
		fmt.Fprintf(b, "WARNING: no live updates (%v). Only repeated scans find changes.\n", st.WatchError)
	}
	if st.Limited {
		b.WriteString(limitWarning)
	}
	fmt.Fprintf(b, "The index expires after %s without a query.\n", st.TTL)
	if st.Rescanning {
		b.WriteString("A new scan of everything in memory is running.\n")
	}
	for _, r := range st.Running {
		fmt.Fprintf(b, "%v\n", r)
	}
	for _, t := range st.Trees {
		how := "one watch for each directory"
		if t.Whole {
			how = "one watch for the whole filesystem"
		}
		fmt.Fprintf(b, "%s: %s\n", t.Root, summary(t.Total))
		if len(t.Joined) > 0 {
			fmt.Fprintf(b, "  includes the drives at %s\n", strings.Join(t.Joined, ", "))
		}
		fmt.Fprintf(b, "  scanned %s ago in %s, %s\n", time.Since(t.ScannedAt).Round(time.Second), t.Took.Round(time.Millisecond), how)
		fmt.Fprintf(b, "  directories without a watcher: %d, without read permission: %d\n", t.Unwatched, t.Unreadable)
	}
	if len(st.Unread) > 0 {
		fmt.Fprintf(b, "Not read yet, because no query needed them: %s\n", strings.Join(st.Unread, ", "))
	}
	if len(st.Separate) > 0 {
		fmt.Fprintf(b, "Never part of the totals above them. Query the path for its usage: %s\n", strings.Join(st.Separate, ", "))
	}
}
