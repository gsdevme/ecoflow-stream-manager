---
name: effective-go
description: Use when writing or reviewing idiomatic Go in this repo — package boundaries, accept-interfaces/return-structs, error wrapping, context propagation, concurrency, zero-value design, table tests.
---

# Effective Go (project conventions)

Idioms this codebase follows. When in doubt, prefer the smaller, more boring
option.

## Package & API design

- **Accept interfaces, return structs.** Constructors return concrete
  `*Client`; functions take narrow interfaces (e.g. `Transport`, `Publisher`)
  so tests substitute fakes.
- Define interfaces **where they are consumed**, not where implemented: e.g.
  a `Publisher` interface lives with the `publisher` package that uses it, not
  with the MQTT backend (such as autopaho) that implements it.
- Keep interfaces small (1–3 methods). A one-method interface is often ideal.
- Exported identifiers get doc comments starting with the identifier name.
- Package names are short, lower-case, no underscores; the name is part of
  the API (`publisher.Client`, not `publisher.PublisherClient`).

## Errors

- Wrap with context: `fmt.Errorf("publish %s: %w", topic, err)`. Keep the
  wrapped chain so callers can `errors.Is`/`errors.As`.
- Define sentinel errors for branchable conditions (e.g. `ErrTimeout`,
  `ErrNotConnected`). Compare with `errors.Is`.
- Don't log-and-return the same error; do one. Log at the top; return below.
- Never `panic` for expected failures (a timeout, a dropped connection, a
  malformed payload).

## Context

- First parameter is `ctx context.Context` for anything doing I/O.
- Propagate it into every outbound call (for HTTP,
  `http.NewRequestWithContext`).
- Derive per-attempt deadlines with `context.WithTimeout`; always
  `defer cancel()`.
- Select on `ctx.Done()` in long-running loops for prompt shutdown.

## Concurrency

- Prefer a single owner goroutine + channels over shared mutable state; use a
  `sync.Mutex` for small shared flags (readiness, last state).
- Don't start goroutines you can't stop: everything hangs off the root
  `context`.
- Use `errgroup` only if it earns its keep; a plain `sync.WaitGroup` is often
  enough.

## Zero values & construction

- Design so the zero value is useful where possible (a `sync.Mutex` needs no
  init).
- Validate in constructors (`New...`) and return an error rather than a
  half-built value.
- Use pointer fields / a small `Optional[T]` to distinguish "absent" from a
  real zero in decoded telemetry (a `0.0 W` battery power is a real reading,
  not "unknown"; a failed read is absent).

## Outbound HTTP (if any)

- One `*http.Client` with a sensible `Timeout`, reused (not per-request).
- Always `defer resp.Body.Close()`; read/discard the body before closing to
  reuse conns.
- Build request bodies/headers in one helper; map non-2xx responses to
  sentinel errors.

## Testing

- Table-driven tests with subtests (`t.Run(name, …)`); name cases
  meaningfully.
- Use `t.Helper()` in assertion helpers. Prefer `testing`+ stdlib over new
  deps.
- Golden/fixture files under `testdata/`; drive decode tests from real
  captured payloads. Compare structs with `reflect.DeepEqual` or
  field-by-field; for floats compare with tolerance.
- `t.Context()` (Go 1.24+) for a test-scoped context; `testing/synctest` for
  time.

## Style

- `gofmt`/`go vet` clean; no unused params (use `_`); early returns over deep
  nesting.
- Keep functions short; extract parsing helpers (unit, scale and sign
  converters).
- Comments explain **why**, not what. Match the density of surrounding code.
