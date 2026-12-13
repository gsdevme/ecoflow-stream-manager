# 07 — MQTT and Home Assistant

The MQTT bridge exposes the device's readings to Home Assistant through MQTT
discovery: it publishes the discovery configs, the state document and the
availability payloads below. With device control off (the default) that is
all it does: it subscribes to nothing and nothing it receives reaches the
device. With `CONTROL_ENABLED=true` it also publishes the plan state
document and the control entities, and subscribes to the two plan topics,
`<base>/plan/set` for commands from Home Assistant and `<base>/plan` to
recover its own retained plan after a restart (see
[Control entities](#control-entities) and
[`08-device-control.md`](08-device-control.md)).

The payloads are built by `internal/homeassistant`, a pure package: no I/O,
no clock (callers pass `now`), no goroutines, and no internal import but
`telemetry` and `stream`. Every topic and unique ID is keyed by the device
ID, the first 12 hex characters of `sha256` of the serial number (see
[`04-telemetry.md`](04-telemetry.md#device-id)). The serial number, full or
masked, never appears in a topic, payload or unique ID.

## Topics

With `MQTT_TOPIC_PREFIX` (default `ecoflow-stream`), `HA_DISCOVERY_PREFIX`
(default `homeassistant`) and the device ID `<id>`:

| Topic | Payload | Retained |
|---|---|---|
| `<prefix>/<id>` | the base topic, `~` in discovery payloads; nothing is published to it | — |
| `<prefix>/<id>/state` | the state document (JSON) | yes |
| `<prefix>/<id>/availability` | bridge availability: `online` / `offline`; also the Last Will | yes |
| `<prefix>/<id>/device` | device availability: `online` / `offline` | yes |
| `<prefix>/<id>/plan` | the plan state document (JSON), with control on only; see [Control entities](#control-entities) | yes |
| `<prefix>/<id>/plan/set` | plan commands from Home Assistant, with control on only; the `control_cancel` button presses it | no |
| `<discovery>/<component>/<id>_<key>/config` | one discovery config per entity | yes |

Every publish is QoS 1 and retained. With control off the bridge subscribes
to nothing; with control on it subscribes, on every connection, to
`<prefix>/<id>/plan/set` (retain handling 2, so a retained command is never
replayed) and `<prefix>/<id>/plan` (retain handling 0), and publishes
nothing to `plan/set`.

## Entities

One table, `homeassistant.Entities()`, in the order below. Each row names the
typed field it reads, and every register in `telemetry.Sources()` feeds
exactly one row except `manufacturer`. The key is the state-document key and
the suffix of the unique ID and the discovery topic; once published it is
permanent, because renaming it orphans the entity in Home Assistant.

Columns: **Comp** `sensor` or `binary_sensor`; **Class** `device_class`;
**State class** `state_class`; **Cat** `entity_category`; **Prec**
`suggested_display_precision`; **Source** the typed field in
`telemetry.Reading` (or the snapshot, for bridge health) and its register. A
dash means the key is omitted.

### Enabled by default (14)

| Key | Comp | Name | Class | State class | Unit | Cat | Prec | Source |
|---|---|---|---|---|---|---|---|---|
| `battery_soc` | sensor | Battery state of charge | `battery` | `measurement` | `%` | — | — | `Battery.SOC` ← `system_soc` |
| `battery_power` | sensor | Battery power | `power` | `measurement` | `W` | — | 0 | `Battery.PowerW` ← `battery_power` |
| `grid_port_power` | sensor | Grid port power | `power` | `measurement` | `W` | — | 0 | `Grid.PowerW` ← `grid_power` |
| `ac_output_power` | sensor | AC output power | `power` | `measurement` | `W` | — | 0 | `Home.ConsumptionW` ← `system_consumption_power` |
| `inverter_power` | sensor | Inverter power | `power` | `measurement` | `W` | — | 0 | `Inverter.ActivePowerW` ← `inverter_active_power` |
| `on_grid` | binary_sensor | On grid | `power` | — | — | — | — | `Grid.OnGrid` ← `grid_status` |
| `grid_port_import_energy` | sensor | Grid port import energy | `energy` | `total_increasing` | `kWh` | — | 2 | `Energy.GridImportKWh` ← `energy_grid_import` |
| `grid_port_export_energy` | sensor | Grid port export energy | `energy` | `total_increasing` | `kWh` | — | 2 | `Energy.GridExportKWh` ← `energy_grid_export` |
| `battery_charge_energy` | sensor | Battery charge energy | `energy` | `total_increasing` | `kWh` | — | 2 | `Energy.BatteryChargeKWh` ← `energy_battery_charge` |
| `battery_discharge_energy` | sensor | Battery discharge energy | `energy` | `total_increasing` | `kWh` | — | 2 | `Energy.BatteryDischargeKWh` ← `energy_battery_discharge` |
| `solar_energy` | sensor | Solar energy | `energy` | `total_increasing` | `kWh` | — | 2 | `Energy.SolarKWh` ← `energy_solar` |
| `ac_output_energy` | sensor | AC output energy | `energy` | `total_increasing` | `kWh` | — | 2 | `Energy.HomeConsumptionKWh` ← `energy_home_consumption` |
| `device_connected` | binary_sensor | Device connected | `connectivity` | — | — | `diagnostic` | — | `Link.State == LinkConnected` (bridge health) |
| `last_update` | sensor | Last update | `timestamp` | — | — | `diagnostic` | — | `Tier(TierFast).LastComplete` (bridge health) |

### Disabled by default (24)

| Key | Comp | Name | Class | State class | Unit | Cat | Prec | Source |
|---|---|---|---|---|---|---|---|---|
| `battery_full_capacity` | sensor | Battery full capacity | `energy_storage` | `measurement` | `Wh` | — | — | `Battery.FullCapacityWh` ← `battery_full_capacity` |
| `pack1_soc` | sensor | Pack 1 state of charge | `battery` | `measurement` | `%` | — | — | `Battery.Pack1SOC` ← `pack1_soc` |
| `pack1_soh` | sensor | Pack 1 state of health | — | `measurement` | `%` | `diagnostic` | — | `Battery.Pack1SOH` ← `pack1_soh` |
| `cell_temperature_min` | sensor | Cell temperature min | `temperature` | `measurement` | `°C` | — | 1 | `Battery.CellTempMinC` ← `cell_temperature_min` |
| `cell_temperature_max` | sensor | Cell temperature max | `temperature` | `measurement` | `°C` | — | 1 | `Battery.CellTempMaxC` ← `cell_temperature_max` |
| `cell_voltage_min` | sensor | Cell voltage min | `voltage` | `measurement` | `mV` | — | — | `Battery.CellVoltageMinMV` ← `cell_voltage_min` |
| `cell_voltage_max` | sensor | Cell voltage max | `voltage` | `measurement` | `mV` | — | — | `Battery.CellVoltageMaxMV` ← `cell_voltage_max` |
| `inverter_frequency` | sensor | Inverter frequency | `frequency` | `measurement` | `Hz` | — | 2 | `Inverter.FrequencyHz` ← `inverter_frequency` |
| `device_count` | sensor | System device count | — | `measurement` | — | `diagnostic` | — | `System.DeviceCount` ← `system_device_count` |
| `online_device_count` | sensor | Online device count | — | `measurement` | — | `diagnostic` | — | `System.OnlineDeviceCount` ← `online_device_count` |
| `online_pack_count` | sensor | Online pack count | — | `measurement` | — | `diagnostic` | — | `System.OnlinePackCount` ← `online_pack_count` |
| `master_flag` | sensor | Master flag | — | — | — | `diagnostic` | — | `System.MasterFlag` ← `master_flag` |
| `system_fault_count` | sensor | System fault count | — | `measurement` | — | `diagnostic` | — | `Faults.SystemFaultCount` ← `system_fault_count` |
| `system_fault_codes` | sensor | System fault codes | — | — | — | `diagnostic` | — | `Faults.SystemFaultCodes` ← `system_fault_code_1`–`_10` |
| `device_error_count` | sensor | Device error count | — | `measurement` | — | `diagnostic` | — | `Faults.DeviceErrorCount` ← `device_error_count` |
| `device_error_codes` | sensor | Device error codes | — | — | — | `diagnostic` | — | `Faults.DeviceErrorCodes` ← `device_error_code_1`–`_10` |
| `backup_reserve` | sensor | Backup reserve | — | — | `%` | `diagnostic` | — | `Settings.BackupReservePct` ← `backup_reserve` |
| `soc_lower_limit` | sensor | SoC lower limit | — | — | `%` | `diagnostic` | — | `Settings.SOCLowerLimitPct` ← `soc_lower_limit` |
| `soc_upper_limit` | sensor | SoC upper limit | — | — | `%` | `diagnostic` | — | `Settings.SOCUpperLimitPct` ← `soc_upper_limit` |
| `breaker_capacity` | sensor | Breaker capacity | `current` | — | `A` | `diagnostic` | — | `Settings.BreakerCapacityA` ← `breaker_capacity` |
| `led_brightness` | sensor | LED brightness | — | — | `%` | `diagnostic` | — | `Settings.LEDBrightnessPct` ← `led_brightness` |
| `firmware_version` | sensor | Firmware version | — | — | — | `diagnostic` | — | `Identity.FirmwareVersion` ← `firmware_version` |
| `phase_type` | sensor | Phase type | — | — | — | `diagnostic` | — | `Identity.PhaseType` ← `phase_type` |
| `device_time` | sensor | Device time | `timestamp` | — | — | `diagnostic` | — | `System.DeviceTime` ← `utc_time` |

38 entities: 36 from the typed core (37 typed fields, less the
manufacturer) and 2 bridge-health entities. Two typed fields are placed by
decision:

- **The manufacturer has no entity.** The device block carries the constant
  `EcoFlow`, so discovery does not depend on a register value.
- **`master_flag`** is a disabled diagnostic sensor, next to the device and
  pack counts.

Class choices:

- Signed powers are one signed sensor each, never split. The sign of
  `battery_power` (+ charge / − discharge) and `inverter_power`
  (+ generation / − charge) is the catalog's.
- Lifetime counters are `energy` / `total_increasing` / `kWh`, with no
  `last_reset`. Whether this unit ever resets its counters is unknown, and
  `total_increasing` turns a reset into a new meter cycle where `total` would
  book the whole lifetime figure as negative energy. The cost is that a
  spurious read far below the last value counts as a reset and adds the
  counter again; missing and non-finite values are published as `null`, so
  only a real low number from the device can do it.
- `pack1_soh` has no device class: the `battery` class means charge level,
  and state of health is not that. It keeps `%` and `measurement`.
- Settings carry no `state_class`, so Home Assistant keeps no long-term
  statistics for values that change only when someone changes them. Sensors
  cannot take the `config` category, so they are `diagnostic`.
- Fault and error codes are a text sensor: the non-zero codes joined with
  `, `, or `none` when the count has been read and no code is set, exactly
  as the status page formats them.
- `phase_type` publishes the register's number (1 three-phase, 2
  single-phase), not a label.
- `battery_full_capacity` uses `energy_storage`, Home Assistant's class for
  stored energy, which allows `measurement`; `energy` would require `total`
  or `total_increasing`.

**Grid port and Energy dashboard.** The Stream AC is a plug-in unit: its
grid port is its own AC connection to the house circuit, and its AC output
is its own output socket. `grid_port_power` and the two grid port energy
counters measure that port, not the house's meter. They belong in the Energy
dashboard as the house's grid consumption and return only if nothing else in
the house draws from or feeds the grid; otherwise they describe the unit's
own exchange with the house circuit, which is why the entity names say "grid
port". The sign of `grid_port_power` (+ import / − export by the catalog) is
unconfirmed, as [`04-telemetry.md`](04-telemetry.md#signs) records.

## Discovery payloads

`Config.BuildDiscovery` returns one config per entity, in table order, each
published retained to `<discovery>/<component>/<id>_<key>/config`. Every
config carries:

- `~`, the base topic `<prefix>/<id>`; only `~` is abbreviated.
- `name`, `unique_id` (`<id>_<key>`), `object_id`
  (`<HA_OBJECT_ID_PREFIX>_<key>`) and `default_entity_id`
  (`<component>.<HA_OBJECT_ID_PREFIX>_<key>`). Current Home Assistant cores
  read `default_entity_id` and ignore `object_id`; older ones read only
  `object_id`; both are sent.
- `state_topic` (`~/state`) and `value_template`.
- The availability keys of its row (below).
- The row's class keys when non-empty: `device_class`, `state_class`,
  `unit_of_measurement`, `entity_category`, and
  `suggested_display_precision` when the row has a precision.
- `"enabled_by_default": false` on a disabled row; an enabled row omits the
  key, whose default is true.
- The device block.

Keys are in `encoding/json`'s sorted map order, so two builds are
byte-equal.

Availability, by row:

- A reading entity lists both topics and needs both:
  `"availability": [{"topic": "<base>/availability", …}, {"topic": "<base>/device", …}]`
  with `"availability_mode": "all"`. The list entries use full topics rather
  than `~/…`, so they do not rely on `~` expansion inside list items. Each
  entry spells out `payload_available: online` and
  `payload_not_available: offline`, Home Assistant's defaults.
- A bridge-health entity (`device_connected`, `last_update`) uses
  `"availability_topic": "~/availability"` with `payload_available` and
  `payload_not_available`, so it stays available while the device is not.

The device block is the same on every entity:

```json
{
  "identifiers": ["0123456789ab"],
  "manufacturer": "EcoFlow",
  "model": "STREAM AC 5000",
  "name": "EcoFlow STREAM",
  "sw_version": "1.1.7.34"
}
```

`sw_version` is the typed firmware version when the configs are built,
omitted while it is nil.

Value templates:

- A sensor: `{{ value_json.<key> }}`. A JSON `null` renders as `None`, which
  Home Assistant's MQTT sensor treats as unknown.
- A binary sensor:
  `{% if value_json.<key> is none %}None{% elif value_json.<key> %}ON{% else %}OFF{% endif %}`
  with `payload_on: ON`, `payload_off: OFF`, so a missing value is unknown
  rather than `OFF`; for `on_grid`, `OFF` would read as an outage.

The examples use the fake device ID `0123456789ab` and the default prefixes.
`internal/homeassistant/testdata/discovery/` holds these and four more as
golden files.

An enabled sensor, `homeassistant/sensor/0123456789ab_battery_power/config`:

```json
{
  "availability": [
    {"payload_available": "online", "payload_not_available": "offline", "topic": "ecoflow-stream/0123456789ab/availability"},
    {"payload_available": "online", "payload_not_available": "offline", "topic": "ecoflow-stream/0123456789ab/device"}
  ],
  "availability_mode": "all",
  "default_entity_id": "sensor.ecoflow_stream_battery_power",
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"},
  "device_class": "power",
  "name": "Battery power",
  "object_id": "ecoflow_stream_battery_power",
  "state_class": "measurement",
  "state_topic": "~/state",
  "suggested_display_precision": 0,
  "unique_id": "0123456789ab_battery_power",
  "unit_of_measurement": "W",
  "value_template": "{{ value_json.battery_power }}",
  "~": "ecoflow-stream/0123456789ab"
}
```

A bridge-health entity,
`homeassistant/binary_sensor/0123456789ab_device_connected/config`:

```json
{
  "availability_topic": "~/availability",
  "default_entity_id": "binary_sensor.ecoflow_stream_device_connected",
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"},
  "device_class": "connectivity",
  "entity_category": "diagnostic",
  "name": "Device connected",
  "object_id": "ecoflow_stream_device_connected",
  "payload_available": "online",
  "payload_not_available": "offline",
  "payload_off": "OFF",
  "payload_on": "ON",
  "state_topic": "~/state",
  "unique_id": "0123456789ab_device_connected",
  "value_template": "{% if value_json.device_connected is none %}None{% elif value_json.device_connected %}ON{% else %}OFF{% endif %}",
  "~": "ecoflow-stream/0123456789ab"
}
```

## Control entities

With control on (`Config.Control`), `BuildDiscovery` appends the configs of
a second table, `homeassistant.ControlEntities()`, after the 38 above: 46
configs in all. With control off it returns the 38 unchanged. The eight
control entities describe the daemon, not the device's readings, so every
one uses bridge availability only (`availability_topic: ~/availability`
with `payload_available` and `payload_not_available`), as the bridge-health
entities do. All are enabled by default.

| Key | Comp | Name | Class | Cat | Value / config |
|---|---|---|---|---|---|
| `control_state` | sensor | Control state | `enum`, options `off`, `idle`, `holding`, `releasing`, `fault` | — | `{{ value_json.control.state }}` |
| `control_mode` | sensor | Control mode | `enum`, options `none`, `charge`, `discharge` | — | `{{ value_json.active.mode if value_json.active else 'none' }}` |
| `control_power` | sensor | Control power | `power`, `measurement`, `W`, precision 0 | — | `{% if value_json.active %}{{ value_json.active.power if value_json.active.mode == 'charge' else -value_json.active.power }}{% else %}None{% endif %}` |
| `control_until` | sensor | Control until | `timestamp` | — | `{{ value_json.active.until if value_json.active else None }}` |
| `control_plan` | sensor | Control plan | — | — | `{{ value_json.windows \| count }}`, with `json_attributes_topic: ~/plan` and `json_attributes_template: {{ {'windows': value_json.windows, 'revision': value_json.revision, 'accepted_at': value_json.accepted_at, 'source': value_json.source} \| tojson }}` |
| `control_last_rejection` | sensor | Control last rejection | — | `diagnostic` | `{{ value_json.rejected.reason if value_json.rejected else None }}` |
| `control_last_release` | sensor | Last release | `enum`, options from `telemetry.ReleaseReasons()`: `window_ended`, `plan_changed`, `start_up`, `stale_override`, `fault`, `target_not_held`, `shutdown` | `diagnostic` | `{{ value_json.control.last_release_reason if value_json.control.last_release_reason else None }}`, with `json_attributes_topic: ~/plan` and `json_attributes_template: {{ {'at': value_json.control.last_release_at} \| tojson }}` |
| `control_cancel` | button | Cancel plan | — | — | `command_topic: ~/plan/set`, `payload_press: {"windows":[]}`, `qos: 1`, `retain: false` |

Every control config carries `~`, `name`, `unique_id` (`<id>_<key>`),
`object_id`, `default_entity_id` (`sensor.…` or `button.…`), the shared
device block, the bridge availability keys and the row's non-empty class
keys. A control sensor carries `state_topic: ~/plan` and its own
`value_template`, plus `options` for an enum and the JSON attribute keys
where the table lists them; only `control_power` carries
`suggested_display_precision`. The button carries `command_topic`,
`payload_press`, `qos` and `retain`, and neither `state_topic` nor
`value_template`. Discovery topics are
`<discovery>/sensor/<id>_control_*/config` and
`<discovery>/button/<id>_control_cancel/config`.

`control_power` is signed like `battery_power` (+ charge / − discharge) and
renders `None` (unknown) when no window is active, never a substituted 0: a
0 W window is a real target and stays distinguishable. `control_until` and
`control_last_release` are unknown in the same way while there is no active
window or no release yet. The `control_last_release` options are the one
list in `internal/telemetry`, so the enum and the reasons the poller records
cannot drift apart.

The package never sees the plan: it knows only `Config.PlanTopic()`
(`<base>/plan`, the document the sensors read) and `Config.PlanCommandTopic()`
(`<base>/plan/set`, the topic the button presses) and the names of the
document's fields.

`control_state`, `homeassistant/sensor/0123456789ab_control_state/config`:

```json
{
  "~": "ecoflow-stream/0123456789ab",
  "availability_topic": "~/availability",
  "default_entity_id": "sensor.ecoflow_stream_control_state",
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"},
  "device_class": "enum",
  "name": "Control state",
  "object_id": "ecoflow_stream_control_state",
  "options": ["off", "idle", "holding", "releasing", "fault"],
  "payload_available": "online",
  "payload_not_available": "offline",
  "state_topic": "~/plan",
  "unique_id": "0123456789ab_control_state",
  "value_template": "{{ value_json.control.state }}"
}
```

`control_cancel`, `homeassistant/button/0123456789ab_control_cancel/config`:

```json
{
  "~": "ecoflow-stream/0123456789ab",
  "availability_topic": "~/availability",
  "command_topic": "~/plan/set",
  "default_entity_id": "button.ecoflow_stream_control_cancel",
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"},
  "name": "Cancel plan",
  "object_id": "ecoflow_stream_control_cancel",
  "payload_available": "online",
  "payload_not_available": "offline",
  "payload_press": "{\"windows\":[]}",
  "qos": 1,
  "retain": false,
  "unique_id": "0123456789ab_control_cancel"
}
```

The published payloads put `~` last, in `encoding/json`'s sorted key order;
`internal/homeassistant/testdata/discovery/` holds these two and
`control_plan` and `control_last_release` as golden files in that order.

**Removal when control is off.** `Config.BuildControlRemoval()` returns
nine messages: an empty payload on each of the eight control discovery
topics, in table order, then an empty payload on `<base>/plan`. Published
retained, they delete the control entities from Home Assistant and clear
the retained plan document from the broker, so turning control off leaves
nothing behind.

## State document

`Config.BuildState` returns one JSON object for `<base>/state`, retained.
Every key of the entity table is always present, in sorted key order, so two
builds of the same snapshot are byte-equal and change detection is a byte
comparison.

| Value | Published as |
|---|---|
| A typed field that is nil (never read, or a float that was NaN or ±Inf) | `null` |
| A typed field any of whose source rows is stale at `now` (`Snapshot.Stale` on `Snapshot.SourceRows`) | `null` |
| An integer | a JSON integer |
| A float | the shortest float32 form, as the status page shows it (`strconv.FormatFloat(v, 'f', -1, 32)`), written as a JSON number |
| A boolean | `true` / `false` |
| A time | RFC 3339 in UTC, to the second |
| Fault or error codes | `"none"`, or the codes joined with `, `; `null` while the count has never been read or a source row (codes or count) is stale |
| `device_connected` | `true` while the link is connected, `false` otherwise; never `null` |
| `last_update` | the fast tier's last complete pass; `null` before the first; never nulled for staleness, since its age is its meaning |

No value is ever replaced by a zero, and powers keep the device's sign.

Example (values made up):

```json
{
  "ac_output_energy": 15.114,
  "ac_output_power": 140.2,
  "backup_reserve": 10,
  "battery_charge_energy": 9.021,
  "battery_discharge_energy": 11.325,
  "battery_full_capacity": 5024,
  "battery_power": -140.15,
  "battery_soc": 63,
  "breaker_capacity": 16,
  "cell_temperature_max": 21.5,
  "cell_temperature_min": 20.1,
  "cell_voltage_max": 3312,
  "cell_voltage_min": 3305,
  "device_connected": true,
  "device_count": 1,
  "device_error_codes": "none",
  "device_error_count": 0,
  "device_time": "2026-12-08T21:04:05Z",
  "firmware_version": "1.1.7.34",
  "grid_port_export_energy": 0.412,
  "grid_port_import_energy": 13.22,
  "grid_port_power": -6,
  "inverter_frequency": 50.01,
  "inverter_power": 134,
  "last_update": "2026-12-08T21:04:07Z",
  "led_brightness": 50,
  "master_flag": 1,
  "on_grid": true,
  "online_device_count": 1,
  "online_pack_count": 1,
  "pack1_soc": 63,
  "pack1_soh": 100,
  "phase_type": 2,
  "soc_lower_limit": 0,
  "soc_upper_limit": 100,
  "solar_energy": 0,
  "system_fault_codes": "none",
  "system_fault_count": 0
}
```

Before the slow tier has been read, every slow-tier key (energy counters,
settings, faults, cell values among them) is `null`; while the slow tier is
stale, the same keys go `null` again although the fast keys still carry
values.

## Availability payloads

| Topic | Payload | When |
|---|---|---|
| `ecoflow-stream/0123456789ab/availability` | `online` | in every republish pass, after discovery |
| `ecoflow-stream/0123456789ab/availability` | `offline` | explicitly on a graceful stop; by the broker as the Last Will on an unexpected loss |
| `ecoflow-stream/0123456789ab/device` | `online` | while `Snapshot.Ready(now)` is true |
| `ecoflow-stream/0123456789ab/device` | `offline` | while it is false (identity never read, fast tier never completed, or fast tier older than 3 × the fast interval), and explicitly on a graceful stop |

All plain text, retained, QoS 1. `Config.Availability` and
`Config.DeviceAvailability` build them, and `homeassistant.DeviceAvailable`
decides the device payload by `Snapshot.Ready`, the rule `/readyz` uses (see
[`05-serve.md`](05-serve.md#endpoints)), so the page, the probe and Home
Assistant agree on when the readings are current.

## Publishing

`internal/publisher` sends the payloads above. Its `Service` builds every
message from the current snapshot with `internal/homeassistant` and hands it
to a `Publisher`, a one-method interface that is the only seam to a
transport: the service imports no MQTT client. Every message is published
retained. In mock mode the publisher is `Discard`, which logs each message
at Debug (`mqtt discard`, with the topic, `retained` and the payload) and
drops it; tests use `Recording`, which keeps every message in order with its
own copy of the payload.

**Serialisation.** `Republish`, `Tick` and `Offline` each take a one-slot
channel semaphore, acquired with a `select` on the caller's context. The
republish pass runs on the broker client's connection-up goroutine while the
loop and the teardown run on others; the semaphore keeps their messages from
interleaving, so discovery always precedes the state it describes. Because
acquiring it gives up when the context ends, `Offline` never blocks past its
deadline behind a pass stalled on a dead broker. The semaphore also guards
what was last published: whether discovery was fully published and with
which firmware, whether the last bridge `online` succeeded, the last device
availability, the last state bytes, the last plan document bytes, the
consecutive-failure count and whether a changed device ID was logged.

**Republish pass** (`Republish`). In this order: every discovery config
(with `sw_version` from the snapshot's firmware; with control on, the eight
control configs follow the 38), then, with control off, the control removal,
then bridge `online`, device availability, the state document and, when
available, the plan document, each published regardless of what was
published before, since the broker may have lost what it retained. The
pass checks its context before every message and returns at once when the
context has ended, so a pass cancelled by shutdown never publishes `online`
after `offline`. A failed publish is logged and the rest still go; what
succeeded is remembered and what failed is forgotten, so the next tick
publishes it again.

**Tick** (`Tick`). Does nothing, and counts nothing, while the broker is
disconnected; the next connection-up pass catches up. Otherwise, in the same
order, it publishes only what changed:

- every discovery config again when it was never fully published or the
  snapshot's firmware differs from the one it was published with, so a
  firmware update reaches the device block's `sw_version`;
- bridge `online` when its last attempt failed or none was made, so a failed
  `online` in a pass that left the connection up does not keep every entity
  unavailable until the next reconnect;
- device availability when it is unknown or differs from the last published
  value, so the device topic changes only on a transition;
- the state document when its bytes differ from the last successfully
  published document;
- the plan document, when available, when its bytes differ from the last
  successfully published one.

A tick never sends the control removal; only the republish pass does.

A failed publish, in a pass or a tick, forgets the remembered value, since
the broker may no longer hold it, so the next tick publishes it again even
when nothing changed.

**Loop** (`Run`). A ticker at `POLL_FAST_INTERVAL` calls `Tick` until its
context ends, so the state document is published at most once per fast
interval.

**The plan document** (device control on). `Options.Plan` returns the plan
state document (see
[`08-device-control.md`](08-device-control.md#the-plan-state-document)) and
whether it is available; it is not until the plan's recovery has closed, so
an empty plan can never overwrite the retained one before the daemon has
read it. Once available it is published retained, QoS 1, on
`<base>/plan`, after the state document: in every republish pass, and in a
tick when its bytes differ from the last published, so a change reaches
Home Assistant within one fast interval. A failed publish is retried on the
next tick. A state document that cannot be built skips only the state
step, so the plan document is still published. With control off
`Options.Plan` is nil and no plan document is published.

**The control removal** (device control off). The republish pass publishes,
straight after the 38 discovery configs, an empty retained payload on each
of the eight control discovery topics, removing the control entities, then
on `<base>/plan`, removing a retained plan, so turning control on later
never recovers a forgotten plan: 9 messages, sent on every republish pass
while control is off and never by a tick. They are cheap and idempotent.

**Timeouts and failures.** Each publish is bounded by 5 s on top of the
caller's context. A publish that fails while the caller's context has ended
is a cancellation: it is neither counted nor logged. Any other failure,
including the 5 s timeout, is counted and recorded as the last error and its
time; failures are logged by transition: the first since the last success
at Warn (`mqtt publish failed`, with the topic and the error), then nothing
until a publish succeeds (`mqtt publish recovered` at Info, with the number
of consecutive failures). Publish failures never affect `/readyz` or the
poller. A payload that cannot be built is logged at Error
(`mqtt build failed`), is not counted, and skips that step.

**Offline** (`Offline`). Takes the semaphore, or returns the context's error
if it cannot before the context ends; publishes device `offline`, then
bridge `offline`; forgets the remembered device availability and any owed
bridge `online`; and returns the joined publish errors. Clearing the owed
`online` keeps a later tick from retrying it, but forgetting the device
availability would let a later tick publish it again: what keeps `online`
from following `offline` is that teardown stops the loop and cancels any
republish pass before calling `Offline`.

**Waiting for the device ID.** Nothing is published until the snapshot
carries a device ID. `AwaitDeviceID` checks at once and then every interval
(the fast interval in `serve`): it returns the ID once it is non-empty,
`ErrNoSerial` once the identity has been read with an empty serial number,
or the context's error. The ID is fixed for the process: when a later
snapshot carries a different one, the service logs
`device id changed; restart to rediscover` at Error once and keeps
publishing under the first.

**Status** (`Status`). The mode (`mock` or `broker`), whether the broker is
connected (always in mock mode), the device ID, the time of the last
successful publish, the total of failed publishes, and the last error with
its time. These live under their own mutex, never the semaphore, so the
status page renders while a publish is stuck.

**On the status page.** `serve` adapts the bridge into the page's MQTT
section (listed in [`05-serve.md`](05-serve.md#the-status-page)), whose
state is one of:

| State | When |
|---|---|
| `off` | live mode without `MQTT_BROKER_URL`: no bridge |
| `off: device reported no serial number` | the identity was read with an empty serial number |
| `waiting for device identity` | the device ID is not known yet |
| `mock (discarding)` | mock mode, whatever publisher a test hooks in |
| `connected` | with a broker, while the client reports the connection up |
| `disconnected` | with a broker, while it reports it down, or when the client could not be built |

With a service, the device ID, last publish, failures and last error come
from `Status`; before one exists they show `—` and `0`. The page calls the
adapter once per render and it never holds a lock across `Status`.

## Broker client

`internal/mqtt` is the `Publisher` that reaches a real broker: MQTT 5
through `autopaho` (`github.com/eclipse/paho.golang`), the only dependency
the bridge adds. It knows nothing of Home Assistant and imports only
`autopaho`, `paho` and the standard library. `New` parses and validates the
options with no I/O; `Connect` starts the connection.

**Session.** Keepalive 20 s, clean start, session expiry 0, so the broker
keeps no session state. The Last Will is `offline`, QoS 1, retained, on the
bridge availability topic, with no Will delay: when the connection drops
without a DISCONNECT the broker publishes it at once, so even a short blip
shows every entity unavailable until the reconnect's republish pass
publishes `online` again. (With session expiry 0 a Will delay would have no
effect anyway, since the broker sends the Will when the session ends.) The
CONNECT advertises a Maximum Packet Size of 64 KiB (65536 bytes), so the
broker drops a larger inbound publish instead of sending it and the client
never reads one whole; smaller limits, such as the plan command's 16384
bytes, are checked on what arrives.

**The connection manager outlives `serve`'s context.** `autopaho` derives
its internal context from the one `NewConnection` is given, and cancelling
it sends a normal DISCONNECT (reason code 0), which tells the broker to
discard the Will. So `Connect` passes `context.WithoutCancel` of its context:
a signal cannot disconnect cleanly before teardown publishes `offline`, and
only `Disconnect` ends the manager. `Connect` does not wait for the broker:
a broker that is down is retried by `autopaho` in the background, forever,
since `OnConnectionDown` always returns true, and the daemon keeps polling
and serving. `Connected` reports the connection as the up and down callbacks
last set it, and false once `Disconnect` has told the manager to stop; with
subscriptions it turns true only after the subscribe step (below).

**Connection-up hooks.** On every connection and reconnection
`OnConnectionUp` starts the hook (the service's republish pass) in a
goroutine, tracked by a wait group, under a hook context, and only while the
client is not closing. With subscriptions that goroutine first runs the
subscribe step and then the hook. `StopHooks(ctx)` marks the client closing, cancels
the hook context and waits for running hooks, bounded by `ctx`; it is
idempotent. `Disconnect` calls it before ending the manager with a normal
DISCONNECT, so no pass can publish `online` after teardown's `offline`,
then sets `Connected` false, since `autopaho` does not call
`OnConnectionDown` when it is told to stop.

**Publishing.** Every publish is QoS 1 and waits for the broker's
acknowledgement or the end of its context.

**Subscriptions.** `Options.Subscriptions` lists the topics to subscribe to,
each with its MQTT 5 retain handling (0 sends retained messages on
subscribe, 2 never does) and a handler. With none, the client subscribes to
nothing and installs no inbound message handler, as before. With some:

- Session expiry 0 drops subscriptions with the connection, so every
  connection subscribes again. Its connection-up goroutine sends one
  SUBSCRIBE for every subscription, QoS 1, `NoLocal` off, bounded by 5 s
  under the hook context, and checks every SUBACK reason code: any code of
  0x80 or above, on any topic, is logged as `mqtt subscribe refused` and
  makes the whole subscribe a failure, as does a SUBSCRIBE with no SUBACK
  within 5 s or one that fails outright (`mqtt subscribe failed`). paho
  returns the SUBACK together with an error when it carries a refusal, so
  the codes are read whenever a SUBACK came back.
- The outcome goes to `OnSubscribed(granted)`; only then does `Connected`
  turn true and the hook (the republish pass) run. After a failure the
  client sends the SUBSCRIBE again every 5 minutes, reporting each outcome,
  until one is granted, the connection ends or `StopHooks` cancels the hook
  context; the wait between tries ends as soon as either of the last two
  happens, so the goroutine of a lost connection exits at once.
- `OnConnectionDown`, when set, runs each time an established connection
  is lost, after `Connected` has turned false and the connection's
  generation has ended, and never alongside `OnSubscribed`, so it follows
  any report of the connection it ends. It must not block, and it does not
  run on `Disconnect`. The bridge uses it to stop the plan's recovery grace
  while offline.
- **`Connected` turns true only after the subscribe step**, granted, refused
  or timed out, and only if that connection is still the current one: each
  connection-up and connection-down starts a new generation, and a subscribe
  step whose generation has ended neither marks the client connected, nor
  runs the hook, nor calls `OnSubscribed`. The reason is bridge `online`:
  the service publishes it on the first tick that sees `Connected`, and
  Home Assistant reacts to it by re-sending what the daemon subscribes to; a
  tick between the CONNACK and the SUBACK would publish `online` before the
  daemon could receive the answer. A refused subscribe still ends with
  `Connected` true, so the readings keep publishing; only the subscribed
  input is unavailable. Without subscriptions `Connected` turns true on
  connect, before the hook, as before.
- **`NoLocal` stays off.** A restarted daemon reconnects with the same
  client ID, and whether a broker applies `NoLocal` to the retained messages
  it sends on subscribe varies; it could suppress the very retained message
  a subscriber needs to read back. Callers ignore their own live publishes
  echoed back instead.

**Inbound messages.** `New` installs one `OnPublishReceived` handler when
there are subscriptions; `autopaho` copies the configuration for each
connection, so it survives reconnects. It runs on paho's routing goroutine:
it copies the topic, the payload and the retain flag into a `Message`, hands
it to the subscription with exactly that topic (messages on any other topic
go nowhere), and returns. Handlers must not block or publish.

**Broker URL.** A URL with no port gets its scheme's default: 1883 for
`mqtt` and `tcp`, 8883 for `mqtts`, `ssl` and `tls`, 80 for `ws`, 443 for
`wss`. A URL that does not parse is refused with `mqtt: invalid broker URL`,
and one that carries credentials (`user:password@`) with
`mqtt: broker URL must not contain credentials`; neither error wraps the
parse error or quotes the URL. The configuration refuses such URLs first,
but the client does not rely on it, since `autopaho` prints the URL in its
connect errors. `mqtts` and `wss` verify the broker's certificate against
the system roots only: there is no option for a custom CA yet, so a broker
with a self-signed or private-CA certificate needs `mqtt` or `ws`.

**Scrubbing.** Every error the client returns or logs has its network
addresses and certificate names removed, in this order: the broker URL as
`autopaho` prints it, which can carry a path or query, becomes
`<scheme>://REDACTED`; a `*net.DNSError` is reduced to `lookup REDACTED:`
and a fixed reason (dropping the resolver's address); a `*net.OpError` to
its operation and cause (dropping the local and remote addresses, such as
the broker's resolved IP); a certificate verification failure to a fixed
reason (a `*tls.CertificateVerificationError` becomes
`tls: failed to verify certificate:` followed by
`x509: certificate not valid for REDACTED` for an `x509.HostnameError`,
`x509: certificate signed by unknown authority` for an
`x509.UnknownAuthorityError`,
`x509: certificate has expired or is not yet valid` or
`x509: certificate invalid` for an `x509.CertificateInvalidError`,
and `certificate verification failed` otherwise; the same x509 errors
outside one get the same reasons), dropping the names the certificate is
valid for, the host it was checked against and any candidate CA's name;
then the broker's `host:port` and bare host are replaced with `REDACTED`.
The original error stays in the chain for `errors.Is` and `errors.As`. The
password is never logged.

**Logs.**

| Message | Level | When |
|---|---|---|
| `mqtt connected` | Info | the connection comes up |
| `mqtt connection lost` | Warn | an established connection drops |
| `mqtt connection attempt failed` (`err`) | Warn, then Debug | Warn on the first failed attempt of an outage and every 5 minutes after; Debug for the attempts between |
| `mqtt subscribe refused` (`topic`, `reason_code`) | Warn | a SUBACK reason code of 0x80 or above, one line per refused topic |
| `mqtt subscribe failed` (`err`) | Warn | a SUBSCRIBE that got no SUBACK: timed out after 5 s or failed outright (not logged when `StopHooks` cut it short) |

## Configuration

The variables are listed in [`05-serve.md`](05-serve.md#configuration).
MQTT is on only with `MODE=live` and `MQTT_BROKER_URL` set; in live mode
without a broker URL, `serve` logs `mqtt off` at Info after
`serve starting`, and builds no client and runs no service.
`MQTT_USERNAME`, `MQTT_PASSWORD` and `MQTT_CLIENT_ID` are read in live mode
only. `MQTT_TOPIC_PREFIX` sets the first segment of the state and
availability topics, `HA_DISCOVERY_PREFIX` the first segment of the
discovery topics (it must match the discovery prefix Home Assistant listens
on), and `HA_OBJECT_ID_PREFIX` the Home Assistant entity IDs, which come
from `object_id` and `default_entity_id`
(`<component>.<HA_OBJECT_ID_PREFIX>_<key>`, see
[Discovery payloads](#discovery-payloads)).

## Start-up and teardown

`serve` starts, in this order (the full list is in
[`05-serve.md`](05-serve.md#lifecycle)):

1. Load the configuration and apply the live guard.
2. Log `serve starting`; in live mode without a broker URL, log `mqtt off`.
3. In mock mode, start the mock device.
4. Build the poller.
5. Bind `HTTP_ADDR`, call `OnServe` and serve HTTP.
6. Start the poller.
7. Unless MQTT is off, start the MQTT goroutine. It waits for the device ID
   (`AwaitDeviceID`, checking every `POLL_FAST_INTERVAL`) and logs
   `device id` at Info with the ID (the hash only), builds the Home
   Assistant config from the three prefixes and the ID, then:
   - with a broker: builds the client with the Will on the bridge
     availability topic and the republish pass as its connection-up hook,
     builds the service on it, then connects under
     `context.WithoutCancel`, without waiting for the broker, and runs the
     loop. A client that cannot be built or started logs
     `mqtt client failed` at Warn and publishes nothing;
   - in mock mode: runs one republish pass into the discarding or hooked
     publisher, then the loop;
   - when the identity has been read with no serial number: logs
     `mqtt off: device reported no serial number` at Warn and publishes
     nothing.

   A broker that is down never stops start-up or the poller.
8. Wait for the context to end or the HTTP server to fail.

Once serving, every exit takes one teardown path, MQTT first, so `offline`
is published while the poller and the page still run. Each MQTT step is
bounded by 5 s of a context derived with `context.WithoutCancel`, since the
serve context has usually ended:

1. Cancel the MQTT goroutine and wait for it: the loop stops, and an
   `AwaitDeviceID` still waiting returns.
2. If a client was built, `StopHooks`: no new connection-up hook starts, and
   a running republish pass is cancelled and waited for, within the step's
   5 s.
3. If a service was built, `Offline`: device `offline`, then bridge
   `offline`. A failure logs `mqtt offline failed` at Warn.
4. If a client was built, `Disconnect`: a normal DISCONNECT, so the broker
   discards the Will, no longer needed. A failure logs
   `mqtt disconnect failed` at Warn.
5. Stop the poller and wait for it, shut HTTP down within 5 s and close the
   mock device. With control on, the poller's shutdown release has been
   running since the context ended, concurrently with steps 1 to 4 (see
   [`08-device-control.md`](08-device-control.md#shutdown)).

This order is what keeps `online` from being the last retained availability
message: the loop has stopped, so no tick follows, and every republish
pass's context is cancelled before `Offline` runs. A pass that outlives
`StopHooks`'s bounded wait checks that context before every message, and
`Offline` cannot take the publish slot while the pass holds it, so the pass
can make `Offline` time out but cannot publish `online` after it. MQTT
failures never change the exit status.

**A device unreachable at start-up.** The bridge connects only after the
first identity read, because the Will's topic contains the device ID. Until
then nothing is published, and Home Assistant keeps what the previous run
left retained, normally bridge and device `offline`, so the entities show
unavailable. A broker misconfiguration (wrong URL or credentials) is
therefore not visible until the device answers.

## Mock mode

Mock mode never builds a broker client, and `MQTT_BROKER_URL`, its
companions and `MQTT_CLIENT_ID` are ignored, as the `DEVICE_*` variables
are. The service publishes into `Discard`, which logs each message at Debug
(`mqtt discard`) and drops it, or into `Hooks.MQTTPublisher` when a test
sets it. Once the device ID is known, one republish pass runs, standing in
for the connection-up hook, then the loop; teardown publishes device and
bridge `offline` into the same publisher, so tests see them.

With device control on there is no broker to deliver plans: `serve` closes
the plan's recovery at start-up with no plan, and the bridge, once its
service exists and before its republish pass, calls
`Hooks.OnInbound(deliver)`. `deliver(topic, payload, retained)` dispatches a
message on `<base>/plan/set` or `<base>/plan` to the same two handlers the
broker subscriptions use, and ignores any other topic; tests and the
end-to-end suite inject plans this way. `OnInbound` is never called with
control off. Plain `MODE=mock` with `CONTROL_ENABLED=true` reconciles
against the simulator with an empty plan and stays idle.

## Testing against a broker

The unit and end-to-end tests need no broker: `internal/homeassistant` is
pure, the service is tested against `Recording` and hand-written fakes, and
the e2e suite runs mock-mode `serve` with `Hooks.MQTTPublisher` set to a
`Recording`. What only a real broker can show (the Last Will, a reconnect,
retained delivery and real SUBACKs) is covered by the `TestBroker…` tests in
`internal/mqtt/integration_test.go`.

They run only when `MQTT_TEST_BROKER_URL` is set, and fail at once when its
host is not loopback, so no test can reach a real broker. `make test`
skips them unless `MQTT_TEST_BROKER_URL` is exported in the shell, in which
case it runs them too. `make test-mqtt` runs them uncached and refuses to
start without the variable. Each test uses its own topics under
`ecoflow-stream-test/<random id>/` and clears what it retained, so runs
against the same broker are independent. To run them locally against a
throwaway Mosquitto:

```sh
docker run --detach --rm --name esm-mosquitto --publish 127.0.0.1:1883:1883 \
  eclipse-mosquitto:2@sha256:fa12172a051310efe5bcb7a6a11b77bd5faacb82cbacd7742aa758bf024fd8e4 \
  /usr/sbin/mosquitto -c /mosquitto-no-auth.conf
MQTT_TEST_BROKER_URL=mqtt://127.0.0.1:1883 make test-mqtt
docker stop esm-mosquitto
```

The image is pinned by digest; the command passes its bundled
no-authentication config, `/mosquitto-no-auth.conf`, explicitly, and
publishes port 1883 on `127.0.0.1` only. In CI the `mqtt` job of
`.github/workflows/checks.yml` starts the same image the same way, waits
until an MQTT CONNECT through the published port is answered with an
accepting CONNACK, runs `make test-mqtt`, and prints the broker's log when
a step fails.

| Test | Proves |
|---|---|
| `TestBrokerRetainedPublishReadBack` | a retained publish is read back by a second client that subscribes afterwards |
| `TestBrokerWillOnDroppedConnection` | the broker publishes the Will, `offline`, at once when the connection drops without a DISCONNECT |
| `TestBrokerNoWillAfterDisconnect` | after `Disconnect` the retained `online` stands and no `offline` follows |
| `TestBrokerConnectContextCancelDoesNotDisconnect` | cancelling the context given to `Connect` neither disconnects nor sends the Will; publishing still works |
| `TestBrokerHookRunsAgainAfterReconnect` | the connection-up hook runs again after the connection is re-established |
| `TestBrokerSubscribeReceives` | a subscribed client receives a live message another connection publishes, with `Retained` false |
| `TestBrokerRetainedDeliveredOnSubscribe` | a message retained earlier by a connection with the same client ID is delivered on subscribe with retain handling 0 and `NoLocal` off, with `Retained` true |
| `TestBrokerRetainHandling2SkipsRetained` | with retain handling 2 a retained message is not delivered on subscribe (nothing within 2 s), and a later live publish is |
| `TestBrokerResubscribesAfterReconnect` | after a dropped connection the client subscribes again (`OnSubscribed(true)`) and receives a live message published after it |
| `TestBrokerSubscribedBeforeConnected` | inside `OnSubscribed` `Connected` still reads false, and it reads true once the subscribe step has finished |

A test cannot restart the broker container, so a dropped connection
(`ConnectionManager.TerminateConnectionForTest`, which closes the socket
without a DISCONNECT) stands in for a broker restart: the client takes the
same reconnect and connection-up path either way.
