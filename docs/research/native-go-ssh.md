# Research: how far can a native Go SSH client go for this use case?

Resolves the research question in tspotts/sshp#2 (child of map #1). Facts and primary-source links only; no recommendation.

Use case: run one command over many hosts in parallel, capture per-host stdout/stderr and exit status, cap concurrency, handle signals (SIGINT/SIGTERM/SIGUSR1), on Linux and macOS.

## Sources and versions examined

All code claims were checked by reading source at these pinned revisions (today is 2026-12-23).

| Source | Revision |
| --- | --- |
| `golang.org/x/crypto` | master [`9fdfd38`](https://github.com/golang/crypto/tree/9fdfd382df7f17deb32950432791f73cc86f1ffd) (2026-12-22); latest tag `v0.62.0` (2026-12-15). Its `go.mod` says `go 1.26.0`. |
| `github.com/kevinburke/ssh_config` | master [`bd15f5d`](https://github.com/kevinburke/ssh_config/tree/bd15f5d44042e84fa6a04fcb0f1d176fc804397f) (2026-05-04); latest tag `v1.6.0` |
| `github.com/skeema/knownhosts` | master [`01c277a`](https://github.com/skeema/knownhosts/tree/01c277a412369523933124436ab05c61ed262fe7) (2026-08-27); latest tag `v1.3.3` |
| OpenSSH docs and source | `openssh-portable` [`81a6355`](https://github.com/openssh/openssh-portable/tree/81a6355b175fc90f51e164728a111d925d8575c8) (2026-12-23). Rendered man page: <https://man.openbsd.org/ssh_config>. |
| Upstream sshp (C) | [`d0df2a1`](https://github.com/bahamas10/sshp/tree/d0df2a13b311b045c95614c542fdb54fb8c5de07) |
| macOS `ssh` | Local `ssh -V`: `OpenSSH_10.5p1, LibreSSL 3.3.6`; local `man ssh_config` |

Tool note: the line numbers below refer to these revisions.

## 0. What upstream sshp delegates to `ssh` today

- Upstream builds an `ssh` argv (`push_arguments("ssh", NULL)`), forwards `-i`, `-l`, `-o`, `-p`, `-q` to it, lets `-x` replace the program, then `fork`/`execvp`s it per host with stdio pipes. ([src/main.c](https://github.com/bahamas10/sshp/blob/d0df2a13b311b045c95614c542fdb54fb8c5de07/src/main.c) around lines 1950-1985, 2099, 1166-1230.)
- On SIGINT/SIGTERM upstream sends SIGTERM to each child process and exits 4 ([main.c ~157-184, 611](https://github.com/bahamas10/sshp/blob/d0df2a13b311b045c95614c542fdb54fb8c5de07/src/main.c)).
- So every `ssh_config` feature (Host/Match, ProxyJump, agent, known_hosts prompting, ControlMaster) is handled by the installed OpenSSH client for free. A native client has to supply each one itself or drop it.

## 1. What `golang.org/x/crypto/ssh` is

- A pure-Go implementation of the SSH client and server protocol (transport, auth, connection layer). Package docs: <https://pkg.go.dev/golang.org/x/crypto/ssh>. License: BSD-3-Clause.
- It has no `ssh_config` reader. Its `ClientConfig` takes explicit values only: `User`, `Auth []AuthMethod`, `HostKeyCallback`, `HostKeyAlgorithms`, `Timeout`, `BannerCallback`, `ClientVersion`, and `AuthCallback` ([client.go L306-358](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/client.go#L306-L358)).
- `HostKeyCallback` is mandatory. `NewClientConn` returns `ssh: must specify HostKeyCallback` if it is nil ([client.go L75-85](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/client.go#L75-L85)). The package does not read `~/.ssh/known_hosts` by default.
- Primitives that matter here:
  - `ssh.Dial(network, addr, cfg)` and `NewClientConn(net.Conn, addr, cfg)` (the latter lets you supply your own transport).
  - `Client.NewSession()`, then `Session.Run/Start/Wait`, `StdoutPipe/StderrPipe/StdinPipe`, `Setenv`, `RequestPty`, `Signal`.
  - `Client.Dial` / `DialContext` open a TCP channel through the SSH connection (direct-tcpip).
  - Exit status arrives as `*ssh.ExitError` (carries status and signal); `*ssh.ExitMissingError` is returned when the server sends no status ([session.go L296-308, L601-620](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/session.go)). Exit status delivery is itself only RECOMMENDED by [RFC 4254 6.10](https://www.rfc-editor.org/rfc/rfc4254.html#section-6.10).
- Many sessions can share one `ssh.Client`. This is the protocol's built-in multiplexing of channels over one connection ([RFC 4254 section 5](https://www.rfc-editor.org/rfc/rfc4254.html#section-5)).

### Protocol feature coverage (from source)

- Compression: only `none` is implemented (`var supportedCompressions = []string{compressionNone}`, [common.go L336](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/common.go#L336)). So `Compression yes` cannot be honored. `zlib@openssh.com` is an open issue: [golang/go#31369](https://github.com/golang/go/issues/31369).
- Default kex list (in preference order) in [common.go](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/common.go): `mlkem768x25519-sha256`, `ecdh-sha2-nistp384`, `ecdh-sha2-nistp521`, `diffie-hellman-group16-sha512`, `curve25519-sha256`, `ecdh-sha2-nistp256`, `diffie-hellman-group14-sha256`, `diffie-hellman-group14-sha1` (the last is tagged insecure but remains in the default list).
- Ciphers: AES-GCM (128/256), `chacha20-poly1305@openssh.com`, AES-CTR (128/192/256). CBC, 3DES and RC4 are only in the "insecure" lists.
- Host key algorithms: ed25519, ECDSA, rsa-sha2-256/512, `ssh-rsa` (insecure list), and OpenSSH certificate variants. DSA private keys are rejected ("DSA keys are not supported", `ParseDSAPrivateKey`).
- Algorithms [sshconf's README](https://github.com/Jamesits/sshconf) lists as recognized by OpenSSH but absent from x/crypto/ssh: `sntrup761x25519-sha512`, `diffie-hellman-group18-sha512`, `aes192-cbc`/`aes256-cbc`, the `umac-*` MACs, `hmac-sha1-etm@openssh.com`. A secondary source; x/crypto's own proposal for sntrup: [golang/go#84267](https://github.com/golang/go/issues/84267).
- `ssh_config` algorithm lists (`Ciphers`, `KexAlgorithms`, `MACs`, `HostKeyAlgorithms`) map to `ssh.Config.Ciphers/KeyExchanges/MACs` and `ClientConfig.HostKeyAlgorithms`. Unsupported names are dropped or rejected at handshake (`NewClientConn` filters `HostKeyAlgorithms` and fails with `ssh: no supported host key algorithms` if none remain).
- Minimum Go: x/crypto master and v0.62.0 both declare `go 1.26.0` in `go.mod`.
- Open issues of note (checked 2026-12-23):
  - [#84167](https://github.com/golang/go/issues/84167): `NewClientConn` leaks two goroutines per connection when a malicious server queues 17+ packets after a failed auth.
  - [#82664](https://github.com/golang/go/issues/82664): proposal to add `TransportReadyCallback` to `ClientConfig`.

## 2. `~/.ssh/config` parsing

### OpenSSH semantics to reproduce ([ssh_config(5)](https://github.com/openssh/openssh-portable/blob/81a6355b175fc90f51e164728a111d925d8575c8/ssh_config.5))

- Sources, in order: command-line options, `~/.ssh/config`, `/etc/ssh/ssh_config`. "For each configuration directive, the first specified value will be used", unless noted. `IdentityFile` is additive across directives.
- `Host` takes space-separated patterns with `!` negation. A negated match that hits disqualifies the whole `Host` line.
- `Match` criteria: `canonical`, `final`, `exec`, `localnetwork`, `host`, `originalhost`, `tagged`, `command`, `user`, `localuser`, `version`, and `all`. `canonical`/`final` trigger an extra config pass. `Match exec` runs a shell command.
- Token expansion (`%h %p %r %n %C %d %i %j %k %L %l` and others) applies to `IdentityFile`, `ControlPath`, `UserKnownHostsFile`, `ProxyCommand`, `User`, `IdentityAgent` and more. "Tokens are expanded without quoting or escaping of shell characters."
- `~` and `${ENV}` expansion, `Include` (globs, relative paths), and `CanonicalizeHostname` (which changes the name `Host` matches against) are also part of resolution.
- `HostName` rewrites the target; the alias on the command line is what `Host` patterns match and what `%n` expands to.

### `github.com/kevinburke/ssh_config` (MIT; 480 stars; last push 2026-05-04; no GitHub "release" objects but tags `v1.6.0` etc.)

- Designed "to be used with x/crypto/ssh" ([README](https://github.com/kevinburke/ssh_config/blob/bd15f5d44042e84fa6a04fcb0f1d176fc804397f/README.md)). API: `Get`, `GetAll`, `GetStrict`, `GetAllStrict`, `Decode`, `UserSettings` (reads `~/.ssh/config`, falls back to `/etc/ssh/ssh_config`). Parser preserves comments for round-tripping.
- Returns raw values by keyword. I ran it against a sample config and confirmed:
  - `ProxyJump bastion`, `HostName %h.example.com`, `ControlPath ~/.ssh/cm-%C`, `IdentityFile ~/.ssh/a` plus `~/.ssh/b` come back verbatim.
  - There is no token expansion, no `~` expansion in values, no ProxyJump/ProxyCommand interpretation. `grep` finds no `%h`-style handling in the package.
  - Unknown keywords parse without error. Per its README, `Get` returns a built-in default for some keywords when the config has no value.
- `Host` patterns are matched against the alias you pass in; negation (`!`) is implemented ([config.go L547-570](https://github.com/kevinburke/ssh_config/blob/bd15f5d44042e84fa6a04fcb0f1d176fc804397f/config.go#L547-L570)).
- `Match` support is partial, and the docs disagree with the code:
  - README says "the `Match` directive is currently unsupported."
  - CHANGELOG 1.5 says "Most of the Match spec is implemented, including `Match host`, `Match originalhost`, `Match user`, `Match localuser`, and `Match all`."
  - The parser at both `v1.6.0` and master handles only `Match all` and `Match host`. Test run, same results:
    - `Match user deploy`: parse error `unsupported Match criterion "user"`.
    - `Match originalhost web*`: parse error.
    - `Match canonical host web*`: parse error.
    - `Match exec`: parse error "Match Exec is not supported" (deliberate, for safety against running commands from an untrusted config; [parser.go L225-233](https://github.com/kevinburke/ssh_config/blob/bd15f5d44042e84fa6a04fcb0f1d176fc804397f/parser.go#L225-L233)).
    - `Match host web*`: works.
  - A parse error fails the whole file load (`UserSettings.IgnoreErrors` governs whether `Get` returns an error or an empty string).
- `Include` is supported, with a depth limit of 5 ([config.go L702-706](https://github.com/kevinburke/ssh_config/blob/bd15f5d44042e84fa6a04fcb0f1d176fc804397f/config.go#L702-L706)).
- Defaults table: v1.7 "unreleased" updates defaults to current openssh-portable ([CHANGELOG.md](https://github.com/kevinburke/ssh_config/blob/bd15f5d44042e84fa6a04fcb0f1d176fc804397f/CHANGELOG.md)).

### Other Go ssh_config libraries found (GitHub API, 2026-12-23)

- [`mikkeloscar/sshconfig`](https://github.com/mikkeloscar/sshconfig): GPL-3.0; last push 2025-03-13. README: only `Host, HostName, User, Port, IdentityFile, IdentityAgent, HostKeyAlgorithms, ProxyCommand, ProxyJump, LocalForward, RemoteForward, DynamicForward, Ciphers, MACs` are implemented.
- [`Jamesits/sshconf`](https://github.com/Jamesits/sshconf): MIT; 1 star; last push 2026-12-11. Its README labels the project status "Premature" and "100% AI Code". Aims to feed ssh_config into x/crypto/ssh. I did not evaluate its Match or ProxyJump behavior.
- `dullgiulio/sshconfig`, `xenoscopic/ssh_config`, `petems/go-sshconfig`: found in search; last pushes 2016, 2019, 2024-12. Not evaluated.

## 3. ProxyJump and ProxyCommand

### OpenSSH

- `ProxyJump`: comma-separated hops (`[user@]host[:port]` or an ssh URI), visited in order. OpenSSH connects to the first hop and uses TCP forwarding to reach the next. Configuration of the destination "is not generally applied to jump hosts"; per-hop config must come from `~/.ssh/config`. `none` disables. `ProxyJump` and `ProxyCommand` compete: whichever appears first wins.
- `ProxyCommand`: command run by the user's shell with `exec`, tokens expanded; it must speak SSH on stdin/stdout. Host key management uses `HostName`. `CheckHostIP` is not available through a proxy command.

### x/crypto/ssh

- The package supplies no `ProxyJump` or `ProxyCommand` handling. Building blocks:
  - `ssh.Client.Dial("tcp", target)` returns a `net.Conn` through the jump host; passing it to `ssh.NewClientConn` gives a second-level client ([tcpip.go](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/tcpip.go)). `Client.DialContext` honors a context only until the dial completes ([tcpip.go L373-407](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/tcpip.go#L373-L407)).
  - `NewClientConn` accepts any `net.Conn`, so a `ProxyCommand` subprocess's stdin/stdout can be wrapped as a `net.Conn` (this requires `os/exec`).
- Each hop needs its own `ClientConfig` (user, auth, host key check), derived from config for that hop.
- No third-party Go library was found in this research that resolves `ProxyJump` chains from `ssh_config` into x/crypto clients. [`appleboy/easyssh-proxy`](https://github.com/appleboy/easyssh-proxy) (MIT; 348 stars) and [`melbahja/goph`](https://github.com/melbahja/goph) (MIT; 2041 stars) are x/crypto wrappers; I did not read their jump-host support.

## 4. ssh-agent

- `golang.org/x/crypto/ssh/agent` implements the agent protocol, client and server. Its package doc says it implements [RFC 9987](https://www.rfc-editor.org/info/rfc9987/) (Proposed Standard, May 2026) ([agent/client.go header](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/agent/client.go#L5-L25)). Docs: <https://pkg.go.dev/golang.org/x/crypto/ssh/agent>.
- Client: `agent.NewClient(rw io.ReadWriter) ExtendedAgent` over a connection you dial (the example dials `$SSH_AUTH_SOCK`, [example_test.go](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/agent/example_test.go)). `Signers()` returns `[]ssh.Signer` that sign via the agent; plug into `ssh.PublicKeysCallback(agent.Signers)`. `ExtendedAgent` adds `SignWithFlags` (RSA SHA-2 flags) and `Extension`.
- Not provided by the package: reading `SSH_AUTH_SOCK` or `IdentityAgent` for you, `IdentitiesOnly` filtering, `AddKeysToAgent` automation. You can add keys with `agent.Add(AddedKey{...})`. `IdentityAgent` rules (`none`, `SSH_AUTH_SOCK`, `$VAR`, tokens, `~`) are in ssh_config(5).
- `IdentityFile` may name a public key file to select an agent-held key when the private key is not local (ssh_config(5)); matching an agent key to a `.pub` file is caller logic.
- macOS: `UseKeychain` is an Apple-patched OpenSSH option, documented in Apple's shipped `man ssh_config` ("On macOS, specifies whether the system should search for passphrases in the user's keychain ... default is no"). It is not in upstream `ssh_config.5`. `kevinburke/ssh_config` lists it as a known keyword (default `no`, [validators.go L46, L184](https://github.com/kevinburke/ssh_config/blob/bd15f5d44042e84fa6a04fcb0f1d176fc804397f/validators.go)); I found no Go-side Keychain reader in the x/crypto packages.

## 5. Key formats and passphrases

All in [keys.go](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/keys.go#L1165-L1290):

- `ParsePrivateKey` / `ParseRawPrivateKey` support RSA, ECDSA and Ed25519 in PKCS#1, PKCS#8, OpenSSL (`EC PRIVATE KEY`) and OpenSSH formats (plus composite keys).
- Encrypted key without passphrase: returns `*ssh.PassphraseMissingError` (for OpenSSH-format keys it may carry the public key). Retry with `ParsePrivateKeyWithPassphrase`. A wrong passphrase gives `x509.IncorrectPasswordError` for PEM-encrypted keys.
- Encrypted OpenSSH-format keys (`OPENSSH PRIVATE KEY`): only KDF `bcrypt`, only ciphers `aes256-ctr` and `aes256-cbc`; anything else errors (`unknown cipher ... only supports "aes256-ctr" or "aes256-cbc"`). bcrypt rounds are capped at 2048 ([keys.go L1302-1362](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/keys.go#L1302-L1362)).
- Legacy PEM encryption (`Proc-Type: 4,ENCRYPTED`) is supported only for `RSA PRIVATE KEY` and `EC PRIVATE KEY`. PKCS#8 encrypted (`ENCRYPTED PRIVATE KEY`) falls to `unsupported key type`.
- DSA: always an error.
- Security keys: `sk-ssh-ed25519@openssh.com` and `sk-ecdsa-sha2-nistp256@openssh.com` public-key types, certificate variants and signature verification exist in `keys.go`. I found no code in the package that talks to a FIDO authenticator or implements `SecurityKeyProvider`/`PKCS11Provider`. Agent-held sk keys sign via the agent.
- Certificates: `ssh.NewCertSigner(cert, signer)` ([certs.go L280](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/certs.go#L280)). Loading `<IdentityFile>-cert.pub` and `CertificateFile` is caller logic.
- The package has no passphrase prompt. Prompting is caller logic; the usual helper is `golang.org/x/term` (`ReadPassword`), and OpenSSH's `SSH_ASKPASS` handling is not provided. With many concurrent hosts, a single passphrase prompt per key needs caller-side serialization.
- Other auth methods in [client_auth.go](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/client_auth.go): `Password`, `PasswordCallback`, `KeyboardInteractive` ([RFC 4256](https://www.rfc-editor.org/rfc/rfc4256.html)), `PublicKeys`, `PublicKeysCallback`, `RetryableAuthMethod`, `GSSAPIWithMICAuthMethod` (needs a caller-supplied `GSSAPIClient`). `ClientConfig.AuthCallback` selects methods dynamically (cap 64 attempts). `PreferredAuthentications` ordering is caller logic.
- Optional helper library [`ScaleFT/sshkeys`](https://github.com/ScaleFT/sshkeys) (Apache-2.0; last push 2025-03-03): "utilities for parsing and marshaling OpenSSH Key formats". I did not evaluate which formats it adds beyond x/crypto.

## 6. known_hosts and host-key prompting

### OpenSSH behavior ([ssh_config(5)](https://github.com/openssh/openssh-portable/blob/81a6355b175fc90f51e164728a111d925d8575c8/ssh_config.5))

- `UserKnownHostsFile` (default `~/.ssh/known_hosts ~/.ssh/known_hosts2`), `GlobalKnownHostsFile` (default `/etc/ssh/ssh_known_hosts{,2}`), `HashKnownHosts` (default `no`), `VerifyHostKeyDNS` (SSHFP), `KnownHostsCommand`, `CheckHostIP`.
- `StrictHostKeyChecking`: `yes` (never add, refuse changed keys), `accept-new` (add new, refuse changed), `no`/`off` (add new, allow changed "subject to some restrictions"), `ask` (default; prompts).

### x/crypto/ssh/knownhosts ([source](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/knownhosts/knownhosts.go), [docs](https://pkg.go.dev/golang.org/x/crypto/ssh/knownhosts))

- `knownhosts.New(files...)` returns an `ssh.HostKeyCallback`. It handles plain, wildcard, negated and hashed (`|1|salt|hash`) host entries, `@cert-authority` and `@revoked` markers. Lines that fail to parse are skipped; an error is returned only if a file has invalid lines and no valid ones.
- Unknown host: callback returns `*knownhosts.KeyError` with empty `Want`. Changed key: `KeyError` with non-empty `Want` ("can signify a MITM attack"). Revoked: `*RevokedError`. The doc comment says interactive applications "can offer an interactive prompt".
- It does not prompt, does not write. Helpers `Line`, `Normalize` and `HashHostname` exist so you can append a line yourself; adding entries and file locking are caller logic. `New` takes file paths, so a missing `known_hosts` file is an `os.Open` error you must handle.
- Known gaps (open issues):
  - [#29286](https://github.com/golang/go/issues/29286) (open): the client requires the server's first host key to match; knownhosts doesn't expose which key types it holds, so a host whose known entry is a different key type fails unless you set `HostKeyAlgorithms` yourself.
  - [#52056](https://github.com/golang/go/issues/52056) (open): `*` wildcard entries do not match non-22 ports like OpenSSH.
  - [#83660](https://github.com/golang/go/issues/83660) (open): `@cert-authority` key accepted as a plain host key.
  - [#79726](https://github.com/golang/go/issues/79726) (open): `wildcardMatch` is inefficient.
  - [#84271](https://github.com/golang/go/issues/84271) (open proposal): add a `HostKeyError` type.

### `github.com/skeema/knownhosts` (Apache-2.0; 40 stars; last push 2026-08-27)

- A "thin wrapper" over x/crypto knownhosts ([README](https://github.com/skeema/knownhosts/blob/01c277a412369523933124436ab05c61ed262fe7/README.md)). Adds:
  - `HostKeyAlgorithms(hostWithPort)` to populate `ClientConfig.HostKeyAlgorithms` from known_hosts entries (works around #29286, including cert algorithms when using `NewDB`).
  - Wildcard matching regardless of port (works around #52056; needs the `NewDB` constructor, which re-reads the file).
  - `IsHostKeyChanged(err)` and `IsHostUnknown(err)`.
  - `WriteKnownHost(w, hostname, remote, key)` and `WriteKnownHostCA` for appending entries.
- README says its code mimics `StrictHostKeyChecking=no|ask` by composing these helpers; the prompt/accept policy is still the caller's.
- Concurrency note: x/crypto docs say HostKeyCallback calls for different connections that share a `ClientConfig` "may run concurrently" ([client.go L238-245](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/client.go#L238-L245)). With N hosts running in parallel, prompting and file appends for unknown hosts need caller-side serialization. This is a consequence of that sentence, not something the libraries document.

## 7. ControlMaster / multiplexing

- OpenSSH: `ControlMaster` (`yes`, `ask`, `auto`, `autoask`, `no`), `ControlPath` (tokens; recommended to include `%h %p %r` or `%C`), `ControlPersist` (`no` default; `yes`/0 means background indefinitely; a time means idle timeout). Clients using `ControlMaster no` reuse an existing master and "fall back to connecting normally if the control socket does not exist" ([ssh_config(5)](https://github.com/openssh/openssh-portable/blob/81a6355b175fc90f51e164728a111d925d8575c8/ssh_config.5)). Protocol: [PROTOCOL.mux](https://github.com/openssh/openssh-portable/blob/81a6355b175fc90f51e164728a111d925d8575c8/PROTOCOL.mux) (version 4; "passenger" mode passes stdio file descriptors over the socket, "proxy" mode turns the socket into an SSH connection-protocol stream).
- x/crypto/ssh: `ssh.NewControlClientConn(c net.Conn)` was added between v0.50.0 and v0.55.0 (present at v0.55.0 and later; absent at v0.40.0 and v0.50.0, checked via the GitHub contents API for `ssh/control.go`). It:
  - connects to an existing OpenSSH ControlMaster in proxy mode (MUX_C_PROXY; "this package only implements the client side of the multiplexing protocol"),
  - requires a Unix-domain socket you dial, with a warning that passing a TCP conn "will result in plaintext data leakage",
  - requires you to service the returned request/channel channels ([client.go L105-131](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/client.go#L105-L131), [control.go](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/control.go)).
  - There is a related open test-flake issue [#79727](https://github.com/golang/go/issues/79727).
- x/crypto cannot act as a ControlMaster listener for OpenSSH clients; no such code exists in the package. To reuse a master you must have an `ssh` process running as master (spawned elsewhere); that is an `os/exec` dependency again.
- A native client gets channel multiplexing inside its own process: one `ssh.Client` can serve many sessions. For "one command per host", there is nothing to share across hosts, so `ControlMaster` only matters across separate sshp invocations (a persistent master would need `ControlPersist`).

## 8. Per-host timeouts, keepalive and cancellation

- `ClientConfig.Timeout`: "the maximum amount of time for the TCP connection to establish" ([client.go L348-351](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/client.go#L348-L351)); `Dial` passes it to `net.DialTimeout` (L221). It does not bound the SSH handshake or auth. OpenSSH's `ConnectTimeout` "is applied both to establishing the connection and to performing the initial SSH protocol handshake and key exchange" ([ssh_config(5)](https://github.com/openssh/openssh-portable/blob/81a6355b175fc90f51e164728a111d925d8575c8/ssh_config.5)). I found no `SetDeadline` call in the non-test ssh package source, so a handshake over a stalled server blocks unless the caller bounds the `net.Conn` it passes to `NewClientConn` (e.g. via `net.Conn.SetDeadline` or closing it).
- `ConnectionAttempts` (default 1; one try per second) has no equivalent; retry is caller logic.
- Keepalive: no `ServerAliveInterval`/`ServerAliveCountMax` equivalent. OpenSSH implements keepalive as a global request `keepalive@openssh.com` with reply wanted ([clientloop.c L511](https://github.com/openssh/openssh-portable/blob/81a6355b175fc90f51e164728a111d925d8575c8/clientloop.c#L511)). In Go that is `Conn.SendRequest("keepalive@openssh.com", true, nil)` on a timer, and closing the conn on failure ([connection.go L53-56](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/connection.go#L53-L56)).
- No `context.Context` on `Session.Run/Wait/Start` ([session.go](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/session.go)); only `Client.DialContext` takes one, and "once successfully connected, any expiration of the context will not affect the connection". A per-command timeout means closing the `Session` or `Client` from another goroutine.
- Remote-command termination:
  - `Session.Signal(sig)` sends an SSH `signal` channel request with want-reply FALSE ([session.go L257-268](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/session.go#L257-L268)). [RFC 4254 6.9](https://www.rfc-editor.org/rfc/rfc4254.html#section-6.9): "Some systems may not implement signals, in which case they SHOULD ignore this message"; allowed names are `ABRT ALRM FPE HUP ILL INT KILL PIPE QUIT SEGV TERM USR1 USR2`.
  - OpenSSH sshd handles `signal`: `killpg(s->pid, sig)` for the session, and refuses it for forced-command and subsystem sessions ([session.c L2117-2159](https://github.com/openssh/openssh-portable/blob/81a6355b175fc90f51e164728a111d925d8575c8/session.c#L2117-L2159)). Other servers may ignore it. With no reply, the client cannot learn whether it worked.
  - I did not verify what happens to a remote process when the channel or connection is closed without a signal (no PTY case); that depends on server and process behavior.
- Resource use: one goroutine set and one TCP socket per host connection; issue [#84167](https://github.com/golang/go/issues/84167) above is the only goroutine-leak report I found in the handshake path.

## 9. Output and stdio

- `Session.Stdout`/`Stderr` are `io.Writer` fields; `StdoutPipe`/`StderrPipe` return `io.Reader`. Stderr travels as channel extended data ([RFC 4254 5.2](https://www.rfc-editor.org/rfc/rfc4254.html#section-5.2)), separate from stdout, so per-stream line splitting is straightforward.
- A pty is only allocated if `RequestPty` is called ([RFC 4254 6.2](https://www.rfc-editor.org/rfc/rfc4254.html#section-6.2)). Upstream sshp pipes stdout and stderr separately and opens `/dev/null` to replace stdin (main.c).
- Environment: `Session.Setenv` sends `env` requests; servers accept only what `AcceptEnv` allows (sshd_config; not read here).

## 10. Test seams

- `x/crypto/ssh` includes a server implementation (`NewServerConn`, [server.go L361](https://github.com/golang/crypto/blob/9fdfd382df7f17deb32950432791f73cc86f1ffd/ssh/server.go#L361)), so an in-process fake SSH server over `net.Pipe`/loopback is possible without any other dependency. The package's own tests do this.
- [`gliderlabs/ssh`](https://github.com/gliderlabs/ssh): BSD-3-Clause; 4203 stars; last push 2025-01-27; a higher-level server API on top of x/crypto/ssh. I did not read it.

## 11. Gap summary: what you gain and what must be reimplemented

Provided by OpenSSH today, provided by native Go libraries, or caller logic:

| Concern | `ssh` subprocess | x/crypto/ssh alone | With ssh_config + knownhosts libs |
| --- | --- | --- | --- |
| `Host` patterns, `HostName`, `User`, `Port`, `IdentityFile` | full | none | `kevinburke/ssh_config` returns raw values; no token or `~` expansion; caller applies them |
| `Match` | full (11 criteria plus `all`) | none | only `all`, `host`; others fail the file parse; `exec` deliberately rejected |
| `Include`, tokens, `~`, env expansion | full | none | `Include` yes (depth 5); tokens and `~` in values: caller |
| ProxyJump / ProxyCommand | full | primitives (`Client.Dial` + `NewClientConn`) | not provided; caller builds chain; ProxyCommand needs `os/exec` |
| ssh-agent | full (`IdentityAgent`, `AddKeysToAgent`, `IdentitiesOnly`) | `ssh/agent` client | caller handles socket choice and filtering |
| Key formats / passphrase | full (all `ssh-keygen` ciphers, PKCS#11, FIDO) | RSA/ECDSA/Ed25519; OpenSSH keys with aes256-ctr/cbc + bcrypt only; no PKCS#11/FIDO | prompt is caller logic |
| known_hosts, StrictHostKeyChecking | full | `ssh/knownhosts` lookup only; no prompt, no write | `skeema/knownhosts` adds algorithm ordering, wildcard-port fix, error classification, entry writing; policy and locking are caller logic |
| ControlMaster | full | client of an existing master only (`NewControlClientConn`) | n/a |
| Compression | yes | no | n/a |
| ConnectTimeout | TCP + handshake | TCP only | caller bounds handshake |
| ServerAlive*, retries | yes | no | caller |
| Per-command cancellation | process signals / kill | `Session.Signal` (best-effort), `Close` | caller |
| Algorithm coverage | full OpenSSH set | subset (no zlib, sntrup761, or umac; CBC/3DES/RC4 only via `Insecure*` opt-in) | n/a |
| Runtime dependency | `ssh` binary on PATH | none (static Go binary); needs Go 1.26 to build against current x/crypto | none beyond Go modules |

## 12. Not verified in this pass

- Behavior of any wrapper library (`goph`, `easyssh-proxy`) on jump hosts.
- `sshd_config` `MaxStartups` and similar server-side limits on N parallel handshakes.
- Whether ProxyCommand/ProxyJump hops reuse OpenSSH's `known_hosts` identically to direct connections (spec says host key management uses `HostName`; jump hosts use their own entries).
- Performance or memory of N concurrent `ssh.Client`s vs N `ssh` subprocesses (no measurements were taken).
- Behavior on older Go toolchains (the `go 1.26.0` requirement is from `go.mod` only; older x/crypto tags were not read).
