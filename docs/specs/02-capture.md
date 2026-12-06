# 02 — Capture

`capture` reads the documented register map once and writes what the device
returned to a redacted JSON fixture, plus a plain-text summary. It exists to
confirm the register map in [`01-register-map.md`](01-register-map.md)
against the owner's real device. It only reads: the Modbus client it uses
cannot send any function but 03.

```
ecoflow-stream-manager capture --out <file> [--live] [--pace 100ms] [--probe-connections]
```

| Flag | Default | Meaning |
|---|---|---|
| `--out` | – | Fixture file to write. Required. Its directory must already exist. |
| `--live` | off | Read the real device. Also requires `MODE=live`. |
| `--pace` | `100ms` | Pause before every read but the first, as a Go duration. `0` means no pause; a negative value is refused. |
| `--probe-connections` | off | Also read `system_soc` over a second connection. |

Configuration comes from the environment variables in `.env.dist`; see the
README.

## Modes and the two-key live rule

- **`MODE=mock`** (the default). `capture` starts the mock device on
  `127.0.0.1` at a free port, serving a synthetic installation (one
  standalone AC 5000, master, one pack of 5,024 Wh, no PV, made-up serials),
  and captures from it through the real Modbus client. `DEVICE_*` variables
  are ignored. The fixture is marked `"synthetic": true` and the summary
  header says `SYNTHETIC`.
- **`MODE=live`** dials `DEVICE_HOST:DEVICE_PORT`. Only the owner runs this.

Reading the real device needs two keys on the same invocation: `MODE=live`
**and** the `--live` flag. Either one alone is refused before any socket is
opened, so a bare run never reaches the device whatever `.env` says:

| Given | Refusal |
|---|---|
| `MODE=live` without `--live` | `capture: MODE=live also requires the --live flag` |
| `--live` without `MODE=live` | `capture: --live requires MODE=live` |

The binary prints a returned error as `error: <message>` on stderr and exits
with status 1.

## Procedure

Before anything connects, in this order:

1. Load the configuration. Every invalid variable is reported at once.
2. Apply the two-key rule above.
3. Check `--out`: it must be given (`capture: --out is required`), must not
   be a directory, and its parent must exist, be a directory and be
   writable. Writability is tested by creating and removing a hidden file
   beside `--out`.

Then one connection is opened (in mock mode, after starting the mock device)
and the capture reads, in order:

0. **Topology first.** System device count (44097), master flag (44098),
   online device count (44099) and online pack count (42081), one word each,
   recorded at the top of the fixture so every later exception can be judged
   against the installation. A failed topology read is recorded and the
   capture continues.
1. **Per-register pass.** Every register that is not write-only, one function
   03 read of exactly its width, in address order: 93 reads. Each records the
   raw words, or the exception code, or the transport error, and the
   round-trip time.
2. **Block pass.** Each maximal contiguous run of readable registers as one
   read of at most 125 words. The write-only heartbeat ends a run and is never
   inside one. The current table gives 28 blocks.
3. **Gap pass.** Three reads that bridge undocumented gaps, to learn whether
   a gap fails a block read:

   | Label | Start | Count | Bridges |
   |---|---|---|---|
   | `identity` | 40002 | 22 | 40003 and 40014 |
   | `time_to_soc` | 40514 | 14 | 40516–40517 |
   | `faults_to_packs` | 42049 | 36 | 42060–42080 |

4. **SunSpec probe.** Single-register reads of 40000, 40001 and 50000.
5. **Connection probe**, only with `--probe-connections`: opens a second
   connection while the first is still open, reads `system_soc` (40527,
   count 1), closes it and records the outcome. It is opt-in because a second
   client could disturb another integration already connected to the device.

`--pace` is waited before every read after the first, probes included.
Register 40608 (heartbeat) is never read or written. No read touches an
address outside the catalog other than the three SunSpec addresses and the
gap reads.

### When reads fail

- **Exception.** The code is recorded and the capture carries on over the
  same connection.
- **Transport or protocol error.** The error text is recorded. The first one
  in a capture closes the connection and dials once more; the capture then
  continues with the next read on the new connection. The failed read is not
  retried. Later errors are recorded without reconnecting. If the reconnect
  fails, it is logged as a warning and every later read records an error.
- **Nothing readable.** If no register read returned words, the fixture and
  summary are still written, as evidence, and the command fails with
  `capture: no register could be read`.
