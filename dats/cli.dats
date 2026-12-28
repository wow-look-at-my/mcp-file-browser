# Black-box tests of the shipped binary. go-toolchain stages the build under
# $GO_TOOLCHAIN_DATS_BUILD_DIR.

shared:
	files:
		request.sh: |
			# Prints one JSON-RPC line that calls a tool. Arguments: id, tool, JSON arguments.
			call() { printf '{"jsonrpc":"2.0","id":%s,"method":"tools/call","params":{"name":"%s","arguments":%s}}\n' "$1" "$2" "$3"; }
			hello() {
				printf '%s\n' '{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"dats","version":"1"}}}'
				printf '%s\n' '{"jsonrpc":"2.0","method":"notifications/initialized"}'
			}
			# Waits until the server wrote an answer with this id.
			answered() { while ! grep -q "\"id\":$1[,}]" "$2"; do sleep 0.05; done; }

tests:
	- desc: du prints the largest entry first
	  cmd: |
		d=$(mktemp -d); mkdir -p "$d/tree/small" "$d/tree/big"
		head -c 300000 /dev/zero > "$d/tree/small/a"
		head -c 3000000 /dev/zero > "$d/tree/big/b"
		"${GO_TOOLCHAIN_DATS_BUILD_DIR:-build}/mcp-file-browser" du "$d/tree" --depth 2 --sort apparent
	  outputs:
		stdout:
			- "/tree: "
			- "2 files, 2 directories"
			- "2.9 MiB  90.8%  big/  (1 files)"
			- "293.0 KiB   9.2%  small/  (1 files)"

	- desc: the server sees a new file and a deleted file between calls
	  timeout: 60s
	  cmd: |
		. {shared.request.sh}
		d=$(mktemp -d); mkdir -p "$d/tree/logs"; out="$d/out"; : > "$out"
		{
			hello; call 1 disk_usage '{}'; answered 1 "$out"
			head -c 5242880 /dev/zero > "$d/tree/logs/new.log"
			call 2 find_largest '{"name":"*.log"}'; answered 2 "$out"
			rm "$d/tree/logs/new.log"
			call 3 find_largest '{"name":"*.log"}'; answered 3 "$out"
		} | "${GO_TOOLCHAIN_DATS_BUILD_DIR:-build}/mcp-file-browser" serve --root "$d/tree" > "$out"
		grep -o '"id":[123]\|0 files\|[0-9] matches below' "$out" | tr '\n' ' '
	  outputs:
		stdout:
			- '"id":1'
			- "0 files"
			- "1 matches below"
			- "0 matches below"

	- desc: the server lists its tools
	  cmd: |
		. {shared.request.sh}
		out=$(mktemp)
		{
			hello; printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'; answered 1 "$out"
		} | "${GO_TOOLCHAIN_DATS_BUILD_DIR:-build}/mcp-file-browser" serve > "$out"
		cat "$out"
	  outputs:
		stdout:
			- '"name":"disk_usage"'
			- '"name":"find_largest"'
			- '"name":"usage_by_extension"'
			- '"name":"status"'
			- '"readOnlyHint":true'

	- desc: a root that does not exist fails
	  cmd: '"${GO_TOOLCHAIN_DATS_BUILD_DIR:-build}/mcp-file-browser" serve --root /does/not/exist'
	  exit: 1
	  outputs:
		stderr:
			- "no such file or directory"
