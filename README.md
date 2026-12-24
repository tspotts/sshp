# sshp

A Go rewrite of [sshp](https://github.com/bahamas10/sshp) by Dave Eddy: run one command over many hosts in parallel, using the system `ssh`, and show each host's output as it arrives.

It is a port in spirit, not a drop-in replacement. The flags, the three output modes and the exit status meanings are upstream's; where this version deliberately differs, [Differences from upstream](#differences-from-upstream) says so. Terms such as Target, Label, Slot and Skipped are defined in [GLOSSARY.md](GLOSSARY.md).

## Install

No release has been tagged yet, so none of the routes below has anything to download. They are the routes that will work once the first release is cut.

- **Homebrew** (macOS): `brew install tspotts/sshp/sshp`. Use the qualified name. homebrew-core has its own `sshp` formula, for Dave Eddy's original, and it links the same `bin/sshp`, so only one of the two can be installed at a time.
- **GitHub Releases**: download the tarball for your OS and CPU (linux or darwin, amd64 or arm64) from the repository's GitHub Releases page, check it against the published checksums, and put `sshp` on your `PATH`. The macOS binary is not signed or notarized.
- **From source**: `go install github.com/tspotts/sshp/cmd/sshp@latest`. This needs a Go toolchain (the module declares Go 1.27).

sshp runs the `ssh` found on `PATH` (or the program named by `-x`), so OpenSSH must be installed. Only Linux and macOS are supported.

## Usage

```
sshp [options] command ...
```

The hosts come from a file (`-f`) or from stdin, one per line. Blank lines and lines whose first non-blank character is `#` are ignored; a leading UTF-8 byte-order mark is too. There are no inline comments. Each entry is a Target and is handed to `ssh` unchanged, so it may not start with `-` or contain whitespace or control characters (that includes trailing spaces), and an input with no entries is an error; both are usage errors (exit 2). Entries can be `host`, `user@host`, an IP address, `ssh://user@host:port` or a `~/.ssh/config` alias. Everything after the first word that is not an option, or after `--`, is the remote command.

```
sshp uname -v < hosts
sshp -m 3 -f hosts.txt pgrep -fl process
sshp -m 1 -f hosts.txt -g pkg-manager update
sshp -j -f hosts.txt cat /etc/os-release
```

There are three output modes. Line mode (the default) prefixes every line with the Target's Label. Group mode (`-g`) prints a header whenever the producing Target changes. Join mode (`-j`) waits for every Target and collapses identical output, listing the Labels that produced each distinct result; it cannot be combined with `-g`, `-s` or `-a`.

`sshp -h` is the reference for every option, and the only other documentation besides this file; there is no man page. Everything about connections (keys, agents, `ProxyJump`, `known_hosts`, `ControlMaster`, timeouts, keepalive) is `ssh`'s own behaviour, configured in `~/.ssh/config` or with `-o`.

### Exit status

| Status | Meaning |
|---|---|
| 0 | every Target succeeded (also `-n`, `-h` and `-v`) |
| 1 | a Target failed: non-zero exit, killed by a signal (shown as 128 plus the signal number), timed out, or could not be started |
| 2 | usage error |
| 3 | internal error: `ssh` not found, a failed write to the output other than a closed pipe, failing to create a child's pipes (also reported per Target as `failed to start ...: creating pipes: ...`) |
| 4 | the Run was interrupted |

When more than one applies, 3 wins over 4, and 4 wins over 1. Skipped Targets are listed but are not failures.

## Differences from upstream

The deliberate departures from sshp v1.1.5, and the additions. Anything not listed here is meant to behave as upstream does. The two design decisions behind the shape of the program are recorded as [ADR 0001](docs/adr/0001-shell-out-to-system-ssh.md) (shell out to the system `ssh`, as upstream does, rather than use a Go SSH library) and [ADR 0002](docs/adr/0002-children-share-sshp-process-group.md) (children share sshp's process group, which is why a prompt still works with `-o BatchMode=no -m 1` and why Ctrl-C reaches every `ssh` at once).

### Changed

- **`BatchMode=yes` by default.** sshp adds `-o BatchMode=yes` after your own `-o` options. `ssh` keeps the first value it sees for an option, so your own `-o BatchMode=...` wins. Prompts for passwords and host keys therefore fail at once instead of fighting over the terminal. To be prompted, run one Target at a time: `-o BatchMode=no -m 1`. Children also read stdin from `/dev/null`.
- **No silent truncation.** Upstream cut lines at `--max-line-length` and join-mode output at a fixed size without saying so. `--max-line-length` is gone: lines print whole. In join mode each Target's output (stdout and stderr merged, in the order written) is kept up to `--max-output-length` bytes, 1048576 (1 MiB) by default. Past that the output ends with a `[truncated]` line, and Targets are still grouped by a SHA-256 of the full output, so a difference beyond the cap still yields separate groups.
- **Line mode flushes every line**, even when stdout is a pipe. Upstream block-buffered there.
- **Fewer fixed limits.** `-i` may be repeated and there is no 256-argument cap. A hosts line may be any length, so a long comment is no longer an error.
- **`-t` is fixed.** The Label is derived from the Target: a leading `ssh://` and a leading `user@` are dropped, and a DNS name is cut at its first dot. IP literals (including bracketed IPv6) are never cut. `ssh` still receives the full Target; only the Label changes. Without `-t` the Label is the Target as written.
- **`-h` wins.** It prints usage to stdout and exits 0 whatever else is wrong with the command line, not only after everything else validated. Only options before the first command word (or `--`) are considered, so `sshp uname -h` still runs `uname -h` remotely.
- **`NO_COLOR` is honoured.** A non-empty `NO_COLOR` turns colour off, unless `-c` is given explicitly; an explicit `-c auto` counts as given and falls back to terminal detection. `-c on` and `-c off` always win.
- **Debug output (`-d`) goes to stderr**, not stdout.

### Added

- **`--timeout <duration>`** (for example `30s` or `2m`): a limit per Target, none by default. It applies to each Attempt, counted from when the `ssh` process starts, so time waiting for a Slot or sleeping before a retry does not count. At the limit sshp sends SIGTERM, then SIGKILL after 3s if `ssh` is still running. The Target counts as failed (exit 1), is reported as `timed out after <duration>` on stderr, and is never retried, because the remote command may already have run.
- **`--retries <n>`** (default 0) and **`--retry-delay <duration>`** (default `2s`). A Target is retried only when `ssh` exits with status 255 or cannot be started, never when the remote command fails with some other status. The delay doubles with each retry and is scaled randomly by 0.5 to 1.5. A retrying Target keeps its Slot. Every output mode announces each retry on stderr, for example `[web1] retrying (2/3): ssh exited 255`, meaning Attempt 2 of at most 3; join mode keeps only the last Attempt's output, and `-e` adds the Attempt count once there is more than one. Status 255 is also what a remote command that exits 255 returns through `ssh`, and the two cannot be told apart, so do not use `--retries` with commands that are unsafe to run twice.
- **`--fail-fast`**: once a Target has failed, with its retries used up (a timeout counts), no further Targets are started. Running ones finish, the ones never started are listed on stderr as Skipped (`[sshp] skipped 2 targets: web3, web4`), and the exit status is 1.
- **`--max-output-length <num>`**: see above.

### Signals

- A signal that was already ignored when sshp started stays ignored, for example the SIGINT of a background job (`sshp ... &`) or the SIGHUP under `nohup`; use SIGTERM there.
- The first SIGINT, SIGTERM or SIGHUP stops starting Targets, cancels pending retry delays, sends SIGTERM to every running `ssh`, prints what they still write, lists the Skipped Targets, and exits 4. sshp says so on stderr (`SIGINT received, terminating N running (signal again to force)`, N being the `ssh` processes still running, not ones that have exited and are only finishing their output). Child exits after that point are reported as interrupted, not as failures or retries. An `ssh` still running 3s after SIGTERM is sent SIGKILL.
- A second signal sends SIGKILL to everything left at once, without further draining, and exits 4.
- In join mode an interrupted Run prints `interrupted: M of N finished`, the finished groups, then separate lists of Targets that were still running and Targets that were skipped.
- A closed stdout (`sshp ... | head -1`) takes the same path as the first signal, silently, and exits 4.
- **Status report**: SIGUSR1 (and SIGINFO on macOS, which is Ctrl-T in a terminal) prints a status report to stderr and lets the Run continue: counts of pending, running, finished and failed Targets, then one line per running Target with its Label, Attempt number and elapsed time. It contains no pids. Upstream printed its report to stdout; stdout is now left for the command's output.

## Development

The repository has a `justfile` of the commands, and CI runs those same recipes, so local runs and CI cannot drift apart. Install [just](https://github.com/casey/just) with `brew install just`, then `just --list` shows the recipes and `just check` runs what CI's Lint and Test jobs do (tidy, vet, gofmt, golangci-lint, shellcheck, the tests with the race detector, and the darwin cross-compile). `just release-check` validates the release config with a snapshot build and publishes nothing; see [docs/releasing.md](docs/releasing.md).

## Licence

sshp is released under the MIT licence; see [LICENSE](LICENSE), which carries the copyright of this rewrite. Parts of it, the usage text and the wording of ported tests, derive from upstream sshp, which is MIT-licensed too: [NOTICE](NOTICE) reproduces Dave Eddy's copyright and permission notice, and must stay with any copy of the source.
