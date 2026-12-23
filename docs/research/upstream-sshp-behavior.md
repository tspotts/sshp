# Upstream sshp behavior catalog (bahamas10/sshp v1.1.5)

Research for tspotts/sshp#3 (part of map #1). Throwaway research branch, never merged.

## Scope and method

- Upstream: <https://github.com/bahamas10/sshp> by Dave Eddy, MIT, C.
- Baseline: tag `v1.1.5` = commit `e3846175bf782c152484f04cb8f527b602b9b6ef`. All `main.c:NNN` / `fdwatcher.c:NNN` line references are to that tag.
- Also checked `main` at `d0df2a13b311b045c95614c542fdb54fb8c5de07`, which is 17 commits ahead of the tag and unreleased (`CHANGES.md` "not yet released" is empty there). Differences are in the "Post-v1.1.5 delta" section.
- Read in full: `src/main.c` (2244 lines at the tag), `src/fdwatcher.c`, `src/fdwatcher.h`, `man/sshp.md`, `README.md`, `CHANGES.md`, `Makefile`, `.github/workflows/ci.yml`, every file under `test/` (tag and main), `tools/style-check`.
- The upstream clone was treated as untrusted data. **Nothing was built or executed.** Every behavior below is therefore read from source or from the tests' expected output. Tags used in the text:
  - **[src]** read from `src/main.c` or `src/fdwatcher.c`. Not run.
  - **[test]** asserted by an upstream test or fixture (the tests were also not run by us, so this means "upstream claims its suite checks it"). Test names refer to `main` (d0df2a1); a few assertions (e.g. `-j -s`, `-j -a`, `-c invalid`, `-t`, `-e` golden output, argv order) do not exist at the v1.1.5 tag.
  - **[doc]** stated in the man page or README. Where docs and source disagree, it is called out.
  - **[unverified]** inferred from the source plus general OS knowledge, not confirmed by source text or by any test. Treat as a hypothesis to check when it matters.

## 1. Architecture in one paragraph

Single-threaded event loop [src main.c:32, doc]. One `fork`+`execvp` per host, with pipes for the child's stdout/stderr, read ends non-blocking and close-on-exec (main.c:939-956). Pipes are watched with `epoll` (Linux) or `kqueue` (macOS/BSD) via a 175-line wrapper, `fdwatcher` (see section 11). A child is reaped only after all its pipes hit EOF (main.c:796-803, 1798-1817). Hosts are held in a linked list in input order and each owns a `ChildProcess` record with state ready, running, or done.

## 2. Command line

Parsed with `getopt_long`, short option string `"+ac:def:ghi:jl:m:no:p:qstvx:"` (main.c:345).

- Leading `+` means option parsing stops at the first non-option, so everything after the first non-option word is the remote command, including words that look like flags (e.g. `sshp -a cmd -x ''`) [src, test_08 `arguments.txt`: `-x` and `''` forwarded as remote args]. `--` is handled by getopt.
- `getopt_long` also accepts unambiguous abbreviations of long options (standard behavior of the function) [unverified for sshp specifically; not mentioned in any doc or test].
- Short options with arguments take the next word or attached value as usual. An unknown option or a missing argument sets `unknown_option`, which is handled late (see "Validation order").

### Flags

