# mcp-file-browser

An MCP server that answers disk usage questions from a live in-memory index. Build and test with `go-toolchain`, not with bare `go`.

## Layout

- `internal/tree` -- the directory tree with a running total on every directory, and the queries on it. No I/O.
- `internal/watch` -- `Watcher`: fanotify on Linux, FSEvents on macOS. The FSEvents callback is assembly, because it runs on a thread without Go. On Linux, `remote` talks to the root helper (`helper.go`) over a socket. A server that is root itself does without.
- `internal/install` -- puts the helper and its sudo rule in place.
- `internal/mounts` -- which mounted filesystems a scan enters.
- `internal/engine` -- the life of an index: scan, events, repeated scans, TTL. Each mounted disk is a tree of its own until a query needs the totals above it. Then `join` moves it into the tree around it. `Engine.Query` is the only way in for a question.
- `internal/server` -- the MCP tools and their text output.
- `internal/cli` -- one file for each command.
- `dats/` -- tests of the built binary.

The parallel walk comes from `github.com/wow-look-at-my/go-fs-tree-fast`. Change the walk there.

## Invariants

- An event names a dirty entry and nothing more. `lstat` decides what happened. Never act on the event type.
- One watch covers a whole filesystem. Never add a watch for each directory, and never a fallback without a watcher. No watch means no index and an error that says why.
- The watch of a filesystem comes before the first read of it.
- The helper is root. Keep it small, and never let it write a file. `reader` checks every path with the rights of the user before the path leaves the helper.
- Raise `protocol` in `internal/watch/helper.go` with every change to its messages. An old helper stays in place after an update.
- A first scan holds no lock and touches nothing in the session. `finish` puts it in place and applies the changes that `hold` kept.
- The walk calls `builder.AddDir` on several threads at the same time.
- Only the owner of `session.writer` changes a tree. Readers hold `session.mu`. Never scan while you hold `session.mu`.
- Never keep a descriptor open on an indexed filesystem. It blocks an unmount.
- An answer that can be out of date says so (`caveats` in `internal/server/render.go`).
- Tools answer in plain text. Structured output sends every table to the model twice.
- The binary is one file for Linux and macOS. A `_linux.go` suffix does not keep code off macOS. Decide with `runtime.GOOS`.
