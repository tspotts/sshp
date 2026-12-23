---
status: accepted
---

# Children share sshp's process group

sshp-go spawns each `ssh` child without `Setpgid`, so every child stays in sshp's own process group, as upstream does. A terminal Ctrl-C therefore reaches every `ssh` directly, and sshp signals only each child's pid. Giving each child its own group would let sshp control signal delivery and kill whole process trees, but a background group that reads `/dev/tty` gets SIGTTIN. That would break the documented prompt escape hatch (`-o BatchMode=no -m 1`) chosen in the keep/change/add decision.

## Considered Options

- **`Setpgid` per child**: sshp fully controls signal delivery and can kill a `ProxyCommand` tree. Rejected because `ssh` prompts for passwords and host-key confirmation would stop on SIGTTIN, and it adds terminal job-control edge cases.

## Consequences

- On a terminal Ctrl-C, children receive SIGINT at the same time as sshp. Once shutdown has begun, their exits are reported as interrupted, not as failures or retries.
- Shutdown sends SIGTERM to each `ssh` pid, then SIGKILL after a fixed 3s, and relies on `ssh` to clean up its own `ProxyCommand`.
- A non-terminal `kill <sshp-pid>` reaches only sshp, so sshp must forward the signal itself.