| Flag | Long | Arg | Semantics (verified against source unless noted) |
|---|---|---|---|
| `-a` | `--anonymous` | no | Hide the `[host]` prefix. In line mode no prefix; in group mode no host header lines (main.c:1396, 1463). Mutually exclusive with `-j` (exit 2) (main.c:1972). |
| `-c` | `--color` | `on`/`off`/`auto` | Default `auto` = on iff stdout is a TTY (main.c:1984-1986). Exact, case-sensitive match; anything else is exit 2 `invalid value for '-c'` (main.c:2000) [test_00]. No `NO_COLOR` or other env handling (no `getenv` anywhere in the source, verified by grep). |
| `-d` | `--debug` | no | Prints debug lines to stdout (see section 8). Also turns on the exit-status line (like `-e`) in a different format. |
| `-e` | `--exit-codes` | no | Print `[host] exited: N (T ms)` when each child is reaped. |
| `-f` | `--file` | path | Hosts file. Default and `-` mean stdin (main.c:2099). Open failure is exit 2 (`err(2, "open %s")`), including a directory (`-f /`) [test_00]. |
| `-g` | `--group` | no | Group mode. Mutually exclusive with `-j` (exit 2). |
| `-h` | `--help` | no | Usage to stdout, exit 0, but only after all other validation passes (see "Validation order"). |
| `-j` | `--join` | no | Join mode. Mutually exclusive with `-g`, `-s`, `-a` (all exit 2) (main.c:1966-1974) [test_00]. |
| `-m` | `--max-jobs` | int | Concurrency cap, default 50 (main.c:2067). Must be an integer in `[1, INT_MAX]`; trailing garbage, 0, negatives, overflow are exit 2 (main.c:1894-1913) [test_00]. |
| `-n` | `--dry-run` | no | No subprocesses. See section 9. |
| `-s` | `--silent` | no | Child output is read and discarded (main.c:1610). Exit-code lines, debug lines, and signal messages still print. Mutually exclusive with `-j`. |
| `-t` | `--trim` | no | Display-name trimming at the first `.` (see section 6, quirks). |
| `-v` | `--version` | no | Prints `v1.1.5` to stdout and exits 0 immediately during parsing (main.c:1957). |
| `-x` | `--exec` | prog | Replaces `base_ssh_command[0]` (default `ssh`). All other ssh args are still added (main.c:1958) [test_08]. Looked up via `execvp` so `PATH` applies (main.c:1230). |
| | `--max-line-length` | int | Default 1024. Integer `[1, INT_MAX-2]`, else exit 2 (main.c:1930) [test_00]. |
| | `--max-output-length` | int | Default 8192. Integer `[1, INT_MAX-1]`, else exit 2 (main.c:1934) [test_00]. |
| `-i` | `--identity` | path | Becomes `-i <path>` to ssh. Last one wins (a single `char *`). |
| `-l` | `--login` | name | `-l <name>` to ssh. Last wins. |
| `-o` | `--option` | `k=v` | `-o <value>` to ssh. Repeatable, order preserved. Value not validated. |
| `-p` | `--port` | string | `-p <value>` to ssh. Not validated as a number. Last wins. |
| `-q` | `--quiet` | no | `-q` to ssh. |

### Constructed child argv

Order is fixed, regardless of the order the flags were typed (main.c:1952, 2017-2028, 1099-1138):

```
<exec|ssh> [-o v]... [-q] [-i id] [-l login] [-p port] <host> <remote cmd words...>
```

`-o` entries come first (pushed in parse order); then `-q`, `-i`, `-l`, `-p` (pushed after parsing) [test_08 `arguments.txt` shows exactly this order]. The remote command words are passed as separate argv entries with no shell quoting added by sshp. An empty-string arg and an arg with spaces survive as single argv entries [test_08]. What the remote shell does with them is ssh's behavior (ssh joins them with spaces), which sshp does not address [unverified, general ssh knowledge].

### Argument-count limit

`MAX_ARGS` is 256 (main.c:226). `push_arguments` fails with exit 2 `too many command arguments` once its index reaches 254 (main.c:973); `build_ssh_command` fails with exit 2 `too many arguments (<= 256)` (main.c:1127). Observed boundaries [test_08, main only]: 253 remote args OK, 254 fails; 126 repeated `-o` OK, 127 fails. These are artifacts of a fixed array, not design intent.

### Validation order (matters for exit codes and which message wins)

1. getopt loop. Bad numeric values (`-m`, `--max-*`) abort immediately with exit 2. `-v` exits 0 immediately. Unknown option or missing argument only sets a flag.
2. Mode conflicts (`-j`+`-g`, `-j`+`-s`, `-j`+`-a`): exit 2.
3. Color value: exit 2 if invalid.
4. If any unknown option: usage to **stderr**, exit 2. Otherwise if `-h`: usage to stdout, exit 0. So `-h` with a bad `-c`, or with `-g -j`, exits 2 instead of printing help.
5. No remaining args: `no command specified`, exit 2.
6. Open hosts file (exit 2), parse hosts (exit 2), zero hosts: `no hosts specified`, exit 2 (main.c:2111).

Usage text colors depend on stdout's TTY status even when written to stderr [src: `colors` is global]. Minor.

## 3. Host-list input

