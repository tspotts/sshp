# Coverage against upstream sshp's test map

Upstream sshp v1.1.5 (bahamas10/sshp, C) has ten test scripts. This page maps
every row of the upstream coverage map to a named test in this repo, or says
why the row no longer applies. The deviations are the ones decided in the
rewrite (see GLOSSARY.md and `docs/adr/`): no argument-count caps, no line or
host-line length limits, join output capped at 1 MiB with a `[truncated]`
marker, `-h` wins over other validation, `-t` is smarter, debug and status
output go to stderr, and signals shut the Run down gracefully.

Test locations: `internal/<pkg>` are unit and in-process tests (`internal/supervisor`
runs the supervisor against the Go `fakessh`), `test/e2e` drives the built `sshp`
binary, `cmd/sshp` tests `main` in-process. Names are test functions; `Name/sub`
is a subtest.

## Rows of the upstream coverage map

### test_00_usage: exit codes and option validation

| Upstream scenario | Test |
|---|---|
| `-v` prints the version, exit 0 | `cli.TestVersion`, `cmd/sshp.TestVersion`, `cmd/sshp.TestResolveVersion` (stamped, else build info, else `dev`), `cmd/sshp.TestVersionIsStamped` |
| `-h` prints usage, exit 0 (deviation: `-h` wins over every other validation error) | `cli.TestHelpWins`, `cli.TestHelpIsNotTakenFromValuesOrCommand`, `cmd/sshp.TestHelpPrintsUsageAndExitsZero`, `cli.TestUsageMentionsEveryFlag` |
| no arguments: exit 2 | `cli.TestUsageErrors/no_command`, `cmd/sshp.TestUsageErrorExitsTwoWithMessageOnStderr` |
| hosts file missing, a directory, empty | `cli.TestUsageErrors/{hosts_file_missing,hosts_file_is_a_directory,empty_hosts}`, `hosts.TestParseEmptyList`, `hosts.TestParseReadError` |
| bad `-m`: 0, garbage, negative, overflow | `cli.TestUsageErrors/max-jobs_*` |
| `-m` at INT_MAX is accepted | `cli.TestLimitsAcceptTheUpstreamMaximum` |
| bad `--max-output-length` (the upstream `--max-*` rows) | `cli.TestUsageErrors/max-output-length_*`, `e2e.TestMaxOutputLengthIsValidated` |
| `--max-line-length` | no longer applies: the option is dropped, lines are never cut (`e2e.TestLargeOutputIsHandledWithoutLoss`, `output.TestLinesKeepCarriageReturnsAndUTF8`) |
| `-g -j`, `-j -s`, `-j -a` conflict, exit 2 | `cli.TestUsageErrors/join_with_*`, `e2e.TestJoinConflictsExitTwoWithAMessage` |
| invalid `-c` (case sensitive), exit 2 | `cli.TestUsageErrors/{bad_color,color_is_case_sensitive}` |
| dry run from file, stdin, `-` | `cli.TestHostsFromFile`, `cli.TestHostsFromStdinWhenFileIsDash`, `cmd/sshp.TestDryRunPrintsMarkerAndRunsNothing`, `e2e.TestDryRunPrintsMarkerAndRunsNothing`, `e2e.TestJoinDryRunSkipsTheSummary` |
| hosts file without a trailing newline | `hosts.TestParseToleratesCRLFAndMissingFinalNewline` |
| host-line length good/bad (253/254 chars) | no longer applies: no length limit. Replaced by `hosts.TestParseAcceptsLongLines` (1 MiB entry and comment) and `e2e.TestLongCommentLinesInTheHostsFileAreIgnored` (2 MiB comments, file and stdin) |

### test_05_hosts

| Upstream scenario | Test |
|---|---|
| comments, blank lines, indented comments | `hosts.TestParseAcceptsAndOrders` |
| CRLF | `hosts.TestParseToleratesCRLFAndMissingFinalNewline`, `cli.TestHostsFromFile` |
| rejections: empty, leading `-`, spaces, tabs, control characters | `hosts.TestParseRejects` (leading dash, inner/trailing/leading space, tab, control char, stray CR, NUL, Unicode space, inline comment) |
| accepted destination forms, passed to ssh verbatim (`user@host`, IPv4, bracketed IPv6 even when invalid, `ssh://`, aliases) | `hosts.TestParsePassesDestinationFormsThroughVerbatim`, `hosts.TestParseAcceptsAndOrders` |
| duplicates run twice, order kept | `hosts.TestParseKeepsDuplicates`, `supervisor.TestSingleSlotRunsTargetsOneAtATimeInInputOrder`, `output.TestJoinKeepsDuplicateLabelsApart`, `supervisor.TestJoinModeSeparatesDuplicateTargets` |

