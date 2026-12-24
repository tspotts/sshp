package cli

// Usage is the text printed by -h. It is adapted from the usage text of
// sshp by Dave Eddy (see NOTICE).
const Usage = `sshp - parallel ssh with streaming output

USAGE:
    sshp [options] command ...

    The hosts to run on are read from a file (-f) or stdin, one per line.
    Blank lines and lines starting with '#' are ignored.

EXAMPLES:
    ssh into a list of hosts passed via stdin and get the output of uname -v.

      sshp uname -v < hosts

    ssh into the hosts in a file, limit max parallel connections to 3, and
    grab the output of pgrep.

      sshp -m 3 -f hosts.txt pgrep -fl process

    Upgrade packages on all hosts in the list one-by-one, grouping the output
    by host, with debugging output enabled.

      sshp -m 1 -f hosts.txt -d -g pkg-manager update

OPTIONS:
  -a, --anonymous            Hide hostname prefix, defaults to false.
  -c, --color <on|off|auto>  Set color output, defaults to auto (NO_COLOR is
                             honored unless -c is given).
  -d, --debug                Enable debug info (on stderr), defaults to false.
  -e, --exit-codes           Show command exit codes, defaults to false.
  -f, --file <file>          A file of hosts separated by newlines, defaults
                             to stdin.
  -g, --group                Group output by hostname (group mode).
  -h, --help                 Print this message and exit.
  -j, --join                 Join hosts together by output (join mode).
  -m, --max-jobs <num>       Max processes to run concurrently, defaults
                             to 50.
  -n, --dry-run              Don't actually execute subprocesses.
  -s, --silent               Silence all output subprocess stdio, defaults
                             to false.
  -t, --trim                 Trim hostnames (remove domain) on output,
                             defaults to false.
  -v, --version              Print the version number and exit.
  -x, --exec <prog>          Program to execute, defaults to ssh.

SSH OPTIONS (passed to ssh):
  -i, --identity <file>      Identity file, may be repeated.
  -l, --login <name>         Login name.
  -o, --option <key=value>   ssh option, may be repeated. BatchMode=yes is
                             added after yours, so prompts fail fast; pass
                             -o BatchMode=no -m 1 to be prompted.
  -p, --port <port>          Port.
  -q, --quiet                Quiet mode.

RUN CONTROL:
      --timeout <duration>       Per-host time limit such as 30s or 2m,
                                 defaults to none.
      --retries <num>            Retries per host after an ssh failure (exit
                                 255) or a failure to start, defaults to 0.
      --retry-delay <duration>   Delay before the first retry, doubling for
                                 each further retry, defaults to 2s.
      --fail-fast                After a host fails, start no new hosts.
      --max-output-length <num>  Bytes of output kept per host in join mode,
                                 defaults to 1048576.

Options end at the first non-option word, or at --; everything after is the
remote command.
`