- Source: `-f file`, or stdin when `-f` is absent or `-`. Hosts are read before the children's stdin is replaced (main.c:2108, 2121).
- Read with `fgets` into a buffer of `_POSIX_HOST_NAME_MAX` = 255 bytes (main.c:1830, 1836). A line with no newline within 254 bytes and not at EOF is exit 2 `hosts file line N too long (>= 255 chars)` (main.c:1845-1848). Effective limit: a line must be at most 253 characters plus its newline. The check happens **before** the blank/comment skip, so an over-long comment or blank line is also fatal [src; test_00 only exercises a clearly long non-comment line, so this corner is **unverified at runtime**].
- A final line without a trailing newline is accepted (PR 16, issue 15) [test_00, CHANGES v1.1.4].
- CRLF: a trailing `\r` is stripped (main.c:1850-1854) [test_05].
- Ignored lines: blank, whitespace-only, or first non-whitespace character is `#` (main.c:1006-1017). Leading whitespace is allowed on comments and blanks only. There are no inline comments (`host # x` is an error because of the space) [test_05, src].
- Each remaining line is the destination, verbatim, with these rejections, all exit 2 with the line number (main.c:1028-1049) [test_05]:
  - empty name (cannot occur after the ignore rule; defensive)
  - starts with `-`
  - contains any whitespace (leading or trailing included) or control character
- Everything else is passed to ssh unvalidated: `user@host`, IPv4, bracketed IPv6, `ssh://user@host:port`, aliases are accepted [test_05 `valid-destinations.txt`]. Note the fixture's `[2001:db8::2001:db8::11]` is not a valid IPv6 literal but is accepted, confirming that no real address validation exists.
- No deduplication; duplicate hosts run twice [src].
- Input order is preserved and defines both start order and join-mode group ordering [src].
- Zero hosts after filtering is exit 2, including `-f /dev/null` and a comments-only file [test_00].
- No other input forms exist: no hosts on the command line (the usage text example "passed on the command line" is a stale label; the example just uses `-f`), no env vars, no config file (grep: no `getenv`; `fopen` is only for `-f`).

## 4. Output modes

Common: child stdout and stderr are both written to **sshp's stdout** (never sshp's stderr) [doc, src]. Host name header is `[` + cyan host + reset + `]`.

### Line mode (default)

- Each of stdout and stderr gets its own buffer of `max_line_length + 2` bytes (main.c:877). Because they are separate pipes, line ordering between a single child's stdout and stderr is not guaranteed [src, inherent].
- A completed line prints as `[host] <color><line>\n<reset>` or without the prefix under `-a`. Colors: stdout green (`\033[0;32m`), stderr red (`\033[0;31m`), then `\033[0m` after the line including its newline (main.c:905-916, 1396-1401) [test_12 `color-output.hex`: `1b5b303b33326d "hello\n" 1b5b306d`].
- Lines longer than `--max-line-length` are **silently truncated**: the first N bytes are kept, a newline is appended, and the rest of that line is dropped (main.c:1420-1428) [test_10 `line-boundaries`: limit 8, `abcdefghij` becomes `abcdefgh`; a line of exactly 8 chars is untouched]. The limit counts bytes before the newline, so it is not rune-aware (a multibyte char can be cut) [src; unverified for UTF-8 specifically].
- A final line without a trailing newline is printed with a newline added at EOF of that stream (main.c:1515-1533) [test_10 `line-boundaries`: `tail` becomes `tail\n`]. Empty lines are printed (`\n` alone, with prefix) [test_10].
- Buffers are C strings and printed with `printf("%s")`, so a NUL byte in child output truncates that line at the NUL [src; unverified at runtime]. Binary-safe output is not a goal.
- ANSI escape sequences in child output pass through unmodified [test_12 `ansi-output.hex`, run with `-c off`].
- **stdio buffering quirk**: sshp uses `printf` with default stdio buffering and only calls `fflush(stdout)` in three places (SIGUSR1 handler at main.c:686, group-mode chunks at 1471, join progress line at 1740). So when stdout is a file or pipe, line-mode output is block-buffered and is not streamed line by line; it is flushed when the buffer fills or at exit. On a TTY, stdout is line buffered, so it streams. [src: grep of `fflush`, no `setvbuf`; effect is standard C behavior, **unverified at runtime**.] This is also why the fork child uses `_exit` (issue 25, main.c:650-663).

