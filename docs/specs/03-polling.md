# 03 — Polling

The poller (`internal/poller`) reads every readable register of the
[register map](01-register-map.md) continuously, over one Modbus TCP
connection, and publishes what it has read as an immutable snapshot (see
[`04-telemetry.md`](04-telemetry.md)). The `serve` command runs it (see
[`05-serve.md`](05-serve.md)). It sends function 03 for polling, through
the same Modbus client `capture` uses, and never reads register 40608
(heartbeat). With control on, the reconcile cycle also writes the three
control registers with function 06 (see
[`08-device-control.md`](08-device-control.md#reconcile)); with control off
its connection has no write method.

The poller sees the device only through two seams, so tests can drive it
without sockets:

```go
type Conn interface {
    ReadHolding(ctx context.Context, addr, count uint16) ([]uint16, error)
    Close() error
}
type DialFunc func(ctx context.Context) (Conn, error)
```

`*modbus.Client` satisfies `Conn`. The poller does not import the Modbus
client: it recognises a Modbus exception through `stream.ExceptionCode`, which
looks for an error exposing `ExceptionCode() uint8` with a non-zero code;
`stream.Capture` uses the same helper.

## The tier plan

`stream.PollPlan` takes every block of `stream.Blocks()` (the maximal
contiguous runs of readable registers, at most 125 words each) and gives each
a tier:

- **fast** if it holds any register in the `live` group;
- **identity** if every register in it is `phase_type`, `serial_number` or
  `firmware_version`;
- **slow** otherwise.

The tier is not the register's group: `utc_time` is in the identity group
but is a clock, so its block is slow, and the topology block (44097) is slow
so a change in device counts or the master flag is seen without a reconnect.

Applied to the current table this gives 28 blocks, 163 words:

| Tier | Blocks (start × count) | Words |
|---|---|---|
| identity | 40002×1, 40004×10 | 11 |
| fast | 40015×9, 40518×10, 40594×2, 44865×6, 48453×8, 49217×4 | 39 |
| slow | 40514×2, 40536×1, 40540×2, 40546×4, 40552×2, 42049×11, 42081×4, 42161×2, 42177×2, 42225×2, 42241×2, 42257×2, 44097×6, 44609×2, 45121×2, 45633×21, 48209×11, 48705×8, 48961×3, 48977×24 | 113 |

Three fast blocks carry one register that is not live, because blocks merge
contiguous registers across groups: `manufacturer` (40015), `time_zone`
(40518) and `bypass_ac1_switch` (49217). No block spans an undocumented
address (the device refuses those with exception 02) and none covers 40608.
Pack 2 and pack 3 registers (`not_fitted`) sit inside blocks that are read
anyway, so they are read and kept in the raw view.

`stream.RegistersIn` and `stream.DecodeSpan` turn one block read into one
decoded field per register. Both reject a span that is empty, splits a
register, covers an address that starts no register or covers a write-only
register, with an error wrapping `stream.ErrSpan`; `DecodeSpan` then rejects
a word count that is not the span's count with `stream.ErrWordCount`.

## Scheduling

One goroutine owns the one connection. It never holds two: a connection is
closed before the next dial.

- **After each connect** the identity, fast and slow passes are all queued,
  so the first reads are identity, then fast, then slow. The fast and slow
  tickers (`POLL_FAST_INTERVAL`, default 5 s, at least 2 s;
  `POLL_SLOW_INTERVAL`, default 60 s) are created for each connection, so a
  tick due before the connect does not land on this sequence.
- **Per-block priority.** Pending blocks are taken one at a time, identity
  first, then fast, then slow. A fast pass that falls due during a slow pass
  runs at the next block boundary and the slow pass then resumes where it
  stopped.
- **Pacing.** `POLL_PACE` (default 100 ms) is the minimum gap between the
  end of one response and the next request, across tiers. At the defaults
  that is 6 fast reads every 5 s and 20 slow reads every 60 s, about 1.5
  requests a second. The gap holds across a reconnect: the first request on
  a new connection waits out the pace from the last response on the old one.
  The pace must leave room for the fast pass: `POLL_PACE` times the number
  of fast blocks (6) may not exceed `POLL_FAST_INTERVAL`, or every fast pass
  would overrun, starve the slow tier and flap `/readyz`. The poller refuses
  such a pair at construction, naming both variables and the shortest
  workable fast interval (for example `POLL_PACE=1s` needs at least 6 s), so
  `serve` exits with `serve: poller: …` before it binds or dials.
- **Overruns.** A tick that arrives while its tier still has blocks pending
  is an overrun: it is counted against the tier and dropped, not queued.
  Tickers keep their period, so nothing drifts.
- **Identity** is read once per connection. An identity block that fails with
  a Modbus exception leaves the queue and waits on a retry list; each fast
  tick that starts a pass puts the retry list back in the queue when no
  identity pass is pending, until the block succeeds. An overrun tick does
  not.
- **While disconnected** there are no tickers: nothing is queued and no
  overrun is counted. The next connect queues every tier anyway.
- A **pass** of a tier is complete when its queue drains: the tier's pass
  count rises and its last-complete time and last-pass duration are set. A
  block that fails with an exception still counts as attempted.

There is no clock-based avoidance of the community-reported stalls at
:05–:07 past the hour. `DEVICE_TIMEOUT` (default 5 s) stays above the
reported 3 s stalls, so a stall shows up as a slow read rather than a
reconnect. Readiness still allows the fast tier only 3 × its interval, so a
fast pass slowed by stalled but successful reads can exceed that limit:
`/readyz` may answer 503 during a stall even though no read failed.

### Fast-interval floor

`POLL_FAST_INTERVAL` may not be set below 2 s. EcoFlow's Modbus
documentation gives, on paper, a 2-second floor on how often the same values
should be polled; the owner reads it as a per-value refresh floor, so the
fast tier never repeats faster than every 2 s. Request pacing (`POLL_PACE`)
is unchanged by it. **Open point:** whether the documented floor is meant per
request rather than per value is unconfirmed; if it is per request, the pace
would have to rise to 2 s as well.

## Failures

A read error is classified in this order:

1. **Context ended.** The poller stops. Nothing is counted; this is checked
   first because the client turns cancellation into a past deadline.
2. **Modbus exception** (`ExceptionCode()` non-zero). The connection is kept.
   The block's rows get the error and keep their last-good values; the tier's
   and the link's exception counts rise; the pass continues with the next
   block and still completes.
3. **Timeout** (`errors.Is(err, os.ErrDeadlineExceeded)`).
4. **Any other transport or protocol error**: EOF, a reset, a protocol error,
   the client's "unusable" error, or a response that does not decode.

Cases 3 and 4 lose the connection. The block's rows get the error, the rest
of the pass is abandoned, every tier with a pass in progress counts a
partial pass, every queue and the identity retry list are cleared, and the
connection is closed before any redial. Timeouts and the other errors are
counted separately.

With device control on (a connection that can write), every request, reads
included, runs under `context.WithoutCancel`, still bounded by
`DEVICE_TIMEOUT`, so a cancellation cannot surface as a request error and
case 1 does not arise. The context check moves after the outcome is
recorded: a response that completes after the context ended is decoded,
stored and counted like any other, and the poll loop then releases the
control point before the connection closes (see
[08 — Device control](08-device-control.md#shutdown)). Control off keeps
the order above exactly.

### Backoff

The poller counts dials since the last reset and, before each dial, waits
0, 1, 2, 4, 8 or 16 s, then 30 s for every dial after that, without jitter.
Every dial, successful or not, adds to the count; the count resets only
when a connection has **completed its full first sweep: an identity pass, a
fast pass and a slow pass**. A pass completes when its queue drains, so
blocks failing with a Modbus exception (identity blocks included) do not
hold the reset back. So:

- the first dial is immediate;
- a device that refuses every dial gets gaps of 0, 1, 2, 4, 8, 16, 30, 30 s;
- a healthy connection that is lost after its full first sweep is
  redialled at once;
- a connection lost before its sweep completes, for example one whose slow
  pass always times out on the same block or a device that drops after a
  dozen requests, is redialled on the growing schedule up to the 30 s cap,
  not immediately;
- a device that accepts TCP but never answers keeps backing off, because no
  pass completes;
- a device that answers a read or two and then drops the connection also
  keeps backing off, rather than being redialled several times a second.

A failed first dial is not fatal: the poller keeps backing off and
`/readyz` reports not ready.

### Last-good values and staleness

Values are kept per register with the time of the last successful read of
their block. Nothing is zeroed by a failure, and values carry over across
connections. A value is **stale** when its age exceeds 3 × its tier's
interval; identity values are never stale, and a value never read is shown as
never read, not as stale. See [`04-telemetry.md`](04-telemetry.md).

## Minute buckets

Two counters are kept for each minute past the hour (0–59), chosen by the
UTC start time of the request:

- **slow**: a successful read that took 1 s or more;
- **failures**: a timeout or other transport or protocol error.

Modbus exceptions and dial failures are not bucketed; they have their own
counters. The buckets accumulate for the whole run of the process and are
never reset. The slowest successful read is kept with its block and its
start time.

## Logs

Logging is by state transition, so a log of several days stays readable.
Every message is a fixed string. No line names the device address; error
text comes from the Modbus client, which removes it.

| Message | Level | Keys | When |
|---|---|---|---|
| `connected` | Info | `connection`, `attempts`, `outage` | each successful dial; `outage` is the time since the connection was lost, or since the poller started |
| `connection lost` | Warn | `kind` (`timeout` or `transport`), `block`, `tier`, `duration`, `minute`, `err` | a timeout or a transport or protocol error |
| `dial failed` | Warn, then Debug | `attempts`, `err` | each failed dial: Warn for the first of an outage and again once 5 minutes have passed since the last Warn, Debug otherwise |
| `slow read` | Warn | `block`, `duration`, `minute` | each successful read of 1 s or more |
| `block exception` | Warn | `block`, `tier`, `code` | a block moving from ok to failing with an exception |
| `block recovered` | Info | `block`, `tier` | a failing block reading successfully again |
| `tier overrun` | Warn | `tier` | the first overrun of each tier in the process; later ones appear only in the summary |
| `odd value` | Warn | `register`, `kind`, `value` | the first occurrence of each register and kind (see [`04-telemetry.md`](04-telemetry.md#oddities)) |
| `hourly summary` | Info | `reads`, `slow_reads`, `slowest`, `timeouts`, `transport_errors`, `exceptions`, `reconnects`, `overruns` | every hour from the poller's start, not on the clock hour |

`block` is the span as start and count, such as `40594x2`; `minute` is the
UTC minute past the hour of the request start. The summary's counts are the
change over the hour; `reconnects` is the change in connections − 1 (never
below 0), and `slowest` is the hour's slowest successful read.

## The owner's multi-day run

The owner runs `serve --live` for several days (see
[`05-serve.md`](05-serve.md#the-owners-run)) and watches:

- the status page's per-minute table: slow reads or failures clustered at
  :05–:07 would confirm the community-reported stalls on this unit;
- the link counters: reconnects, timeouts, transport errors and dial
  failures, and the slowest read with its block and time;
- the tier table: partial passes and overruns;
- the oddities table and `odd value` lines;
- the `hourly summary` lines, which give the same counts hour by hour.