### test_08_command: ssh argv

| Upstream scenario | Test |
|---|---|
| exact argv order: `[-o v]... [-q] [-i] [-l] [-p] host words` (ours adds `-o BatchMode=yes` after the user's `-o`s) | `supervisor.TestArgv`, `supervisor.TestArgvOrderAndBatchModePlacement`, `e2e.TestUserBatchModeIsPlacedBeforeTheDefault`, `e2e.TestRunsCommandOverTargetsAndPrefixesLabels`, `cli.TestFlagParsing/{ssh_passthrough,user_BatchMode_wins_by_coming_first}` |
| quoting: empty and spaced words stay single argv entries, nothing added | `supervisor.TestArgvKeepsEmptyAndSpacedWordsAsSingleEntries`, `supervisor.TestArgv` |
| words after the command are the command's (`-x ''` forwarded) | `cli.TestParsingStopsAtFirstNonOption`, `cli.TestDoubleDash` |
| 253/254 remote words and 126/127 `-o` limits | adjusted: the caps are dropped, so the boundaries and 1000 of each pass: `supervisor.TestArgvHasNoArgumentCaps`, `cli.TestRepeatedSSHFlagsAndLongCommandsAreNotCapped` (`-i` is also repeatable now, `cli.TestFlagParsing/ssh_passthrough`) |

### test_09_stdin

| Upstream scenario | Test |
|---|---|
| child stdin is `/dev/null` | `supervisor.TestStdinIsDevNull`, `e2e.TestChildStdinIsDevNullEvenWhenSshpReadsHostsFromStdin` |
| works when fd 0 was closed (issues 32, 33) | `e2e.TestChildStdinIsDevNullWhenSshpWasStartedWithStdinClosed` |

### test_10_exec

| Upstream scenario | Test |
|---|---|
| exit codes in line, group and join mode | `e2e.TestExitStatusInEveryOutputMode`, `e2e.TestExitStatusIsOneWhenAnyTargetFails`, `supervisor.TestNonZeroExitFailsTheRun`, `supervisor.TestExitCode` |
| `-a` output | `e2e.TestAnonymousHidesPrefix`, `e2e.TestGroupModeAnonymousHasNoHeaders`, `output.TestAnonymousHidesThePrefixOfChildOutputOnly`, `output.TestGroupModeAnonymousPrintsNoHeaders` |
| line truncation at `--max-line-length 8` | no longer applies (lines are printed whole, see test_00). The same idea, truncation at a small cap, is now the join cap: `output.TestJoinOutputCap`, `output.TestJoinTruncationNeverSplitsARune`, `output.TestJoinGroupsByTheFullStreamNotTheCappedBuffer`, `e2e.TestJoinOutputCap`, `e2e.TestJoinDefaultCapIsOneMiB`, `e2e.TestJoinGroupsByFullStreamPastTheCap` |
| join output golden | `output.TestJoinSummaryGolden`, `output.TestJoinSummaryColourGolden`, `e2e.TestJoinSummaryGolden`, `e2e.TestJoinSummaryColourGolden` |
| 200000 lines not truncated, line mode (issue 17) | `e2e.TestLargeOutputIsHandledWithoutLoss`, `supervisor.TestLargeOutputIsHandledWithoutLoss` |
| 200000 lines not truncated, group mode | `e2e.TestGroupModeLargeOutputIsHandledWithoutLoss` |
| death by signal gives exit 1 and `exited: 143` (issue 19) | `supervisor.TestChildKilledBySignalIsReportedAs128PlusSignalAndFails`, `e2e.TestChildKilledBySignalExitsOne`, `e2e.TestExitStatusInEveryOutputMode/*/killed_by_*` |
| failed exec: exit 1, one error, no duplicated debug header (issue 25) | upstream forks before exec, so a failed exec ran inside the child. Ours cannot duplicate anything: a missing program is found at startup (exit 3: `supervisor.TestMissingProgramIsAnErrorBeforeAnyAttempt`, `e2e.TestMissingSSHExitsThreeBeforeAnyAttempt`, `cmd/sshp.TestMissingSSHExitsThreeBeforeAnyOutput`); a spawn failure later is one Target failure, exit 1, one stderr line (`supervisor.TestSpawnFailureOfOneTargetIsATargetFailure`, `supervisor.TestRetrySpawnFailureIsRetriedAndRecovers`); the debug header is printed once (`cmd/sshp.TestDebugPrintsTheStartupSummaryToStderrAroundADryRun`, `e2e.TestDebugGoesToStderr`) |

### test_11_output

| Upstream scenario | Test |
|---|---|
| `-s` prints nothing from children | `e2e.TestSilentDiscardsChildOutputButKeepsExitLines`, `output.TestSilentDiscardsChildOutputButNotDiagnostics`, `output.TestGroupModeSilentPrintsNoHeadersEither` |
| `-t` prefix | `e2e.TestTrimShortensDNSNamesButNotIPsAndDropsUserAndScheme`, `e2e.TestTrimLabelsAppearInJoinAndExitLines`, `hosts.TestLabel`, `hosts.TestParseDerivesLabels` (deviation: see the gap table) |
| `-e` format golden (`[host] exited: 0 (TIME ms)`) | `e2e.TestExitCodesGolden`, `e2e.TestExitCodesPlainLine`, `output.TestExitLineFormat`, `output.TestExitLineColoursGolden` |

### test_12_ansi

| Upstream scenario | Test |
|---|---|
| ANSI escapes in child output pass through | `output.TestChildEscapeSequencesPassThroughUntouched` |
| exact colour bytes with `-c on` | `e2e.TestColourOnGolden`, `output.TestColourWrapsPrefixAndLine`, `output.TestColourIsPerStream`, `output.TestGroupModeColourGolden` |

### test_15_concurrency

| Upstream scenario | Test |
|---|---|
| `-m 2` really caps concurrency (FIFO gates upstream, fakessh gates here) | `e2e.TestConcurrencySlotsCapRunningTargets`, `supervisor.TestConcurrencyNeverExceedsSlotsAndTargetsStartInOrder`, `supervisor.TestConcurrencyChildThatClosesOutputButKeepsRunningKeepsItsSlot`, `supervisor.TestConcurrencyRetryKeepsItsSlot` |

### test_17_group

| Upstream scenario | Test |
|---|---|
| group header and interleave golden | `e2e.TestGroupModeGolden`, `e2e.TestGroupModeColourAndExitCodesGolden`, `output.TestGroupModePrintsHeaderOnEachChangeOfTarget`, `output.TestGroupModeStreamsKeepTheirOwnHeaders`, `e2e.TestConcurrencyGroupModeRunKeepsEachTargetsLinesUnderItsHeader` |

### test_20_signals

| Upstream scenario | Test |
|---|---|
| SIGUSR1 prints the status, the Run carries on (now on stderr) | `e2e.TestSignalStatusReportOnSIGUSR1` (and `e2e.TestSignalStatusReportOnSIGINFO` on darwin), `cmd/sshp.TestSignalSIGUSR1AsksForAStatusReport`, `supervisor.TestStatusReportsExactCountsAndElapsedTimes`, `output.TestStatusReportGoesToStderrInOneWrite` |
| SIGTERM and SIGINT exit 4 (ours: graceful, also SIGHUP, second signal forces) | `e2e.TestSignalFirstSignalTerminatesRunningTargetsListsSkippedAndExitsFour`, `e2e.TestSignalSecondSignalForceKillsAChildThatIgnoresSIGTERM`, `supervisor.TestSignalFirstInterruptTerminatesRunningTargetsAndSkipsTheRest`, `supervisor.TestSignalSecondSignalKillsEveryChildWithoutWaitingOutTheGrace`, `supervisor.TestSignalEscalatesToSIGKILLThreeSecondsAfterSIGTERMForAFakeThatIgnoresIt`, `cmd/sshp.TestSignalFirstShutdownSignalInterruptsAndLaterOnesForce` |
| a child that closed its output does not block shutdown (issue 23) | `supervisor.TestSignalChildThatClosedItsOutputDoesNotBlockShutdown` (closed output and a pipe held by a grandchild), `supervisor.TestConcurrencyLeakedPipeHolderDelaysTheRunByAboutTheDefaultWaitDelay`, `e2e.TestConcurrencyLeakedPipeHolderCannotWedgeTheRun` |

## Gaps upstream never verified

| Gap | Test |
|---|---|
| `-t` on IPs, with `user@`, `ssh://` stripping | `e2e.TestTrimShortensDNSNamesButNotIPsAndDropsUserAndScheme` (through the binary; ssh still receives the full destination), `e2e.TestTrimLabelsAppearInJoinAndExitLines`, `hosts.TestLabel` (the full rule table, including bracketed and IPv4-mapped IPv6) |
| `-c auto` | `e2e.TestColourAutoIsOnForATerminalAndOffForAFile` (a real pseudo-terminal on either stream), `e2e.TestColourOffAndAutoArePlainWhenPiped`, `cmd/sshp.TestColorFlagAndNoColor`, `output.TestIsTerminalIsFalseForEverythingButATerminal` |
| `NO_COLOR` | `e2e.TestColourAutoIsOnForATerminalAndOffForAFile` (alone, empty, beaten by explicit `-c on` and `-c auto`), `e2e.TestNoColourEnvironmentVariable`, `cli.TestColor`, `cmd/sshp.TestColorFlagAndNoColor` |
| CR and CRLF in child output | `e2e.TestCarriageReturnsAndUTF8PassThroughIntact`, `e2e.TestCarriageReturnsAndUTF8SurviveColour`, `output.TestLinesKeepCarriageReturnsAndUTF8`, `output.TestGroupModeKeepsCarriageReturnsAndEmptyLines` |
| UTF-8 in child output | the same tests, plus `output.TestJoinTruncationNeverSplitsARune` for the join cap |
| long comment lines in the hosts file | `e2e.TestLongCommentLinesInTheHostsFileAreIgnored`, `hosts.TestParseAcceptsLongLines` |
| line-mode flushing when stdout is a pipe | `e2e.TestLineModeFlushesPerLineWhenStdoutIsAPipe`, `output.TestEachLineIsOneWrite` |
| EPIPE on stdout | `e2e.TestSignalClosedStdoutEndsTheRunQuietlyWithExitFourAndNoChildrenLeft`, `supervisor.TestSignalEPIPEOnStdoutTerminatesChildrenSilentlyAndExitsFour`, `supervisor.TestStdoutWriteErrorIsARunError`, `output.TestWriteErrorCallbackFiresOnceWithTheFirstErrorWhileTheRunGoes` |
| `-g` and `-j` with `-e`, `-d`; `-n -d` | `e2e.TestGroupModeColourAndExitCodesGolden`, `e2e.TestExitStatusInEveryOutputMode`, `output.TestJoinStillShowsExitLinesWhenAsked`, `cmd/sshp.TestDebugPrintsTheStartupSummaryToStderrAroundADryRun` |
| join truncation | the cap tests listed under test_10 |

## Upstream's historical bugs, designed against

| Upstream bug | Test |
|---|---|
| multiple signals crash (v1.1.1) | `supervisor.TestSignalForceAfterTheChildrenAreGoneAndRepeatedSignalsAreHarmless` |
| truncated output over the pipe buffer | the 200000-line tests under test_10 |
| signal deaths counted as success (19) | see test_10 |
| leading-dash or whitespace destinations as argument injection (21) | `hosts.TestParseRejects` |
| blocking on a child that closes its streams (23) | see test_20 |
| partial writes in group mode (29) | `output.TestGroupModeHeaderAndLineAreOneWrite`, `output.TestEachLineIsOneWrite`, `supervisor.TestConcurrencyLinesFromConcurrentTargetsAreNeverSplitOrInterleaved` |
| lax number parsing (28) | `cli.TestUsageErrors/max-jobs_*` |

## Process hygiene

- Every test that starts children builds a `testutil.Env` (directly or through
  the supervisor test `harness`). Its cleanup fails the test and kills the
  process if any pid the fake recorded is still alive. Checked by walking the
  test functions: the only child-starting test without an Env was the real-ssh
  one (it has no fakessh pid to record).
- The e2e suite adds a second check, `guardProcessGroup`: every `sshp` it
  starts runs in its own process group, and the cleanup fails the test and
  kills the group if any process in it outlives the test. That covers sshp
  itself and the real `ssh`.
- Tests wait with gates and `testutil.WaitFor`, never fixed sleeps. The one
  exception is a stalled stdout: once the printer is parked in a write, nothing
  observable says the child has filled the 256-Event buffer behind it, so
  `stallPrinter` and `TestSignalSecondSignalEndsARunWhoseStdoutIsStalled` pause
  briefly (a margin, not a synchronisation). The fakessh `die` step also sleeps
  while its own signal is delivered.
- `test/release` covers `scripts/release-notes.sh` and the goreleaser and
  workflow config; `test/readme` checks the README against `-h` and the tree.
- CI repeats the concurrency and signal tests as a flake check
  (`just flake`, which runs
  `go test -race -count=20 -run 'TestConcurrency|TestSignal' ./...`).
- CI runs the test and flake jobs on ubuntu-latest and macos-latest, so the
  macOS-only files (SIGINFO) are compiled and tested on macOS. macOS runners
  are scarce and a job can time out or be cancelled; re-run it before
  assuming a real failure.
