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

On Linux, set up the drive watcher one time. This asks for your sudo password:

```bash
mcp-file-browser install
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

Every change that finished before the question is in the answer. On macOS, a write shows when the file closes.

One watch covers a whole drive. A drive that cannot be watched, such as some network drives, gets no index. An answer names each drive that it leaves out.

## What runs as root?

Linux lets only root watch a whole drive. So `mcp-file-browser install` puts a helper at `/usr/lib/mcp-file-browser/watch` and lets you start it with sudo, without a password.

- The server runs as you. It reads what you can read, and nothing more.
- The helper reports which paths changed. It leaves out every directory that you cannot list. It writes no files.
- The sudo rule allows only this command. Only root can change the helper.

Run `mcp-file-browser install` again after an update when the server asks for it. `mcp-file-browser install --remove` takes everything away. macOS needs none of this.


Memory filesystems, network drives, image mounts and bind mounts are not part of the totals of `/`. Ask for their path, and they get an index of their own.

## Development

Run `go-toolchain` in the repository root. It builds and tests everything.

License: MIT.
