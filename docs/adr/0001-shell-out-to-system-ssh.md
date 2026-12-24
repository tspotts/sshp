---
status: accepted
---

# Shell out to the system `ssh` instead of a native Go SSH client

sshp-go runs each host's command by spawning the system `ssh` binary via `os/exec`, as upstream sshp does, rather than using `golang.org/x/crypto/ssh`. A native client gives only the protocol: `ssh_config` handling (only `Match all`/`host`, no ProxyJump logic), known_hosts prompting and writing, passphrases, handshake timeouts and keepalive would all be ours to build, and ControlMaster, PKCS#11 and FIDO would stay out of reach. Shelling out delegates all of that to OpenSSH and keeps behavior identical to the user's own `ssh`.

## Considered Options

- **Native `golang.org/x/crypto/ssh`**: no runtime dependency on `ssh`, real per-host timeouts and cancellation, in-process multiplexing. Rejected because the missing OpenSSH behavior above is a large, ongoing reimplementation cost. The findings are in the [native Go SSH research issue (#2)](https://github.com/tspotts/sshp/issues/2); the write-up lived on the throwaway branch `research/native-go-ssh`, not in this tree.
- **Hybrid (native default, `ssh` escape hatch)**: rejected as two transports to build and test for one tool.

## Consequences

- Requires an `ssh` binary on PATH (or an override program) at runtime.
- Per-host timeouts, keepalive and prompts are controlled through `ssh` options, not by sshp itself.
- Tests can stub `ssh` with a fake program, as upstream's tests do.
