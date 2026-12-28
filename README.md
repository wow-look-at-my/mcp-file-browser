# mcp-file-browser

An MCP server that gives an AI what `ncdu` gives you: fast answers about disk usage, without a new `du` for each question.

The first question about a drive reads that drive with many threads, and no other drive. After that, answers come from memory, and a watcher keeps them current. A question about `/` reads every drive, all at the same time. While a scan runs, the answer says how far it is. The index goes away after a quiet period, which `--ttl` sets.

## Install

On Ubuntu:

```bash
curl -fsSL https://apt.pazer.build/mcp-file-browser/install.sh | sudo sh
```

On macOS with Apple silicon:

```bash
brew tap pazer/build https://brew.pazer.build/tap.git && brew install pazer/build/mcp-file-browser
```

Then add it to Claude Code:

```bash
claude mcp add --scope user files -- mcp-file-browser serve
```

## Tools

| Tool | Answers |
|---|---|
| `disk_usage` | What is large in this directory? |
| `find_largest` | What are the largest files or directories at any depth, such as every `node_modules`? |
| `usage_by_extension` | Which file types use the space? |
| `status` | What does the index cover, and how current is it? |

```text
/: 11.3 GiB on disk, 10.8 GiB apparent, 201875 files, 27589 directories
    5.8 GiB  51.8%  usr/  (82446 files)
    3.3 GiB  29.1%  opt/  (76544 files)
    1.7 GiB  14.7%  root/  (17646 files)
```

Sizes are allocated disk space, and a hard linked file counts one time, as with `du`.

## Options

```bash
mcp-file-browser serve --ttl 1h --exclude /mnt/backup
```

- `--ttl` sets how long the index stays after the last question.
- `--root` limits the index to one directory.
- `--exclude` leaves out a name or a path. Repeat it for more.
- `mcp-file-browser serve --help` lists the rest.

`mcp-file-browser du /some/path` prints one answer for a human and exits.

## How current are the answers?

- **Linux:** every change that finished before the question is in the answer. This works with and without root. Without root, the kernel limits how many directories one user can watch. An answer says so when the limit is reached, and `sudo sysctl fs.fanotify.max_user_marks=2000000` raises it. Each watched directory costs about a kilobyte of kernel memory. With millions of directories, run the server as root instead. It then needs one watch for each filesystem. The server needs Linux 5.13 or later without root.
- **macOS:** the same, except that a write shows when the file closes.
- **Anything unwatched**, such as a network drive, is scanned again every minute. An answer from such a directory gives its age.

Memory filesystems, network drives, image mounts and bind mounts are not part of the totals of `/`. Ask for their path, and they get an index of their own.

## Development

Run `go-toolchain` in the repository root. It builds and tests everything.

License: MIT.