- **Interrupted.** Ctrl-C (SIGINT) or SIGTERM ends the capture promptly with
  `capture: interrupted, nothing written: context canceled`; no fixture and
  no temporary file are left at `--out`.
- **Cannot connect.** The command fails with `capture: connect: …`. Modbus
  errors never name the device's address.

## Fixture format

Indented JSON, written atomically: to a hidden temporary file in the same
directory, synced, then renamed over `--out` with mode 0644. On any error the
temporary file is removed and an existing file at `--out` is left untouched.
The fixture never holds the device host or port.

| Field | Content |
|---|---|
| `synthetic` | `true` when made from the mock device or by hand. |
| `redacted` | `true` once redaction has run; always `true` in a written fixture. Reading a fixture without it fails. |
| `captured_at` | When the capture started, RFC 3339. |
| `catalog_date` | The catalog the capture followed: `2026-11-16`. |
| `unit_id` | The Modbus unit ID used. |
| `pace_ms` | `--pace` in milliseconds. |
| `topology` | `system_device_count`, `master_flag`, `online_device_count`, `online_pack_count`: each the word read, or `null` if that read failed; `error`: the first failed topology read, omitted when none failed. |
| `facts` | Decoded model-independent values: `firmware_version` as dotted bytes (`1.1.7.28`) and `phase_type`; each omitted if unread. |
| `registers` | One entry per register read, in capture order. |
| `blocks`, `gaps`, `sunspec` | One entry per probe, in the order above. |
| `connections` | The second-connection probe; an empty list without `--probe-connections`. |

Each `registers` entry:

| Field | Content |
|---|---|
| `name` | The register's table name, such as `system_soc`. |
| `address` | The catalog address. |
| `words` | The raw words as hex strings (`"0x0039"`); omitted on failure. |
| `exception` | The Modbus exception code; omitted when there was none. |
| `error` | Transport or protocol error text; omitted when there was none. |
| `duration_ms` | Round-trip time in milliseconds. |

Each probe entry has `label` (`block`, a gap label, `sunspec` or
`second_connection`), `start`, `count`, `ok`, `exception`, `error` and
`duration_ms` as above. Only a successful SunSpec probe keeps its `words`.

A fixture can be served back by the mock device (`mockdevice.FromFixture`),
so a capture of a capture reproduces its successful register reads.

## Redaction

Five registers identify the owner's hardware: the system serial number
(40004), the pack 1–3 serial numbers (48977, 48985, 48993) and the system
group ID (44101). Before the fixture is written:

- A sensitive string keeps its first four characters, the model prefix such
  as `ES22`, and its decoded length; every later byte becomes `X`, including
  embedded NUL and non-printable bytes. A serial reads `ES22XXXXXXXXXXXX`.
- The system group ID becomes zero.
- Words that touch a sensitive register but cannot be masked in place
  (malformed, the wrong width, or at the wrong address) are dropped.
- Block, gap and connection probes keep no words. A SunSpec probe that
  overlaps a sensitive register drops its words.
- The fixture records `"redacted": true`.

There is no flag to disable redaction.

## Output

- **stdout**: a summary for the owner, written after the fixture from the
  redacted fixture, so serials stay masked. A header line (capture time,
  catalog, unit, pace, `redacted`, `SYNTHETIC` when synthetic), the topology
  and facts, one line per register with its decoded value and unit or its
  failure, each probe's outcome and duration, and an "Open questions" section:
  address as-is (`grid_power`, `system_soc`), PV registers present, phase
  type, block reads accepted, gap reads accepted, string decoding
  (`manufacturer`), SunSpec answered, slowest read, and the second connection
  when probed. Every byte outside printable ASCII in a value or error text is
  printed as `?`.
- **stderr**: `log/slog` records at `LOG_LEVEL` in `LOG_FORMAT`. The device
  host is always logged as `REDACTED`.

## The owner's run

Agents never run this. From the repo root, with `.env` holding `MODE=live`
and `DEVICE_HOST`, the owner runs:

```
! make build && ./bin/ecoflow-stream-manager capture --live --out internal/stream/testdata/ac5000-capture.json
```

A follow-up change then works only from the fixture: check it carries no
serial, group ID or host and commit it; set each register's status from it,
reading the topology first; add a test that decodes the real fixture and
checks plausibility; adjust the mock device's gap behaviour and
`stream.WireAddress` if the capture contradicts them; and write the answers
to the open questions into [`01-register-map.md`](01-register-map.md).
