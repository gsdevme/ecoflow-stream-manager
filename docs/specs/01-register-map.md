# 01 — Register map

The STREAM AC 5000 is read over Modbus TCP with holding registers. This page
is the register map as built in `internal/stream/table.go`: what EcoFlow
documents, the protocol facts the code relies on, and what is still open.

No register is trusted until a committed capture from the owner's device
confirms it. The owner's capture of 2026-12-06 is committed as
`internal/stream/testdata/ac5000-capture.json`, and every status below comes
from it (see [The capture](#the-capture)).

## The installation

The owner's installation is a single standalone Stream AC 5000 with one
battery pack: no other STREAM units and no PV input. A capture is read
against that topology: a pack 2 or pack 3 register that fails or reads empty
says nothing about the model, so it becomes `not_fitted`, never `absent`.

## Sources

| Source | Confidence | What it gives |
|---|---|---|
| **Official.** "EcoFlow Local API – Modbus Integration Guide", <https://cdn-fe.ecoflow.com/69dc953de3f384f94257f6a2/20261117/local-api.html> | Authoritative for addresses, types, units and access | Embedded register JSON dated 2026-11-16: 208 registers, 94 tagged "STREAM 5000 Series". The table below is those 94. |
| **EcoFlow's integration**, <https://github.com/ecoflow-oasis-official/ha-ecoflow-official> (v1.3.2) | High; its register schema matches the official catalog exactly | String byte order as implemented; its issue tracker is the source of the community observations. |
| **Community**: issue reports from STREAM 5000 owners | Low; none from an AC 5000 owner | Gap behaviour, the write-only heartbeat erroring on read, SunSpec absence, the known trouble below. |

The code records the catalog date in every fixture as `catalog_date`
(`stream.CatalogDate`, `2026-11-16`).

## Protocol facts

Official unless noted.

- Port 502, unit ID 1, no authentication. Both are configurable
  (`DEVICE_PORT`, `DEVICE_UNIT_ID`).
- All registers are holding registers, read with function 03. The client
  also sends function 06 (write single register), only through
  `WriteRegister`, and no other function; `stream.ControlWritable` is the
  allowlist of the three registers that may be written.
- **The catalog address goes on the wire as-is.** Reading "40519" sends
  address 40519, not 518 or 40518. The official example, the integration and
  community captures agree, and the owner's capture confirms it on the
  AC 5000 (open question 1). In code the convention is declared in
  `stream.WireAddress`; a contrary capture means changing it there and also
  revisiting `Fixture.WordMap`, the mock device's word map and the fixed
  block, gap and SunSpec probe spans, which all assume catalog address equals
  wire address.
- Big-endian bytes; 32-bit values and floats are high word first. Strings are
  two ASCII characters per register, high byte first (integration behaviour;
  the catalog's wording is ambiguous).
- No scale factors: integers and IEEE-754 floats are already in the stated
  unit.
- Unassigned addresses return exception 02 (community; confirmed on the
  AC 5000: every read that bridges a gap returned exception 02). Register
  40608 is write-only and errors on read (community; not tested, since no
  code path reads it). The mock device models both.
- Not SunSpec: 40000, 40001 and 50000 return exception 02 on the AC 5000.
- Enabled in the EcoFlow app under Third-party control. Requires firmware
  around 1.1.7.28 or later; the owner's unit ran 1.1.7.34.

## Reading the table

- **Type** is the wire encoding, as the code names it:

  | Type | Words | Decode |
  |---|---|---|
  | `u16` | 1 | unsigned 16-bit |
  | `s16` | 1 | two's-complement signed 16-bit |
  | `u32` | 2 | unsigned 32-bit, high word first |
  | `s32` | 2 | two's-complement signed 32-bit, high word first (no catalog register uses it) |
  | `float32` | 2 | IEEE-754 single precision, high word first; NaN and ±Inf decode without error |
  | `string` | 8 | sixteen bytes, high byte first, trailing NUL and space trimmed |

  `firmware_version` is a `u32` whose four bytes are the version, most
  significant first: `0x0101071C` is `1.1.7.28`.
- **Access** is what the catalog documents: `read_only`, `read_write` or
  `write_only`. Read-write registers are in the table so the map is complete
  and so `capture` can read their current values; nothing in this project
  writes them.
- **Unit** is the unit of the decoded value; `–` means none.
- **Sensitive** registers, marked in the meaning column, identify the owner's
  hardware and are redacted before a value leaves the machine (see
  [`02-capture.md`](02-capture.md#redaction)).

## Status

| Status | Meaning |
|---|---|
| `documented` | In the catalog; not yet seen on a device. Only `heartbeat`, which is never read, still has this status. |
| `confirmed` | A committed capture shows a successful read that decodes plausibly. |
| `absent` | The capture shows an exception on this model: the AC 5000 does not have the register. |
| `not_fitted` | The capture shows an exception or an empty value that the installation explains, such as a pack 2 or pack 3 register on this one-pack system. Nothing is learned about the model. |
| `mismatch` | The register reads, but disagrees with the catalog; this page says how. |

A register becomes `confirmed`, `absent`, `not_fitted` or `mismatch` only from
a committed capture, reading the recorded topology first. Every `absent`,
`not_fitted` and `mismatch` is recorded here with what was seen.

## The capture

The owner ran `capture --live` once against the real device. The redacted
fixture is committed as `internal/stream/testdata/ac5000-capture.json`.

| Field | Value |
|---|---|
| Captured | 2026-12-06T13:27:28Z |
| Firmware | 1.1.7.34 (`firmware_version` words `0x0101 0x0722`) |
| Catalog | 2026-11-16 |
| Unit ID, pace | 1, 100 ms |
| Topology | `system_device_count` 1, `master_flag` 1, `online_device_count` 1, `online_pack_count` 1 |
| Phase type | 2 (single-phase) |
| Register reads | 93 of 93 returned words; none raised an exception or a transport error |
| Block reads | 28 of 28 accepted |
| Gap reads | 0 of 3 accepted, exception 02 each |
| SunSpec reads | 0 of 3 answered, exception 02 each |
| Second connection | not probed |

Statuses follow one rule, applied after reading the topology; the test
`TestStatusesMatchRealCapture` derives the same rule from the fixture and
fails if a status in `table.go` disagrees:

- A pack 2 or pack 3 register that raises an exception or reads zero or
  empty is `not_fitted`. This system has one pack (`online_pack_count` 1).
- Any other register that raises an exception is `absent`.
- A register that reads but disagrees with the catalog is `mismatch`.
- Any other register that reads and decodes is `confirmed`;
  `TestRealCaptureIsPlausible` checks the values that have a known range.
- `heartbeat` is never read and stays `documented`.

| Status | Count |
|---|---|
| `confirmed` | 87 |
| `not_fitted` | 6 |
| `absent` | 0 |
| `mismatch` | 0 |
| `documented` | 1 (`heartbeat`) |

**`not_fitted`**, all read without an exception:

| Register | Seen |
|---|---|
| `pack2_soc` (42083), `pack3_soc` (42084) | 0 |
| `pack2_soh` (48962), `pack3_soh` (48963) | 0 |
| `pack2_serial_number` (48985), `pack3_serial_number` (48993) | eight `0x0000` words, an empty string |

**`absent`**: none. Every documented register read, including the PV
registers on this unit with no PV input.

**`mismatch`**: none. `phase_type` read 2, which the catalog documents as
single-phase. All three per-phase power registers read 0 W, so they
neither support nor contradict it.

Two `confirmed` values in the fixture are the redaction, not the device:
`system_group_id` reads 0 because redaction zeroes it, and `serial_number`
and `pack1_serial_number` keep only their `ES22` prefix. Their reads
succeeded at full width; their real values are not recorded.

### Observations

Single readings from one capture, recorded without changing a status. Where
the catalog's meaning or sign convention is uncertain it is left unconfirmed.

- **Power flow at 13:27:28Z.** `battery_power` −139 W (the catalog's sign:
  discharging), `inverter_active_power` +147 W (generating), `grid_power`
  +8 W (importing), `system_consumption_power` 142 W. The signs agree with
  the catalog's conventions. The figures do not balance exactly
  (147 + 8 = 155 W against 142 W); one sample cannot say why.
- **`bypass_ac1_power` −139.45 W.** It is close to `battery_power`
  (−139 W), with the same sign, in this sample.
  `bypass_ac1_switch` reads 1. What bypass AC1 power measures and its sign
  convention are unconfirmed.
- **Per-phase power is zero.** `phase_a_active_power`,
  `phase_b_active_power` and `phase_c_active_power` all read 0 W while
  `inverter_active_power` read 147 W. Whether phase A is populated on a
  single-phase unit, or only with a meter or a three-phase system, is
  unconfirmed.
- **SoC limits.** `soc_lower_limit` reads 0 % and `soc_upper_limit` 100 %,
  while `backup_reserve` reads 40 %. How the reserve relates to the lower
  limit is unconfirmed.
- **Power limits and control read zero.** The eight limit registers
  45633–45647 (`battery_charge_limit` to `grid_port_input_limit`) all read
  0 W; `control_point` reads 0 (none) and the four target powers read 0 W.
  Whether 0 means "no limit set" or a limit of 0 W is unconfirmed, so no
  later code should treat a 0 here as a real limit until it is known.
- **Capability figures.** `max_active_output_power` 2,652 W,
  `max_active_input_power` 2,500 W, `discharge_capability` 2,657 W and
  `charge_capability` 2,500 W. Whether these are fixed ratings or vary with
  state of charge, temperature or settings is unconfirmed.
- **Capacity.** `battery_full_capacity` 5,008 Wh with `pack1_soh` 100 %,
  against the 5,024 Wh the design assumed. Whether full capacity is a rating
  or a learned figure is unconfirmed.
- **Time.** `utc_time` reads 1,796,563,649, which is 2026-12-06T13:27:29Z,
  within a second of `captured_at`: it is Unix seconds in UTC. `time_zone`
  reads 0, which fits both "documented as unused" and a UTC+0 offset; one
  capture cannot tell them apart.
- **Lifetime energy is small.** `energy_grid_import` 7.443 kWh,
  `energy_grid_export` 0.204 kWh, `energy_battery_charge` 4.651 kWh,
  `energy_battery_discharge` 6.489 kWh, `energy_home_consumption` 9.077 kWh,
  `energy_solar` 0 kWh. Discharge exceeds charge by 1.838 kWh. That the unit
  is kWh, and that the counters only rise, needed a second sample; see
  [Second sample](#second-sample-2026-12-07).
- **Settings.** `breaker_capacity` 63 A (catalog range 0–120, default 32),
  `led_brightness` 100 %, `host_election_priority` 2 on a standalone unit;
  the meaning of the priority value is unconfirmed.
- **Battery.** `system_soc` and `pack1_soc` both 56 %; cells 18.0–21.0 °C and
  3,273–3,276 mV.
- **Faults.** `system_fault_count`, `device_error_count` and all twenty
  fault and error codes read 0.

#### Second sample (2026-12-07)

A probe run on 2026-12-07, about 30 hours after the capture, read the device
again; it is not committed and changes no status. The energy counters rose
plausibly over those 30 hours: grid import from 7.443 to 13.22 kWh, battery
charge from 4.651 to 9.021 kWh, battery discharge from 6.489 to 11.325 kWh
and home consumption from 9.077 to 15.114 kWh, while solar stayed at 0. About
6 kWh of home consumption in 30 hours is a believable 200 W average, so with
two samples agreeing, the unit (kWh) and the direction (rising) are now taken
as established, and the counters are typed (see
[`04-telemetry.md`](04-telemetry.md)).

In both samples the inverter's power is close to consumption plus grid:
134 = 140 + (−6) W in the second sample and 147 ≈ 142 + 8 W in the first.
Read literally, that would make `grid_power` positive when exporting,
inverting the catalog's sign. Two samples make it a hypothesis, not a
finding, and both were taken while discharging at about 140 W, so it is
untested under charge. `bypass_ac1_power` again read about the same as
`battery_power` (−140.15 W against −140 W), with `bypass_ac1_switch` again 1.
The per-phase powers again read 0 W, and every limit and control register
again read 0.

Block reads took 20–206 ms, the slowest being 40594x2; all 28 were accepted,
and all three gap probes again returned exception 02. Nothing stalled, though
this run too was outside the :05–:07 window.

### Control probe (2026-12-13)

The owner ran a throwaway, stdlib-only probe against the real device on
2026-12-13 (firmware 1.1.7.34), with the daemon stopped for the power tests.
Every writing step was a dry run unless confirmed, read each register first,
skipped a write that already matched, read it back after, and restored the
original values at the end. It is not committed and changes no status.
Durations below are relative; the probe printed a sample every 5 s.

Registers used, all at their catalog address on the wire (`stream.WireAddress`):

| Address | Register | Type | Written |
|---|---|---|---|
| 40608 | `heartbeat` | `u16`, write-only | `1` |
| 45649 | `control_point` | `u16` | `1` (battery), then `0` (none) |
| 45650 | `battery_target_power` | `s16`, W | `+150`, `-150`, then `0` |

| Question | Measured answer |
|---|---|
| Are writes accepted? | Yes, with function 06; every write was acknowledged and confirmed by read-back, with "View and control" access in the app |
| A heartbeat with no control point | Changes nothing: three heartbeats at 20 s intervals, battery idle, registers unchanged |
| Sign on the battery point | Positive charges, negative discharges. +150 W gave `battery_power` +147 to +151 W with `grid_power` +147 to +150 W and `inverter_active_power` −147 to −151 W; −150 W gave −147 to −151 W with `grid_power` and the inverter mirrored. `system_consumption_power` stayed about 0 W |
| 50 W steps | Honoured: a 150 W target held within a few watts; it was not rounded to 100 or 200 |
| Response time | +137 W 5 s after taking control, on target by 10 s |
| Releasing (control point to 0) | Battery at 0 W at the next sample, about 6 s later; back on the app schedule |
| Heartbeats stop | Override dropped 61 to 66 s after the last heartbeat, ramping from about −150 W to −4 W within one 5 s sample; app schedule resumed |
| Registers after the timeout | Not cleared: `control_point` still read 1 and the target −150 for five minutes, ignored by the device |
| Heartbeat after a timeout | Revives the stale override: heartbeats alone, 90 s after the timeout, brought the battery back to −141 W within 6 s, then about −148 W |
| Two Modbus clients | Not workable. With the daemon polling, the probe's reads timed out for 20 s while the daemon read, then the reverse; a read-only probe (no writes at all) reproduced it, so it is connection contention, not the writes |

What this means for the register map:

- `heartbeat` is the dead-man's switch and it works: with no heartbeat for
  about 60 s the override drops and the device returns to the app's
  schedule.
- `heartbeat` stays `documented`: it is write-only, so no capture can confirm
  it. This probe, which acknowledged every heartbeat write and showed the
  override drop 61 to 66 s after the last one, is the only evidence for it,
  and the basis on which `stream.ControlWritable` allowlists it and the
  daemon relies on it.
- `control_point` and `battery_target_power` are not cleared at the
  timeout, and a later heartbeat revives them; a writer must set
  `control_point` to 0 explicitly to release, and before its first
  heartbeat after a restart.
- On `battery_target_power`, positive charges and negative discharges.

Not tested: control points 2 to 4, powers above 150 W, function 16, whether
an override respects the backup reserve and the SOC limits, what "View
only" access returns for a write, and which exception a write to a
read-only register returns.

## Registers

94 registers, in address order, generated from `stream.All()`.

| Address | Name | Type | Access | Unit | Status | Meaning |
|---|---|---|---|---|---|---|
| 40002 | `phase_type` | `u16` | `read_only` | – | `confirmed` | Phase type: 1 three-phase, 2 single-phase |
| 40004 | `serial_number` | `string` | `read_only` | – | `confirmed` | Serial number (sensitive, redacted) |
| 40012 | `firmware_version` | `u32` | `read_only` | – | `confirmed` | Firmware version, four bytes |
| 40015 | `manufacturer` | `string` | `read_only` | – | `confirmed` | Manufacturer |
| 40023 | `inverter_active_power` | `s16` | `read_only` | W | `confirmed` | Inverter total active power, + generation / − charge |
| 40514 | `utc_time` | `u32` | `read_only` | s | `confirmed` | UTC time |
| 40518 | `time_zone` | `s16` | `read_only` | – | `confirmed` | Time zone, UTC offset × 4 (documented as unused) |
| 40519 | `system_consumption_power` | `float32` | `read_only` | W | `confirmed` | System consumption power |
| 40521 | `grid_power` | `float32` | `read_only` | W | `confirmed` | Grid power, + import / − export |
| 40523 | `pv_power` | `float32` | `read_only` | W | `confirmed` | PV power |
| 40525 | `battery_power` | `float32` | `read_only` | W | `confirmed` | Battery power, + charge / − discharge |
| 40527 | `system_soc` | `u16` | `read_only` | % | `confirmed` | System state of charge |
| 40536 | `backup_reserve` | `u16` | `read_write` | % | `confirmed` | Backup reserve, 0–100 |
| 40540 | `breaker_capacity` | `u16` | `read_write` | A | `confirmed` | Breaker capacity, 0–120, default 32 |
| 40541 | `led_brightness` | `u16` | `read_write` | % | `confirmed` | LED brightness |
| 40546 | `max_active_output_power` | `u32` | `read_only` | W | `confirmed` | Maximum active output power |
| 40548 | `max_active_input_power` | `u32` | `read_only` | W | `confirmed` | Maximum active input power |
| 40552 | `battery_full_capacity` | `u32` | `read_only` | Wh | `confirmed` | Full capacity |
| 40594 | `inverter_frequency` | `float32` | `read_only` | Hz | `confirmed` | Inverter frequency |
| 40608 | `heartbeat` | `u16` | `write_only` | – | `documented` | Heartbeat; write 1 at least every 60 s. Never read |
| 42049 | `system_fault_count` | `u16` | `read_only` | – | `confirmed` | System fault count |
| 42050 | `system_fault_code_1` | `u16` | `read_only` | – | `confirmed` | System fault code 1 |
| 42051 | `system_fault_code_2` | `u16` | `read_only` | – | `confirmed` | System fault code 2 |
| 42052 | `system_fault_code_3` | `u16` | `read_only` | – | `confirmed` | System fault code 3 |
| 42053 | `system_fault_code_4` | `u16` | `read_only` | – | `confirmed` | System fault code 4 |
| 42054 | `system_fault_code_5` | `u16` | `read_only` | – | `confirmed` | System fault code 5 |
| 42055 | `system_fault_code_6` | `u16` | `read_only` | – | `confirmed` | System fault code 6 |
| 42056 | `system_fault_code_7` | `u16` | `read_only` | – | `confirmed` | System fault code 7 |
| 42057 | `system_fault_code_8` | `u16` | `read_only` | – | `confirmed` | System fault code 8 |
| 42058 | `system_fault_code_9` | `u16` | `read_only` | – | `confirmed` | System fault code 9 |
| 42059 | `system_fault_code_10` | `u16` | `read_only` | – | `confirmed` | System fault code 10 |
| 42081 | `online_pack_count` | `u16` | `read_only` | – | `confirmed` | Online pack count (0–12) |
| 42082 | `pack1_soc` | `u16` | `read_only` | % | `confirmed` | Pack 1 state of charge |
| 42083 | `pack2_soc` | `u16` | `read_only` | % | `not_fitted` | Pack 2 state of charge |
| 42084 | `pack3_soc` | `u16` | `read_only` | % | `not_fitted` | Pack 3 state of charge |
| 42161 | `energy_grid_import` | `float32` | `read_only` | kWh | `confirmed` | Lifetime grid import energy |
| 42177 | `energy_grid_export` | `float32` | `read_only` | kWh | `confirmed` | Lifetime grid export energy |
| 42225 | `energy_battery_charge` | `float32` | `read_only` | kWh | `confirmed` | Lifetime battery charge energy |
| 42241 | `energy_battery_discharge` | `float32` | `read_only` | kWh | `confirmed` | Lifetime battery discharge energy |
| 42257 | `energy_solar` | `float32` | `read_only` | kWh | `confirmed` | Lifetime solar energy |
| 44097 | `system_device_count` | `u16` | `read_only` | – | `confirmed` | System device count |
| 44098 | `master_flag` | `u16` | `read_only` | – | `confirmed` | Master flag |
| 44099 | `online_device_count` | `u16` | `read_only` | – | `confirmed` | Online device count |
| 44100 | `host_election_priority` | `u16` | `read_write` | – | `confirmed` | Host election priority |
| 44101 | `system_group_id` | `u32` | `read_only` | – | `confirmed` | System group ID (sensitive, redacted) |
| 44609 | `energy_home_consumption` | `float32` | `read_only` | kWh | `confirmed` | Lifetime home consumption energy |
| 44865 | `phase_a_active_power` | `float32` | `read_only` | W | `confirmed` | Phase A active power |
| 44867 | `phase_b_active_power` | `float32` | `read_only` | W | `confirmed` | Phase B active power |
| 44869 | `phase_c_active_power` | `float32` | `read_only` | W | `confirmed` | Phase C active power |
| 45121 | `charge_capability` | `u16` | `read_only` | W | `confirmed` | Charge capability |
| 45122 | `discharge_capability` | `u16` | `read_only` | W | `confirmed` | Discharge capability |
| 45633 | `battery_charge_limit` | `u32` | `read_write` | W | `confirmed` | Battery charge limit |
| 45635 | `battery_discharge_limit` | `u32` | `read_write` | W | `confirmed` | Battery discharge limit |
| 45637 | `meter_import_limit` | `u32` | `read_write` | W | `confirmed` | Meter import limit |
| 45639 | `meter_export_limit` | `u32` | `read_write` | W | `confirmed` | Meter export (feed-in) limit |
| 45641 | `inverter_output_limit` | `u32` | `read_write` | W | `confirmed` | Inverter output limit |
| 45643 | `inverter_input_limit` | `u32` | `read_write` | W | `confirmed` | Inverter input limit |
| 45645 | `grid_port_output_limit` | `u32` | `read_write` | W | `confirmed` | Grid-port output limit |
| 45647 | `grid_port_input_limit` | `u32` | `read_write` | W | `confirmed` | Grid-port input limit |
| 45649 | `control_point` | `u16` | `read_write` | – | `confirmed` | Control point: 0 none, 1 battery, 2 meter, 3 inverter, 4 grid port |
| 45650 | `battery_target_power` | `s16` | `read_write` | W | `confirmed` | Battery target power |
| 45651 | `meter_target_power` | `s16` | `read_write` | W | `confirmed` | Meter target power |
| 45652 | `inverter_target_power` | `s16` | `read_write` | W | `confirmed` | Inverter target power |
| 45653 | `grid_port_target_power` | `s16` | `read_write` | W | `confirmed` | Grid-port target power |
| 48209 | `device_error_count` | `u16` | `read_only` | – | `confirmed` | Device error count |
| 48210 | `device_error_code_1` | `u16` | `read_only` | – | `confirmed` | Device error code 1 |
| 48211 | `device_error_code_2` | `u16` | `read_only` | – | `confirmed` | Device error code 2 |
| 48212 | `device_error_code_3` | `u16` | `read_only` | – | `confirmed` | Device error code 3 |
| 48213 | `device_error_code_4` | `u16` | `read_only` | – | `confirmed` | Device error code 4 |
| 48214 | `device_error_code_5` | `u16` | `read_only` | – | `confirmed` | Device error code 5 |
| 48215 | `device_error_code_6` | `u16` | `read_only` | – | `confirmed` | Device error code 6 |
| 48216 | `device_error_code_7` | `u16` | `read_only` | – | `confirmed` | Device error code 7 |
| 48217 | `device_error_code_8` | `u16` | `read_only` | – | `confirmed` | Device error code 8 |
| 48218 | `device_error_code_9` | `u16` | `read_only` | – | `confirmed` | Device error code 9 |
| 48219 | `device_error_code_10` | `u16` | `read_only` | – | `confirmed` | Device error code 10 |
| 48453 | `pv1_power` | `float32` | `read_only` | W | `confirmed` | PV1 power |
| 48455 | `pv2_power` | `float32` | `read_only` | W | `confirmed` | PV2 power |
| 48457 | `pv3_power` | `float32` | `read_only` | W | `confirmed` | PV3 power |
| 48459 | `pv4_power` | `float32` | `read_only` | W | `confirmed` | PV4 power |
| 48705 | `soc_lower_limit` | `u16` | `read_write` | % | `confirmed` | Lower state-of-charge limit |
| 48706 | `soc_upper_limit` | `u16` | `read_write` | % | `confirmed` | Upper state-of-charge limit |
| 48707 | `cell_temperature_min` | `float32` | `read_only` | °C | `confirmed` | Minimum cell temperature |
| 48709 | `cell_temperature_max` | `float32` | `read_only` | °C | `confirmed` | Maximum cell temperature |
| 48711 | `cell_voltage_max` | `u16` | `read_only` | mV | `confirmed` | Maximum cell voltage |
| 48712 | `cell_voltage_min` | `u16` | `read_only` | mV | `confirmed` | Minimum cell voltage |
| 48961 | `pack1_soh` | `u16` | `read_only` | % | `confirmed` | Pack 1 state of health |
| 48962 | `pack2_soh` | `u16` | `read_only` | % | `not_fitted` | Pack 2 state of health |
| 48963 | `pack3_soh` | `u16` | `read_only` | % | `not_fitted` | Pack 3 state of health |
| 48977 | `pack1_serial_number` | `string` | `read_only` | – | `confirmed` | Pack 1 serial number (sensitive, redacted) |
| 48985 | `pack2_serial_number` | `string` | `read_only` | – | `not_fitted` | Pack 2 serial number (sensitive, redacted) |
| 48993 | `pack3_serial_number` | `string` | `read_only` | – | `not_fitted` | Pack 3 serial number (sensitive, redacted) |
| 49217 | `grid_status` | `u16` | `read_only` | – | `confirmed` | Grid status: 0 off grid, 1 on grid |
| 49218 | `bypass_ac1_power` | `float32` | `read_only` | W | `confirmed` | Bypass AC1 power |
| 49220 | `bypass_ac1_switch` | `u16` | `read_write` | – | `confirmed` | Bypass AC1 switch |

Five registers are sensitive: `serial_number` (40004), `system_group_id`
(44101) and `pack1_serial_number` to `pack3_serial_number` (48977, 48985,
48993). One register is write-only: `heartbeat` (40608), which no code path
reads.

## Open questions

The owner's capture of 2026-12-06 answers questions 1–7; each of those
answers cites the fixture's probe labels and register values. The control
probe of 2026-12-13, which is not committed, answers question 8.

1. Does address-as-is hold on this AC 5000 (40519 returns plausible floats)?

   Answer: yes. Every readable register read at its catalog address sent
   as-is, and the values with a known range decoded plausibly:
   `system_consumption_power` (40519) read `0x430E 0x0000`, 142.0 W;
   `inverter_frequency` (40594) read 50.07 Hz; `utc_time` (40514) matched
   the capture time to the second.
   `stream.WireAddress` is unchanged.

2. Which documented registers exist on the AC 5000, and which return an
   exception? In particular PV1–PV4 (48453–48459) and PV power (40523) on a
   unit with no PV input.

   Answer: all 93 readable registers exist; none returned an exception. The
   PV registers read without error as 0 W: `pv_power` (40523) and
   `pv1_power`–`pv4_power` (48453–48459), with `energy_solar` 0 kWh. Pack 2
   and pack 3 registers read zero or empty and are `not_fitted`. No register
   is `absent`.

3. Phase type (40002): a single-phase STREAM 5000 owner read 1, which the
   catalog documents as three-phase. What does this unit return?

   Answer: 2, which the catalog documents as single-phase, so `phase_type`
   is `confirmed`, not `mismatch`. All three per-phase power registers read
   0 W, so they neither support nor contradict it. The community report of
   1 on a single-phase unit is not reproduced here.

4. Which block reads are accepted: each contiguous run, and reads that bridge
   a gap between documented registers?

   Answer: every contiguous run is accepted: 28 of 28 `block` probes
   succeeded, the largest 24 words (48977–49000). No read that bridges a
   gap is: the `identity` (40002, 22 words), `time_to_soc` (40514, 14 words)
   and `faults_to_packs` (42049, 36 words) gap probes each returned
   exception 02. The mock device's gap behaviour already matches.

5. String byte order and firmware-version decoding (40004, 40012, 40015).

   Answer: strings are high byte first: `manufacturer` (40015) read
   `0x4563 0x6F46 0x6C6F 0x7700`, which decodes to `EcoFlow`, and
   `serial_number` (40004) keeps the `ES22` prefix after redaction.
   `firmware_version` (40012) read `0x0101 0x0722`, which decodes to
   1.1.7.34 with the most significant byte first.

6. SunSpec: do 40000, 40001 or 50000 answer?

   Answer: no. The three `sunspec` probes, 40000, 40001 and 50000, each
   returned exception 02.

7. Typical response time per read, and whether any read stalls.

   Answer: per-register reads took 16–206 ms, median 60 ms and mean 56 ms
   over 93 reads at a 100 ms pace; block reads took 15–161 ms. The slowest
   were `pack1_soh` 206 ms, `meter_import_limit` 177 ms and `pv4_power`
   171 ms. Nothing stalled, though the capture ran at 13:27, outside the
   :05–:07 window the community reports.

8. Optional, behind a flag: does the device accept a second TCP client while
   the first is connected?

   Answer: not under sustained polling. In the
   [control probe](#control-probe-2026-12-13) of 2026-12-13 a second client
   reading while the daemon polled timed out for 20 s while the daemon read,
   then the reverse; a read-only probe, with no writes at all, reproduced it,
   so it is connection contention. The single 319 ms read of `system_soc`
   over a second connection in the probe run of 2026-12-07 did not show it.
   The committed capture ran without `--probe-connections`, so its
   `connections` is empty. The daemon holds one connection, and device
   control shares it.

Not answered by a capture, because they need writes or long observation:
heartbeat timeout behaviour, answered by the
[control probe](#control-probe-2026-12-13); whether "View only" access
rejects writes, which no probe has tested; and the hourly stall pattern
below.

## Known trouble

Recorded from community reports so later designs do not rediscover it. None
is confirmed on the owner's device; one capture cannot show any of them.

- At a 1 s poll some users see stalls of 3 s or more near :05–:07 past the
  hour.
- EcoFlow staff say battery-point control has firmware issues.
- One user reports discharge continuing for minutes after the control link
  dropped, despite the 60 s heartbeat rule.
- System consumption power can drift from the app's figure.
- Fault and error codes (42050–42059, 48210–48219) are raw numbers only; the
  documents that explain them are not public.