### Group mode (`-g`)

- No buffering: each chunk read from a pipe (up to `BUFSIZ`) is written straight through with `write_all` wrapped in the stream color and reset (main.c:1445-1478). Writes loop on `EINTR` and partial writes (PR 29, main.c:744-768).
- When the host that is producing output differs from the previous chunk's host, sshp emits a newline first if the previous chunk didn't end in `\n`, then `[host]\n` (header on its own line, not on each line; skipped under `-a`) (main.c:1456-1467). Interleaved hosts therefore produce repeated headers [test_17 `group-output.txt`: `[host-1]`, `[host-2]`, `[host-1]`, `[host-2]`].
- stdout and stderr of the same host share one header; they are distinguished only by color (green/red) and are not re-headered when switching stream [src; test_17 expects `host-2 stdout and stderr` under one header with stderr piece].
- Order within a host across stdout/stderr is arrival order at sshp, which is not guaranteed to match the child's write order (two pipes) [src, inherent].
- Chunk boundaries are arbitrary: a partial line from host A followed by output from host B gets a synthetic newline inserted [src].
- `newline_printed` global tracks this; it is only updated by group mode (main.c:1476) and used by exit/debug lines to avoid starting them mid-line (main.c:1358-1361).

### Join mode (`-j`)

- Each host gets **one** pipe shared by stdout and stderr (main.c:1164-1166, 1214-1216), so the merged stream is in true write order but stdout/stderr are indistinguishable and uncolored (`fdev_get_color` returns `""` for `PIPE_STDIO`).
- Output is buffered up to `--max-output-length` (default 8192) per host. Excess is **silently dropped** (main.c:1497-1508). Because comparison uses the truncated buffer, two hosts whose output differs only after the limit are reported as identical [src; unverified at runtime].
- Comparison is `strcmp` on the buffered C strings (main.c:1677), so NUL bytes end the comparison early [src].
- After **all** hosts finish, print (main.c:1688-1725), in this exact shape [test_10 `join-output.txt`, with `-c off` implied by non-TTY]:

  ```
  finished with 2 unique results
  <blank>
  hosts (2/3): host-1 host-3
  shared output
  <blank>
  hosts (1/3): host-2
  different output
  <blank>
  ```
  - `result` is pluralized by count (`result` when exactly 1).
  - Groups ordered by first appearance in input order; hosts within a group in input order. Exit status does **not** participate in grouping [src].
  - Empty output prints `- no output -` on its own line. Output not ending in a newline gets one added; a blank line follows each group.
- While running, if stdout is a TTY, a progress line `[sshp] finished D/N\r` is printed after each reap, and `\n\n` after the last (main.c:1754-1756, 1811-1816, 1733-1741). Nothing is printed progressively when stdout is not a TTY.
- No partial output is printed if sshp is killed mid-run (output is only printed at the end) [src].
- Under `-n` (dry run) the join summary is skipped (main.c:2187-2200).

### Exit-code and debug lines (all modes)

- `-e`: `[<cyan host>] exited: <green 0|red N> (<magenta ms> ms)` followed by newline (main.c:1370-1376) [test_11 `exit-success.txt`: `[example-host] exited: 0 (TIME ms)`, run with `-c off`].
- `-d`: `[sshp] <pid> <host> exited: N (T ms)` (main.c:1365). If both `-d` and `-e` are given, the `-d` form is used (single line).
- `T` is milliseconds from fork to reap, measured with `CLOCK_MONOTONIC` (main.c:1072-1082, 1355). It includes time spent draining output.
- Before printing, a newline is inserted if the last group-mode chunk did not end in one.
- These lines go to stdout with the same buffering caveat as above.

## 5. Concurrency and process lifecycle

