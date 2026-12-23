# sshp

A tool that runs one command over many hosts in parallel via the system `ssh` and presents each host's output.

## Language

**Target**:
One entry from the hosts input: the exact destination string handed to `ssh` (`host`, `user@host`, an IP, `ssh://…`).
_Avoid_: Host, destination, server

**Label**:
The display name shown for a Target in output prefixes, join lists and status lines. It is derived from the Target, optionally trimmed.
_Avoid_: Host name, prefix, display name

**Run**:
One invocation of sshp: one command executed against every Target in the hosts input.
_Avoid_: Job, batch

**Attempt**:
One execution of the command against a Target. A Target has more than one Attempt only when retries are enabled.
_Avoid_: Try, retry (as a noun)

**Output mode**:
How a Run presents Target output: line (prefixed per line), group (header when the producing Target changes), or join (identical outputs collapsed after all finish).
_Avoid_: Format, display mode

**Slot**:
One unit of the concurrency cap. A Target occupies a Slot from its first Attempt until it is finished, including any retries.
_Avoid_: Worker, thread, job

**Skipped**:
A Target that never started because the Run stopped launching new Targets (fail-fast or an interrupt). Skipped Targets are listed, not counted as failures.
_Avoid_: Cancelled, dropped
