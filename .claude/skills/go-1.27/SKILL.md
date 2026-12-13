---
name: go-1.27
description: Use when writing Go for this repo to apply current-toolchain (go1.27) idioms — iterators/range-over-func, slices/maps, log/slog, testing/synctest, t.Context, generics.
---

# Go 1.27 toolchain idioms

Targets Go 1.27 (Go 1.27.x; `go.mod` will declare `go 1.27.0`). Prefer these
over older patterns.

## Iterators (range-over-func)

- Functions returning `iter.Seq[T]` / `iter.Seq2[K,V]` are `range`-able:
  `for v := range seq { … }`. Use for streaming without materialising slices.
- Bridge to slices with `slices.Collect(seq)`, `slices.Sorted(seq)`,
  `maps.Keys(m)`/`maps.Values(m)` (both return iterators — wrap with
  `slices.Sorted`/`slices.Collect` to get a slice).

## `slices` and `maps`

- `slices.Contains`, `ContainsFunc`, `IndexFunc`, `SortFunc`, `SortedFunc`,
  `Concat`, `Equal`, `Clone`, `Compact`, `BinarySearch`.
- `maps.Clone`, `maps.Copy`, `maps.Equal`, `maps.Keys`/`maps.Values`
  (iterators).
- Builtins `min`, `max`, `clear` are available — e.g. clamp a battery
  state-of-charge percentage with `min(max(soc, 0), 100)` rather than
  hand-rolled branches.

## `log/slog` (structured logging)

- Default to `slog`. Build a handler from config:
  `slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})` (or
  `TextHandler`).
- `slog.SetDefault(slog.New(handler))`; then `slog.InfoContext(ctx, "polled",
  "soc", pct, "battery_w", w)`.
- Prefer typed attrs for hot paths: `slog.Int`, `slog.String`, `slog.Duration`.
- Config redacts secrets; never log credentials.

## Context in tests

- `t.Context()` returns a context cancelled just before cleanup — use it
  instead of `context.Background()` in tests so goroutines stop
  deterministically.

## `testing/synctest` (deterministic time)

- `synctest.Test(t, func(t *testing.T){ … })` runs the body in a **bubble**
  with a **fake clock** starting 2000-01-01 UTC. `time.Sleep`, `time.After`,
  `time.Ticker`, and `context` timers all use the fake clock.
- `synctest.Wait()` blocks until every goroutine in the bubble is durably
  blocked — use it to advance past scheduled work without real sleeps.
- Ideal for periodic work such as a scheduler or retry loop: assert it ticks
  on interval and backoff grows on repeated failure, with zero wall-clock
  delay. Inject the clock.
- Keep bubbles self-contained: no real network/processes; substitute an
  in-bubble fake for each external dependency, injected through an interface.

## Generics

- Use type params for small utilities (`Optional[T]`, `ptr[T any](v T) *T`),
  not for everything. A concrete type is clearer when there's one caller.
- Constraints from `cmp.Ordered` for comparisons; `any` for pass-through.

## JSON

- Stick with stdlib `encoding/json` (struct tags, `json.RawMessage` for
  deferred parsing, `json.Number` for numeric precision). `encoding/json/v2`
  and `encoding/json/jsontext` are generally available in Go 1.27 with no
  `GOEXPERIMENT`; use them where strictness matters
  (`RejectUnknownMembers(true)`, `MatchCaseInsensitiveNames(false)`,
  duplicate names rejected by default, as `internal/control` does); v1 stays
  fine for encoding typed structs.
- Model wire payloads as typed structs, not `map[string]any`.

## Misc

- `errors.Join` to combine multiple failures (e.g. config validation);
  `errors.Is`/`As` for inspection.
- `context.WithTimeoutCause`/`WithCancelCause` when a specific cancellation
  reason helps debugging.
- Run `go vet ./...` — it catches slog key/value mismatches and loop/context
  misuse.