- A child is spawned for hosts in input order whenever `outstanding < max_jobs`; the spawn loop runs at the top of each iteration of the main loop (main.c:1759-1778) [test_15: with `-m 2`, host-3 starts only after host-1 is released, host-4 only after host-2].
- A slot is freed only after the child's pipes are all closed **and** `waitpid(WNOHANG)` succeeds (main.c:1798-1817). If a child closes stdout/stderr but keeps running, sshp keeps polling every loop pass (wait timeout 100 ms) and the slot stays occupied until it exits (issue 23, main.c:1303-1313) [test_20 `close-output`].
- Conversely, a child that exits while a grandchild still holds the pipe open will not be reaped until the pipe closes (consequence of reap-after-EOF) [src; unverified; common with ssh `ControlMaster` background masters].
- Loop wake-ups: `fdwatcher_wait` with a 100 ms timeout and up to 50 events per call (main.c:222-223, 1781). Reaping scans the whole host list each pass (O(N) per wake-up) [src].
- All pipes are `FD_CLOEXEC`, so children don't inherit sibling pipe ends [src].
- **Children's stdin is `/dev/null`**: after reading the host list, sshp `dup2`s `/dev/null` onto fd 0 (main.c:2093-2124) [test_09 main: child reads EOF even when sshp's stdin had data]. Fix on main for the closed-fd-0 case (see delta).
- Child spawn failure: `fork` failure is exit 3. `execvp` failure is `warn("exec")` then `_exit(3)` in the child, so the message `sshp: exec: <strerror>` appears **as that host's stderr output** and the child status is 3, so sshp exits **1** overall (main.c:1230-1231, 658-663) [test_10: exit 1, exactly one `sshp: exec:` line, and the debug header is not duplicated].
- Child exit status: normal exit gives its code; death by signal gives `128 + signal` (issue 19, main.c:1343-1346) [test_10: `exited: 143`]. Any non-zero child makes sshp exit 1 (main.c:2210-2214). The exit status is not otherwise aggregated (no per-host breakdown, no "worst code").
- Children are **not** placed in their own process group or session (no `setsid`/`setpgid` in source; grep). Terminal Ctrl-C therefore also delivers SIGINT directly to the children via the foreground process group [unverified; standard terminal semantics].
- No SIGPIPE handling (no `SIGPIPE` in source), so `sshp ... | head` would terminate sshp via the default disposition [unverified].
- No timeouts of any kind per child or overall; only `ssh -o ConnectTimeout` etc. via `-o` could provide one.

## 6. Naming and `-t` (trim)

- `-t` calls `lsplit_str(name, '.')` on the host name **after** the child is spawned (main.c:1769-1772). So ssh always receives the full destination, and only the display name (prefix, join list, status, exit lines) is trimmed [test_11: destination `host.example.com` is passed to ssh, prefix shows `host`].
- The cut is at the **first** `.` of the whole destination string. IPv4 `192.168.1.1` becomes `192`; `dave@foo.example.com` becomes `dave@foo`; `ssh://h.example.com` becomes `ssh://h` [src; only plain FQDN is tested]. Two different hosts can collapse to the same label.
- Because trimming is applied at spawn time, the debug `spawned` line (main.c:1260) prints the untrimmed name, while the debug hosts list printed earlier is also untrimmed [src].

## 7. Signals

- Handlers installed with `SA_RESTART` for `SIGUSR1`, `SIGTERM`, `SIGINT` (main.c:2132-2147). Handlers only set `volatile sig_atomic_t` flags; the main loop acts on them at the top of each iteration and after the loop (main.c:668-688, 1760, 1820). `epoll_wait`/`kevent` return `EINTR` on a signal and the loop `continue`s (main.c:1783-1786), so the response is prompt, bounded by the 100 ms timeout in the worst case [src].
- `SIGTERM` or `SIGINT`: prints `\n<SIGTERM|SIGINT> received\n` (name yellow) to stdout and `exit(4)`. The `atexit` handler then sends `SIGTERM` to every child in running state (main.c:670-677, 709-717, 597-615). It does **not** wait for them, escalate to `SIGKILL`, or flush join results [src; test_20: exit 4 for TERM and INT, including with a child that closed its output].
- `SIGUSR1`: prints (main.c:553-592, 679-687) and continues:

  ```
  <blank>
  SIGUSR1 received
  status: R running, F finished, W remaining (T total)
  running processes:          (only if R > 0)
  --> pid <pid> <host>
  <blank>
  ```
  Counts are by `ChildProcess` state; "finished" means reaped [test_20: matches `^status: 1 running, 0 finished`]. Printed to stdout and flushed. Not available in dry run (no main loop).
