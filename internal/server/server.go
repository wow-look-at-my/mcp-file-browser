// Package server offers the index as MCP tools.
package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/wow-look-at-my/mcp-file-browser/internal/engine"
)

const instructions = `Disk usage of the whole drive, answered from memory. Use these tools instead of du, ncdu, find and ls -R for any question about disk space.

The first call about a drive reads that drive and can take a while. It says how far it is; repeat it until the answer comes. A call about / reads every drive, so name the directory you care about. Later calls take milliseconds, because a watcher keeps the index current. Do not split a question into parallel calls to save time. The index is dropped after a period without calls.

Start with disk_usage on a directory, then go into the large entries. Use find_largest to jump to the largest files or directories at any depth.`

// Tools holds what the tool handlers share.
type Tools struct {
	Engine *engine.Engine
}

// New returns an MCP server with every tool.
func New(e *engine.Engine, version string) *mcp.Server {
	s := mcp.NewServer(
		&mcp.Implementation{Name: "mcp-file-browser", Title: "File browser", Version: version},
		&mcp.ServerOptions{Instructions: instructions},
	)
	t := &Tools{Engine: e}
	add(s, "disk_usage", "Disk usage of a directory",
		"Show the size of a directory and of each entry in it, largest first. Sizes are allocated disk space and include everything below, as with du. A hard linked file counts one time.", t.DiskUsage)
	add(s, "find_largest", "Largest files or directories",
		"Find the largest files or directories at any depth below a directory. An optional name pattern selects them, such as node_modules, target or *.log. The answer includes the sum over all matches.", t.FindLargest)
	add(s, "usage_by_extension", "Disk usage by file type",
		"Show how much disk space each file name extension uses below a directory, largest first.", t.UsageByExtension)
	add(s, "status", "Index status",
		"Show the state of the index: what it covers, how it stays current, and what it leaves out. Set rescan to read the drive again.", t.Status)
	return s
}

// add registers a handler that answers in plain text. Structured output would
// send the same table to the model a second time.
func add[In any](s *mcp.Server, name, title, description string, handle func(context.Context, In, func(int64)) (string, error)) {
	tool := &mcp.Tool{
		Name: name, Title: title, Description: description,
		Annotations: &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true},
	}
	mcp.AddTool(s, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		text, err := handle(ctx, in, reporter(ctx, req))
		var indexing *engine.IndexingError
		if errors.As(err, &indexing) {
			text, err = fmt.Sprintf("Still reading. %v. The scan continues. Make the same call again.", indexing), nil
		}
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})
}

// reporter sends scan progress to a client that asked for it.
func reporter(ctx context.Context, req *mcp.CallToolRequest) func(int64) {
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	last := int64(0)
	return func(entries int64) {
		if entries <= last {
			return // The protocol wants every progress value to grow.
		}
		last = entries
		// A client that went away also ends ctx, so the error adds nothing.
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: token, Progress: float64(entries), Message: fmt.Sprintf("%d entries read", entries),
		})
	}
}
