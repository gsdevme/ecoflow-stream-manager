# 04 — Telemetry

`internal/telemetry` turns decoded block reads into the views the rest of the
daemon consumes: a raw view of every polled register, a typed core of the
values whose meaning is established, and the snapshot the poller publishes
(see [`03-polling.md`](03-polling.md)). The package is pure: it does no I/O,
starts no goroutines and imports no internal package but `stream`.

## Raw view

`Table` holds one `Raw` row per register of the poll plan, 93 in all, in
address order. Each row has:

| Field | Content |
|---|---|
| `Register` | The catalog entry: name, address, type, unit, group, status, sensitive flag. |
| `Tier` | The tier of the block it is read in. |
| `Value` | The last value read, already passed through `stream.Masked`. |
| `ReadAt` | The last successful read of its block; zero means never read. |
| `Err` | The last error of its block; empty when the last read succeeded. |

A successful read sets the value, `ReadAt` and clears `Err`. A failed read
sets `Err` on every row of the block and keeps the value and `ReadAt`. The
poller owns the only live table for the whole run of the process, so values
carry over across connections and are never zeroed by a failure.

**Masking.** `stream.Masked` is the capture fixture's redaction rule applied
to one value, and `Fixture.Redact` is built on it, so the status page and a
fixture hide the same bytes. A sensitive string (`serial_number`, the three
pack serials) keeps its first four bytes, the model prefix such as `ES22`,
and its length, with every later byte replaced by `X`. Any other sensitive
value (`system_group_id`) becomes the zero value of its type. Masking happens
when a row is stored, so no consumer of a snapshot can see an unmasked
identifier.

## Typed core

`Reading` holds only confirmed, non-sensitive registers, grouped by
subsystem. Every field is a pointer: nil means the register has never been
read or, for a float, decoded to NaN or ±Inf. A real 0 is not nil. Strings
hold the sanitised `Value.String()` form (every byte outside printable ASCII
shown as `?`), never the raw text. `Build` is table-driven from register name
to setter, and `Sources()` lists the 55 source registers in table order.

| Struct | Field | Register |
|---|---|---|
| `Identity` | `Manufacturer` | `manufacturer` |
| | `FirmwareVersion` (four dotted bytes) | `firmware_version` |
| | `PhaseType` | `phase_type` |
| `System` | `DeviceTime` (UTC) | `utc_time` |
| | `DeviceCount` | `system_device_count` |
| | `MasterFlag` | `master_flag` |
| | `OnlineDeviceCount` | `online_device_count` |
| | `OnlinePackCount` | `online_pack_count` |
| `Battery` | `SOC` | `system_soc` |
| | `PowerW` | `battery_power` |
| | `FullCapacityWh` | `battery_full_capacity` |
| | `Pack1SOC`, `Pack1SOH` | `pack1_soc`, `pack1_soh` |
| | `CellTempMinC`, `CellTempMaxC` | `cell_temperature_min`, `cell_temperature_max` |
| | `CellVoltageMinMV`, `CellVoltageMaxMV` | `cell_voltage_min`, `cell_voltage_max` |
| `Grid` | `PowerW` | `grid_power` |
| | `OnGrid`: 0 is false, 1 is true, anything else nil | `grid_status` |
| `Inverter` | `ActivePowerW` | `inverter_active_power` |
| | `FrequencyHz` | `inverter_frequency` |
| `Home` | `ConsumptionW` | `system_consumption_power` |
| `Energy` | `GridImportKWh`, `GridExportKWh`, `BatteryChargeKWh`, `BatteryDischargeKWh`, `SolarKWh`, `HomeConsumptionKWh` | `energy_grid_import`, `energy_grid_export`, `energy_battery_charge`, `energy_battery_discharge`, `energy_solar`, `energy_home_consumption` |
| `Faults` | `SystemFaultCount`, `SystemFaultCodes` | `system_fault_count`, `system_fault_code_1`–`_10` |
| | `DeviceErrorCount`, `DeviceErrorCodes` | `device_error_count`, `device_error_code_1`–`_10` |
| `Settings` | `BackupReservePct` | `backup_reserve` |
| | `SOCLowerLimitPct`, `SOCUpperLimitPct` | `soc_lower_limit`, `soc_upper_limit` |
| | `BreakerCapacityA` | `breaker_capacity` |
| | `LEDBrightnessPct` | `led_brightness` |