- Signal mask: all three handled signals are blocked across `fork`, and the child resets them to `SIG_DFL` before exec (issue 25, main.c:1174-1210, 690-707).
- A signal that arrives while `sshp` is in `parse_hosts` etc. before handlers are installed follows default disposition (default kill) [src].
- Other signals (`SIGHUP`, `SIGPIPE`, `SIGCHLD`, `SIGQUIT`) are not handled [src: grep].

## 8. Debug output (`-d`)

All lines go to stdout. Prefix `[sshp] ` with `sshp` cyan (main.c:248-253). In order (main.c:2150-2184):

1. `hosts (N): [ 'h1' 'h2' ... ]`
2. `ssh command: [ 'ssh' '-o' ... ]` (the base command, without host and remote command)
3. `remote command: [ 'word' ... ]`
4. `pid: <sshp pid>`
5. `mode: line|group|join`
6. `max-jobs: N`
7. per child: `<pid> <host> spawned`; on kill: `killing pid <pid> <host>`; on reap: the `exited` line from section 4
8. At the very end: `finished (T ms)` (total wall time) (main.c:2224). Not printed if sshp exits through `exit(4)` or an error path.

## 9. Dry run (`-n`)

- Hosts file is read and validated, options are validated, signal handlers installed (main.c:2108-2147).
- Prints `(dry run)` to stdout and does nothing else; `-d` debug lines (1-6 above and the final `finished`) still print around it (main.c:2186-2188).
- Exit 0 regardless of anything else; child exit codes are not checked in dry run (main.c:2210).
- Usage in tests: every option-validation test uses `-n` so no ssh is attempted [test_00, test_05].

## 10. Exit codes

| Code | Meaning | Source |
|---|---|---|
| 0 | All children exited 0 (or dry run, `-h`, `-v`) | main.c:2226, 1957, 2009 |
| 1 | At least one child exited non-zero, killed by signal (128+sig), or failed to exec | main.c:2212 |
| 2 | Usage error: unknown option, bad numeric/color value, flag conflict, no command, hosts file unreadable/invalid/too long/empty, too many args | main.c:1909, 1967-2014, 2102, 1846, 2112 |
| 3 | Internal/system failure: malloc, pipe, fork, fcntl, epoll/kqueue, read error, waitpid error, write failure, `fdwatcher_add` failure; also the child's own exit status when `execvp` fails (so it surfaces as exit 1 from sshp) | `err(3, ...)`/`errx(3, ...)` throughout |
| 4 | Terminated by SIGTERM or SIGINT | main.c:676 |
| other | "probably a blown assertion" (a failed `assert` aborts via SIGABRT, so a shell sees 134) | main.c:185, README |

The man page agrees with these [doc].

A `read` returning `EINTR` is treated as fatal (exit 3) because only `EWOULDBLOCK` is handled (main.c:1626-1630). Handlers use `SA_RESTART`, which normally restarts `read`, so this is unlikely in practice [unverified].

## 11. fdwatcher (src/fdwatcher.c, .h)

A tiny abstraction, ~130 lines of logic. Interface (fdwatcher.h): `fdwatcher_create`, `_add(fdw, fd, ptr)`, `_remove(fdw, fd)`, `_wait(fdw, events[], nevents, timeout_ms)`, `_destroy`, `_ev_interface` (returns "epoll" or "kqueue", shown in the usage banner).

- Backend chosen at compile time by `-D USE_KQUEUE=0|1`; the Makefile sets 1 on Darwin and FreeBSD, else 0 (Makefile:6-12). Only `src/fdwatcher.c` is compiled with that flag.
- epoll: `epoll_create1(EPOLL_CLOEXEC)`, registers `EPOLLIN`, **level-triggered** (no `EPOLLET`) (fdwatcher.c:56, 87-90). kqueue: `EVFILT_READ` with `EV_ADD` and no `EV_CLEAR`, also level-triggered (fdwatcher.c:80-83). Pipe EOF/hangup wakes the watcher so the read returns 0.
- User data is an opaque pointer returned verbatim per event. Timeout is milliseconds (fix in v1.1.3); kqueue converts to a `timespec` (fdwatcher.c:131-136). `-1` waits forever; sshp uses 100 ms.
- `fdwatcher_wait` returns the number of events, or -1 with `errno`; sshp treats `EINTR` as "retry" and anything else as exit 3.
- Error handling: `fdwatcher_add` failures are fatal in sshp (PR 27, main.c:1273-1280). `fdwatcher_remove` return is ignored.
- The event array on the stack is a VLA sized by `nevents` (fine at 50). sshp's use: one fd per stream in line/group mode (two per host) or one per host in join mode.

