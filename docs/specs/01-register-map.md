# 01 — Register map

The STREAM AC 5000 is read over Modbus TCP with holding registers. This page
is the register map as built in `internal/stream/table.go`: what EcoFlow
documents, the protocol facts the code relies on, and what is still open.

No register is trusted until a committed capture from the owner's device
confirms it. Until then every register's status is `documented`.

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
  implements no other function.
- **The catalog address goes on the wire as-is.** Reading "40519" sends
  address 40519, not 518 or 40518. The official example, the integration and
  community captures agree. In code the convention is declared in
  `stream.WireAddress`; a contrary capture means changing it there and also
  revisiting `Fixture.WordMap`, the mock device's word map and the fixed
  block, gap and SunSpec probe spans, which all assume catalog address equals
  wire address.
- Big-endian bytes; 32-bit values and floats are high word first. Strings are
  two ASCII characters per register, high byte first (integration behaviour;
  the catalog's wording is ambiguous).
- No scale factors: integers and IEEE-754 floats are already in the stated
  unit.
- Unassigned addresses return exception 02 (community). Register 40608 is
  write-only and errors on read (community). The mock device models both;
  neither is confirmed on the AC 5000.
- Not SunSpec, as far as anyone has tested: 40001 returns exception 02.
- Enabled in the EcoFlow app under Third-party control. Requires firmware
  around 1.1.7.28 or later.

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
| `documented` | In the catalog; not yet seen on a device. Every register ships with this status. |
| `confirmed` | A committed capture shows a successful read that decodes plausibly. |
| `absent` | The capture shows an exception on this model: the AC 5000 does not have the register. |
| `not_fitted` | The capture shows an exception or an empty value that the installation explains, such as a pack 2 or pack 3 register on this one-pack system. Nothing is learned about the model. |
| `mismatch` | The register reads, but disagrees with the catalog; this page says how. |

A register becomes `confirmed`, `absent`, `not_fitted` or `mismatch` only from
a committed capture, reading the recorded topology first. Every `absent`,
`not_fitted` and `mismatch` is recorded here with what was seen.

## Registers

94 registers, in address order, generated from `stream.All()`.

| Address | Name | Type | Access | Unit | Status | Meaning |
|---|---|---|---|---|---|---|
| 40002 | `phase_type` | `u16` | `read_only` | – | `documented` | Phase type: 1 three-phase, 2 single-phase |
| 40004 | `serial_number` | `string` | `read_only` | – | `documented` | Serial number (sensitive, redacted) |
| 40012 | `firmware_version` | `u32` | `read_only` | – | `documented` | Firmware version, four bytes |
| 40015 | `manufacturer` | `string` | `read_only` | – | `documented` | Manufacturer |
| 40023 | `inverter_active_power` | `s16` | `read_only` | W | `documented` | Inverter total active power, + generation / − charge |
| 40514 | `utc_time` | `u32` | `read_only` | s | `documented` | UTC time |
| 40518 | `time_zone` | `s16` | `read_only` | – | `documented` | Time zone, UTC offset × 4 (documented as unused) |
| 40519 | `system_consumption_power` | `float32` | `read_only` | W | `documented` | System consumption power |
| 40521 | `grid_power` | `float32` | `read_only` | W | `documented` | Grid power, + import / − export |
| 40523 | `pv_power` | `float32` | `read_only` | W | `documented` | PV power |
| 40525 | `battery_power` | `float32` | `read_only` | W | `documented` | Battery power, + charge / − discharge |
| 40527 | `system_soc` | `u16` | `read_only` | % | `documented` | System state of charge |
| 40536 | `backup_reserve` | `u16` | `read_write` | % | `documented` | Backup reserve, 0–100 |
| 40540 | `breaker_capacity` | `u16` | `read_write` | A | `documented` | Breaker capacity, 0–120, default 32 |
| 40541 | `led_brightness` | `u16` | `read_write` | % | `documented` | LED brightness |
| 40546 | `max_active_output_power` | `u32` | `read_only` | W | `documented` | Maximum active output power |
| 40548 | `max_active_input_power` | `u32` | `read_only` | W | `documented` | Maximum active input power |
| 40552 | `battery_full_capacity` | `u32` | `read_only` | Wh | `documented` | Full capacity |
| 40594 | `inverter_frequency` | `float32` | `read_only` | Hz | `documented` | Inverter frequency |
| 40608 | `heartbeat` | `u16` | `write_only` | – | `documented` | Heartbeat; write 1 at least every 60 s. Never read |
| 42049 | `system_fault_count` | `u16` | `read_only` | – | `documented` | System fault count |
| 42050 | `system_fault_code_1` | `u16` | `read_only` | – | `documented` | System fault code 1 |
| 42051 | `system_fault_code_2` | `u16` | `read_only` | – | `documented` | System fault code 2 |
| 42052 | `system_fault_code_3` | `u16` | `read_only` | – | `documented` | System fault code 3 |
| 42053 | `system_fault_code_4` | `u16` | `read_only` | – | `documented` | System fault code 4 |
| 42054 | `system_fault_code_5` | `u16` | `read_only` | – | `documented` | System fault code 5 |
| 42055 | `system_fault_code_6` | `u16` | `read_only` | – | `documented` | System fault code 6 |
| 42056 | `system_fault_code_7` | `u16` | `read_only` | – | `documented` | System fault code 7 |
| 42057 | `system_fault_code_8` | `u16` | `read_only` | – | `documented` | System fault code 8 |
| 42058 | `system_fault_code_9` | `u16` | `read_only` | – | `documented` | System fault code 9 |
| 42059 | `system_fault_code_10` | `u16` | `read_only` | – | `documented` | System fault code 10 |
| 42081 | `online_pack_count` | `u16` | `read_only` | – | `documented` | Online pack count (0–12) |
| 42082 | `pack1_soc` | `u16` | `read_only` | % | `documented` | Pack 1 state of charge |
| 42083 | `pack2_soc` | `u16` | `read_only` | % | `documented` | Pack 2 state of charge |
| 42084 | `pack3_soc` | `u16` | `read_only` | % | `documented` | Pack 3 state of charge |
| 42161 | `energy_grid_import` | `float32` | `read_only` | kWh | `documented` | Lifetime grid import energy |
| 42177 | `energy_grid_export` | `float32` | `read_only` | kWh | `documented` | Lifetime grid export energy |
| 42225 | `energy_battery_charge` | `float32` | `read_only` | kWh | `documented` | Lifetime battery charge energy |
| 42241 | `energy_battery_discharge` | `float32` | `read_only` | kWh | `documented` | Lifetime battery discharge energy |
| 42257 | `energy_solar` | `float32` | `read_only` | kWh | `documented` | Lifetime solar energy |
| 44097 | `system_device_count` | `u16` | `read_only` | – | `documented` | System device count |
| 44098 | `master_flag` | `u16` | `read_only` | – | `documented` | Master flag |
| 44099 | `online_device_count` | `u16` | `read_only` | – | `documented` | Online device count |
| 44100 | `host_election_priority` | `u16` | `read_write` | – | `documented` | Host election priority |
| 44101 | `system_group_id` | `u32` | `read_only` | – | `documented` | System group ID (sensitive, redacted) |
| 44609 | `energy_home_consumption` | `float32` | `read_only` | kWh | `documented` | Lifetime home consumption energy |
| 44865 | `phase_a_active_power` | `float32` | `read_only` | W | `documented` | Phase A active power |
| 44867 | `phase_b_active_power` | `float32` | `read_only` | W | `documented` | Phase B active power |
| 44869 | `phase_c_active_power` | `float32` | `read_only` | W | `documented` | Phase C active power |
| 45121 | `charge_capability` | `u16` | `read_only` | W | `documented` | Charge capability |
| 45122 | `discharge_capability` | `u16` | `read_only` | W | `documented` | Discharge capability |
| 45633 | `battery_charge_limit` | `u32` | `read_write` | W | `documented` | Battery charge limit |
| 45635 | `battery_discharge_limit` | `u32` | `read_write` | W | `documented` | Battery discharge limit |
| 45637 | `meter_import_limit` | `u32` | `read_write` | W | `documented` | Meter import limit |
| 45639 | `meter_export_limit` | `u32` | `read_write` | W | `documented` | Meter export (feed-in) limit |
| 45641 | `inverter_output_limit` | `u32` | `read_write` | W | `documented` | Inverter output limit |
| 45643 | `inverter_input_limit` | `u32` | `read_write` | W | `documented` | Inverter input limit |
| 45645 | `grid_port_output_limit` | `u32` | `read_write` | W | `documented` | Grid-port output limit |
| 45647 | `grid_port_input_limit` | `u32` | `read_write` | W | `documented` | Grid-port input limit |
| 45649 | `control_point` | `u16` | `read_write` | – | `documented` | Control point: 0 none, 1 battery, 2 meter, 3 inverter, 4 grid port |
| 45650 | `battery_target_power` | `s16` | `read_write` | W | `documented` | Battery target power |
| 45651 | `meter_target_power` | `s16` | `read_write` | W | `documented` | Meter target power |
| 45652 | `inverter_target_power` | `s16` | `read_write` | W | `documented` | Inverter target power |
| 45653 | `grid_port_target_power` | `s16` | `read_write` | W | `documented` | Grid-port target power |
| 48209 | `device_error_count` | `u16` | `read_only` | – | `documented` | Device error count |
| 48210 | `device_error_code_1` | `u16` | `read_only` | – | `documented` | Device error code 1 |
| 48211 | `device_error_code_2` | `u16` | `read_only` | – | `documented` | Device error code 2 |
| 48212 | `device_error_code_3` | `u16` | `read_only` | – | `documented` | Device error code 3 |
| 48213 | `device_error_code_4` | `u16` | `read_only` | – | `documented` | Device error code 4 |
| 48214 | `device_error_code_5` | `u16` | `read_only` | – | `documented` | Device error code 5 |
| 48215 | `device_error_code_6` | `u16` | `read_only` | – | `documented` | Device error code 6 |
| 48216 | `device_error_code_7` | `u16` | `read_only` | – | `documented` | Device error code 7 |
| 48217 | `device_error_code_8` | `u16` | `read_only` | – | `documented` | Device error code 8 |
| 48218 | `device_error_code_9` | `u16` | `read_only` | – | `documented` | Device error code 9 |
| 48219 | `device_error_code_10` | `u16` | `read_only` | – | `documented` | Device error code 10 |
| 48453 | `pv1_power` | `float32` | `read_only` | W | `documented` | PV1 power |
| 48455 | `pv2_power` | `float32` | `read_only` | W | `documented` | PV2 power |
| 48457 | `pv3_power` | `float32` | `read_only` | W | `documented` | PV3 power |
| 48459 | `pv4_power` | `float32` | `read_only` | W | `documented` | PV4 power |
| 48705 | `soc_lower_limit` | `u16` | `read_write` | % | `documented` | Lower state-of-charge limit |
| 48706 | `soc_upper_limit` | `u16` | `read_write` | % | `documented` | Upper state-of-charge limit |
| 48707 | `cell_temperature_min` | `float32` | `read_only` | °C | `documented` | Minimum cell temperature |
| 48709 | `cell_temperature_max` | `float32` | `read_only` | °C | `documented` | Maximum cell temperature |
| 48711 | `cell_voltage_max` | `u16` | `read_only` | mV | `documented` | Maximum cell voltage |
| 48712 | `cell_voltage_min` | `u16` | `read_only` | mV | `documented` | Minimum cell voltage |
| 48961 | `pack1_soh` | `u16` | `read_only` | % | `documented` | Pack 1 state of health |
| 48962 | `pack2_soh` | `u16` | `read_only` | % | `documented` | Pack 2 state of health |
| 48963 | `pack3_soh` | `u16` | `read_only` | % | `documented` | Pack 3 state of health |
| 48977 | `pack1_serial_number` | `string` | `read_only` | – | `documented` | Pack 1 serial number (sensitive, redacted) |
| 48985 | `pack2_serial_number` | `string` | `read_only` | – | `documented` | Pack 2 serial number (sensitive, redacted) |
| 48993 | `pack3_serial_number` | `string` | `read_only` | – | `documented` | Pack 3 serial number (sensitive, redacted) |
| 49217 | `grid_status` | `u16` | `read_only` | – | `documented` | Grid status: 0 off grid, 1 on grid |
| 49218 | `bypass_ac1_power` | `float32` | `read_only` | W | `documented` | Bypass AC1 power |
| 49220 | `bypass_ac1_switch` | `u16` | `read_write` | – | `documented` | Bypass AC1 switch |

Five registers are sensitive: `serial_number` (40004), `system_group_id`
(44101) and `pack1_serial_number` to `pack3_serial_number` (48977, 48985,
48993). One register is write-only: `heartbeat` (40608), which no code path
reads.

## Open questions

The owner's capture answers these. Each answer is written here, with the
evidence, once the fixture is committed.

1. Does address-as-is hold on this AC 5000 (40519 returns plausible floats)?

   Answer:

2. Which documented registers exist on the AC 5000, and which return an
   exception? In particular PV1–PV4 (48453–48459) and PV power (40523) on a
   unit with no PV input.

   Answer:

3. Phase type (40002): a single-phase STREAM 5000 owner read 1, which the
   catalog documents as three-phase. What does this unit return?

   Answer:

4. Which block reads are accepted: each contiguous run, and reads that bridge
   a gap between documented registers?

   Answer:

5. String byte order and firmware-version decoding (40004, 40012, 40015).

   Answer:

6. SunSpec: do 40000, 40001 or 50000 answer?

   Answer:

7. Typical response time per read, and whether any read stalls.

   Answer:

8. Optional, behind a flag: does the device accept a second TCP client while
   the first is connected?

   Answer:

Not answered by a capture, because they need writes or long observation:
heartbeat timeout behaviour, whether "View only" access rejects writes, and
the hourly stall pattern below.

## Known trouble

Recorded from community reports so later designs do not rediscover it. None
is confirmed on the owner's device.

- At a 1 s poll some users see stalls of 3 s or more near :05–:07 past the
  hour.
- EcoFlow staff say battery-point control has firmware issues.
- One user reports discharge continuing for minutes after the control link
  dropped, despite the 60 s heartbeat rule.
- System consumption power can drift from the app's figure.
- Fault and error codes (42050–42059, 48210–48219) are raw numbers only; the
  documents that explain them are not public.
