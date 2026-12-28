# Code review

Review `mssi` against this document and the code. Correctness comes first:
prefer a small, clear, correct fix over a clever shortcut, and never trade
correctness for convenience. Consult published Go guidance (Effective Go, the
Google Go Style Guide, Go Code Review Comments), check common Go pitfalls,
preserve existing behavior unless the requested change explicitly changes it,
and never silently widen the scope.

Process:

1. Read the diff and the surrounding code, tests and documentation sections it
   affects. Verify behavior against the implementation, not comments or
   assumptions.
2. Report findings before editing, ordered by severity: correctness, crash,
   race, data loss or security issues first; behavior regressions, resource or
   memory leaks, unbounded growth and missing tests next; maintainability,
   clarity, style and documentation nits last. For each finding give
   `file:line`, a concrete failure scenario or evidence, and the smallest
   sensible fix. Do not bury correctness issues among style commentary.
3. Ask when intent is ambiguous or when a change affects persisted data,
   protocol behavior, compatibility or user-visible semantics.
4. Fix iteratively from correctness and foundational issues to simplification
   and style. Keep unrelated cleanup out of the change and re-run the relevant
   checks after edits.

Pay particular attention to:

- conciseness and behavior: match the relevant `docs/` pages, avoid speculative
  abstractions, hacks, hidden global state, duplicated logic, dead code and
  stale comments; check recent-change leftovers
- errors and boundaries: no silent failures, no panics on malformed, empty or
  truncated input, preserve useful error context, respect limits and caps
- concurrency and ownership: UI state is owned by the UI goroutine; background
  work posts through `updateQueue`; only link/MQTT I/O state is atomic; check
  races, shutdown paths and accidental cross-goroutine access
- persistence and history: JSON schema/key order/`omitempty`, atomic writes,
  permissions, caps, reload/trim/clear behavior, and explicit compatibility
  decisions; avoid accidental data loss
- protocol and state machines: framing and lengths, partial data, request
  tags and timeouts, dedupe/observer/repeat/scope transitions, drain and retry
  idempotence
- UI and terminal behavior: wrapping, narrow widths, right-aligned meta,
  dim/activity state, key handling and scroll behavior
- tests and documentation: add tests for changed behavior and edge cases,
  especially regressions; keep technical details in code comments and
  user-facing behavior in `docs/`, without duplicating comments

Verification before considering a review complete: `make fmt vet test`; also
`make race` and `make smoke` when touching concurrency, protocol, startup, UI
or persistence paths. Treat a cached test result as insufficient when the
change's impact is uncertain.

### Bigger changes

Every bigger change requires a full code review pass after implementation, before
the change is considered done. A change is bigger if it meets any of:

- changes persisted state (message history schema/JSON keys, state files or
  paths, config format, load/trim/clear behavior, compatibility decisions)
- changes the message lifecycle (delivery/ingestion, dedupe, meta fields,
  confirmation/dimming, send echoes, requests/replies, ACK handling, queue
  drain, retries, MQTT observers)
- changes protocol, connection or lifecycle code (transport/link framing,
  startup/shutdown, signals, instance locking, timeouts, companion commands)
- changes concurrency ownership (goroutines, locks, atomics, `updateQueue`, or
  which goroutine owns UI/link/MQTT state)
- changes shared UI behavior (input modes, key handling, rendering/layout/meta/
  wrapping, activity/dim state, or multiple slot types)
- changes build/release or public behavior (Makefile, config/CLI/environment
  defaults, dependencies, CI workflows, release process)
- is large even if locally contained: more than 2 production Go files touched,
  or more than ~100 changed production lines excluding tests, docs and
  generated files; pure mechanical renames with no behavior or schema change
  are excluded

The pass reviews the complete diff and affected surrounding code against this
guidance, reports and fixes findings iteratively, updates tests and
documentation, and re-runs the verification commands.