Go relevance: nothing here is user-visible except the 100 ms poll granularity and the level-triggered semantics; goroutines with blocking reads replace all of it.

## 12. Tests (what upstream actually verifies)

`make test` builds fixtures then runs `cd test && ./runtest test_*` (main additionally compiles C fixtures first). Tests are bash scripts that use a stub `ssh` replacement via `-x ./assets/cmd/<script>`, i.e. **they never use real ssh or an SSH server**. The "host" is just passed as `$1` to the stub script. This is the technique to reuse for any exec-based transport (relevant to the testing-strategy ticket).

At tag v1.1.5: `test_00_usage`, `test_05_hosts`, `test_10_exec`, `test_20_signals`.
On `main` there are also: `test_08_command`, `test_09_stdin`, `test_11_output`, `test_12_ansi`, `test_15_concurrency`, `test_17_group`, and richer `lib/helpers` (`verify-sshp-output`, `verify-sshp-lines`, `wait-for-condition`, `release-gate`) plus golden files in `test/assets/output/` and a C fixture `test/assets/src/stdin-status.c`.

Coverage map (main):

| Test | What it pins down |
|---|---|
| test_00_usage | exit codes for -v, -h, no args, missing/dir/empty hosts file, bad `-m`/`--max-*` (0, garbage, negative, overflow, INT_MAX), `-g -j`, `-j -s`, `-j -a`, bad `-c`, dry runs from file/stdin/`-`, no trailing newline, host-line length good/bad |
| test_05_hosts | comments/blank lines, CRLF, rejections (empty, leading `-`, spaces, tabs, control chars), accepted destination forms |
| test_08_command | exact ssh argv order and quoting; 253/254 remote-arg and 126/127 `-o` limits |
| test_09_stdin | child stdin is `/dev/null`; works when fd 0 was closed (issue 32/33) |
| test_10_exec | exit codes in all three modes, `-a` output, line truncation at `--max-line-length 8`, join output golden, 200000-line output not truncated in line and group mode (issue 17), signal death gives exit 1 and `exited: 143` (issue 19), failed exec gives exit 1 with a single exec error and no duplicated debug header (issue 25) |
| test_11_output | `-s` prints nothing; `-t` prefix; `-e` output format golden |
| test_12_ansi | ANSI passthrough bytes; exact color bytes with `-c on` |
| test_15_concurrency | `-m 2` really caps concurrency, using FIFOs as gates |
| test_17_group | group-mode header and interleave golden output |
| test_20_signals | SIGUSR1 status text then SIGTERM gives exit 4; SIGTERM and SIGINT give exit 4; closed-output child doesn't block shutdown (issue 23) |

Not covered by any test (all **unverified at runtime**): `-g`/`-j` plus `-e`/`-d` interleaving, `-n -d` output, `-c auto`, `-t` on IPs or `user@`, the over-long comment line, SIGPIPE, join truncation at 8192, stdout buffering behavior, CR/CRLF in child output, UTF-8 truncation.

## 13. Known quirks, bugs, and doc/source mismatches

1. `process_data_join` compares `offset == opts.max_line_length` in its "pad with NUL" branch where `max_output_length` was clearly intended (main.c:1501). The branch is effectively dead (offset can only reach `max_output_length` through the first branch), and `fd_done_join` NUL-terminates anyway, so the observable effect is none.
2. Join and line truncation are silent; no marker is added. A truncated join result can falsely merge different hosts.
3. `-t` cuts at the first `.` anywhere in the destination, including `user@` forms and IP addresses (section 6).
4. Hosts-file lines over 253 chars are fatal even when they are comments or blank (section 3).
5. Group mode's header-on-host-change logic can print headers frequently under interleaving; there is no per-line prefix alternative in that mode.
6. README usage text says "ssh into a list of hosts passed on the command line" but no such input exists.
7. `-h` is lower priority than other validation errors (section 2).
8. `-d` hides the `-e` format when both are set.
9. In `v1.1.5`, group mode doesn't print a final newline after the last chunk if it lacked one (fixed on main, see delta).
10. `-p` is not validated (any string is forwarded); `-o` is not validated.
11. Child sees `-x` and later words as remote arguments once the first non-option word has been seen (documented only implicitly via the usage examples).
12. An `exec` failure is indistinguishable from a remote command exit 3 beyond the message text; exit 3 from sshp itself is reserved for sshp failures, but a child's 3 maps to sshp exit 1.
13. `CHANGES.md` history of fixes is informative about past failure modes worth designing against in Go: multiple signals crash (v1.1.1), segfault on join destroy (v1.0.2), truncated output over pipe buffer (issue 17), signal deaths counted as success (19), leading-dash and whitespace destinations (21, an argument-injection issue), blocking on child closing streams (23), forked child running parent handlers/flushing buffers (25), unchecked fdwatcher registration (27), lax number parsing (28), partial writes in group mode (29).