The fault and error code lists hold the non-zero codes in code order, and
are nil when every code is zero. The energy counters are typed because two
samples about 30 hours apart agree on their unit (kWh) and direction
(rising); see [`01-register-map.md`](01-register-map.md#observations).

### Raw-only on purpose

The other 38 readable registers stay in the raw view only:

| Registers | Why |
|---|---|
| `bypass_ac1_power`, `bypass_ac1_switch` | Meaning and sign unknown; the power mirrors `battery_power` in both samples. |
| `phase_a_active_power`, `phase_b_active_power`, `phase_c_active_power` | 0 W on this single-phase unit, unexplained. |
| `pv_power`, `pv1_power`–`pv4_power` | No PV is fitted to confirm them. |
| The eight limits, `battery_charge_limit` to `grid_port_input_limit` | Whether 0 means "no limit" is unknown. |
| `max_active_output_power`, `max_active_input_power`, `charge_capability`, `discharge_capability` | Fixed ratings or variable, unknown. |
| `time_zone`, `host_election_priority` | Meaning unconfirmed. |
| `control_point` and the four target powers | Control read-backs; there is no control feature yet. |
| Pack 2 and pack 3 registers | `not_fitted` on this one-pack system. |
| `serial_number`, `pack1_serial_number`, `system_group_id` | Sensitive; shown masked in the raw view only. |

There are no derived figures: no power balance, net flow or
self-consumption.

## Signs

Every power is exactly as the device reports it, with the catalog's
convention: battery + charge / − discharge; grid + import / − export;
inverter + generation / − charge. Nothing is re-signed.

**Unconfirmed hypothesis**, which nothing relies on: in both samples
`inverter_active_power` ≈ `system_consumption_power` + `grid_power`
(134 = 140 + (−6) on 2026-12-07; 147 ≈ 142 + 8 on 2026-12-06). Read
literally, that would make `grid_power` positive when exporting, against the
catalog. Both samples were taken while discharging at about 140 W, so the
signs under charge are untested.

## Snapshot

The poller publishes a `Snapshot` after every read and every change of link
state. It is immutable once published and safe to read from any goroutine.

| Field | Content |
|---|---|
| `At` | When it was published. |
| `Rows` | A copy of the raw view. |
| `Reading` | The typed core built from `Rows`. |
| `Tiers` | Always three, identity, fast, slow: interval (0 for identity), last complete pass, last pass duration, and counts of passes, partial passes, exceptions and overruns. |
| `IdentityRead` | True once every identity block has read successfully at least once since process start; a reconnect does not reset it. |
| `DeviceID` | The first 12 lower-case hex characters of `sha256` of the serial number, `""` until the identity block has read or when the serial reads empty; carried over across reconnects. |
| `Link` | State (`connecting`, `connected` or `backoff`), since when, the next retry (backoff only), and counters since process start: connections (`Link.Reconnects()` is connections − 1, and 0 before any), dial failures, successful reads, exceptions, timeouts, transport errors, slow reads, the slowest read (block, duration, request start time), and the last error with its time. |
| `Control` | The poller's reconcile status: state, reason, since, read-back, wanted hold and target, heartbeat, write counts, last error, last release; zero when control is off. |
| `Minutes` | 60 buckets of slow reads and failures by UTC minute past the hour of the request start; see [`03-polling.md`](03-polling.md#minute-buckets). |
| `Oddities` | The recent oddities, oldest first seen first. |

### Device ID

`Table.Update` computes the device ID when it stores a `serial_number`
field: from the decoded text (`Value.Text`, already trimmed of trailing NUL
and space, not the sanitised `String()`), before the value is masked. The
masking rule is unchanged: the raw row still holds `ES22XXXXXXXXXXXX`, and
the device ID is the only other form of the serial that leaves the poller.
A serial that reads empty gives no ID.

The hash is unkeyed, so the ID is not a secret: anyone who knows the serial's
prefix could brute-force the rest from it. That is accepted for a private
broker. MQTT publishing uses the ID in topics, unique IDs and log lines
(see [`07-mqtt-home-assistant.md`](07-mqtt-home-assistant.md)).

### Ready and Stale

`Ready(now)` gives true or false and a reason:

| Condition, checked in order | Result |
|---|---|
| `IdentityRead` is false | `identity not read` |
| The fast tier has never completed a pass | `fast tier never completed` |
| The fast tier's last complete pass is more than 3 × the fast interval before `now` | `fast tier stale <age>`, the age truncated to the second, such as `fast tier stale 42s` |
| Otherwise | ready, reason `ready` |

Nothing else counts: not the slow tier, not Modbus exceptions, not the link
state as such. `Readiness(now)` gives the same answer as one line of text,
`ready` or `not ready: <reason>`, which `/readyz` and the status page both
show.

`Stale(row, now)` is true when the row's age is strictly greater than 3 × its
tier's interval. A row never read, and an identity row, is never stale.

### Sources of a typed field

`SourcesOf(r, field)` returns the names of the registers a typed field is
built from, given a pointer to that field of `r` (one register for most
fields, ten for a list of fault or error codes), from the same source table
`Build` uses. `Snapshot.SourceRows(field)`, given a pointer into the
snapshot's `Reading`, returns those raw rows, so a consumer can show a typed
value's age and stale mark without repeating the mapping. The shape of
`Reading` itself is unchanged.

### Reconcile status

`Snapshot.Control` is the poller's reconcile status when control is on
(see [`08-device-control.md`](08-device-control.md#reconcile)), and the zero
value when it is off. It is not part of the typed core. `State` is one of
`off`, `idle`, `holding`, `releasing` and `fault` (the `Control*`
constants); `Reason` explains `off` (`connection cannot write`) and is
otherwise empty. The read-back (`PointRead`, `TargetRead`, `ReadAt`) is the
last control read, and `WantHold`, `WantTargetW` and `Until` what the plan
wanted at the last decision.

`LastReleaseReason` is a `ReleaseReason`, `""` until the first release:
`window_ended`, `plan_changed`, `start_up`, `stale_override`, `fault`,
`target_not_held` or `shutdown`. `ReleaseReasons()` returns them in that
order, a new slice on each call; it is the one definition of the reasons.

## Oddities

The poller checks every successful read's decoded, unmasked values and
records an oddity for:

| Kind | Rule |
|---|---|
| `not_finite` | A `float32` register that decoded to NaN or ±Inf. |
| `soc_out_of_range` | `system_soc` or `pack1_soc` outside 0–100. |
| `grid_status_unknown` | `grid_status` other than 0 or 1. |
| `frequency_out_of_range` | `inverter_frequency` outside 45–65 Hz. |
| `energy_decreased` | An `energy_*` counter lower than its previous finite reading in this process, across reconnects; nothing is compared across restarts. |

Each (register, kind) pair is kept once, with its latest value, first and
last seen times and a count, and is logged only on its first occurrence.
At most 32 are kept: a new pair arriving at the cap evicts the entry seen
least recently.