## 14. Post-v1.1.5 delta (`main` at d0df2a1, unreleased)

From `git diff v1.1.5 d0df2a1 -- src/main.c` (21 changed lines) and the commit log:

- Group mode ends with a newline if the last chunk lacked one: new `finish_group_mode()` (called after `main_loop` in `MODE_GROUP`). The golden `group-output.txt` reflects this.
- `main()` no longer closes `/dev/null` fd if `open` returned fd 0 (issue 32/33, closed stdin).
- No other behavior changes in `main.c` or `fdwatcher.*`. Everything else is tests, CI (adds FreeBSD 15.1 and illumos/OmniOS jobs), README (Homebrew `brew install bahamas10/tap/sshp` and AUR notes), Makefile (test fixture compilation), and `tools/style-check` replacing `tools/check`.

## 15. Release, packaging, CI

- Versioning: a manual `#define PROG_VERSION` in `main.c`, a `CHANGES.md` entry, a "bump version!" commit, and a git tag `vX.Y.Z` (git history: `e384617 bump version! v1.1.5`; tags `v1.1.1`..`v1.1.5` exist; earlier tags not enumerated here).
- Build: plain `Makefile`, `cc -Wall -Werror -Wextra -Wpedantic -O2` (Makefile:2). Targets: `sshp`, `man`, `all`, `clean`, `clean-man`, `clean-all`, `test`, `check`, `install`, `uninstall` (default `PREFIX=/usr/local`; installs `bin/sshp` and `man/man1/sshp.1`). Note `install` copies the checked-in `man/sshp.1`; the man page is generated from `man/sshp.md` with `md2man-roff` and the generated file is committed.
- CI (`.github/workflows/ci.yml` at the tag): one workflow on push to `main` and PRs, matrix `ubuntu-latest` + `macos-latest`, steps `make`, `make test`, `make check`. `FUNDING.yml` is only a template. No release workflow, no artifacts, no signing: **no release automation exists in the repo** (verified by file listing at the tag and at main).
- Distribution (stated in README on main, not independently verified): Homebrew tap `bahamas10/tap/sshp`, AUR packages `sshp` and `sshp-git`. Whether GitHub Releases are published for tags is **unverified** (not checked against the GitHub Releases API).
- Style gate: `tools/style-check` enforces no lines over 80 columns, no consecutive blank lines, no trailing whitespace, consistent tabs/spaces.
- Supported platforms: README says tested on Linux, illumos, macOS, FreeBSD; requires epoll or kqueue. Our scope is Linux and macOS only.

## 16. Open items for downstream tickets (not decisions)

- Likely cheap deviations for a Go rewrite, all currently silent or accidental upstream: add a visible truncation marker; make join comparison bytes-exact and not truncation-prone; bound `-t` trimming to real DNS names; honor `NO_COLOR`; make line mode streaming even when piped; per-line prefixes in group mode as an option; validate `-p`; return a distinct, documented exit code for "could not start child" vs "child failed".
- Behavior most worth preserving verbatim for users who may script around it: exit code meanings 0 to 4, `128+sig` mapping, `[host] line` prefixing and color assignment (stdout green, stderr red, host cyan), join-mode summary shape, `-m` default 50, fixed child-argv order, children getting empty stdin, SIGUSR1 status shape.
- Things this research could not settle without running the program (consider a quick manual run before locking a decision): stdio buffering when piped, `-t` on IPs, `--` and long-option-abbreviation handling, join truncation at the limit, SIGPIPE, behavior with a lingering grandchild holding the pipe.
