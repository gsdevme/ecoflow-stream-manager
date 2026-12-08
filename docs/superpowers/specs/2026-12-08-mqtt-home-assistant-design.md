# MQTT publishing with Home Assistant discovery — design

Date: 2026-12-08
Size: project (first network client besides the device; one new dependency)

## Intent

`serve` polls the Stream AC 5000 read-only, builds the typed core and shows
it on a status page. Nothing outside the process can use the readings yet.
This is the second of the three daemon designs (polling, then MQTT, then
control): it publishes the typed core to an MQTT broker with Home Assistant
discovery, so the readings appear as entities without hand-written YAML.

It stays read-only. The daemon publishes and subscribes to nothing; control
of the device, and any command topic, is the next design.

## Goals

- Home Assistant entities, created by retained discovery messages, for every
  typed reading, grouped under one device.
- The six lifetime energy counters usable in the Energy dashboard; the main
  powers, state of charge and on-grid state usable in automations.
- A device that stops answering shows as unavailable in Home Assistant, not
  as frozen values.
- Everything survives a broker restart and a daemon restart: discovery,
  availability and the last state are retained and re-asserted on every
  reconnect.
- `MODE=mock` runs all of it, tests included, with no broker and no network.

## Non-goals

- Control of any kind: `number`, `select`, `switch` or `button` entities,
  command topics, subscriptions. The next design.
- Entities for raw-only registers. The "never typed" rule of the polling
  design is unchanged, and so is the raw table on the status page.
- Derived values: no split of signed powers into unsigned halves, no power
  balance, no daily counters.
- Re-signing grid power. It is published with the device's own sign.
- A JSON view of the reading over HTTP.
- Retiring entities: this is the first version, so there are no discovery
  removals yet.

## Anti-goals

- The serial number, full or masked, in any topic, payload, unique ID or log
  line. The only form of the serial that leaves the poller is its truncated
  hash.
- The MQTT password, or the broker's address, in any log line, error or page.
- A zero published for a value that was never read, is not finite or is
  stale.
- MQTT affecting `/readyz` or the poller. A broken broker never makes the
  daemon unready and never slows a poll.
- `online` left as the last retained availability message after a graceful
  stop.
- A test, Makefile target or CI step that reads `.env`, uses `MODE=live` or
  opens a socket to anything other than loopback.

## Constraints

- Go 1.27, stdlib first. One new direct dependency,
  `github.com/eclipse/paho.golang` (its `autopaho` connection manager), with
  the reason recorded in `REQ-SC-01`.
- Live mode keeps its two keys: `MODE=live` and `--live`. Mock mode never
  connects to a broker.
- Tests use stdlib `testing`, hand-written fakes and `testing/synctest` for
  time.
- Doc blocks on files, types and functions over inline comments.
- `.claude/skills/home-assistant-mqtt-discovery` is the source of truth for
  payload conventions; where this design goes beyond it, the skill is
  updated in the same branch.
- The reference implementation for structure is
  `gsdevme/solis-inverter-manager` (`internal/mqtt`, `internal/homeassistant`,
  `internal/publisher`, the republish pass and the teardown in its
  `internal/cmd/serve.go`). Its shape is mirrored; nothing specific to its
  device is copied, and its broker lifecycle is corrected where noted below.

## Decisions made with the owner

- **Uses:** the Energy dashboard and automations.
- **Discovery per entity**, as `gsdevme/solis-inverter-manager` does: one
  retained config topic per entity, not one device-level message.
- **Typed readings only** become entities. Raw-only registers stay on the
  status page.
- **Values outside the main set** are entities disabled by default
  (`enabled_by_default: false`), mostly in the diagnostic category.
- **The device ID is a hash of the serial.** At the point where the poller's
  table masks a read, it also computes `sha256(serial)` and keeps the first
  12 hex characters, exposed as a new identity field on the snapshot. The
  masking rule is unchanged. The hash is the only form of the serial that
  leaves the poller; it appears in topics, unique IDs and logs.
- **Grid power is published with the device's own sign**, and the sign stays
  marked unconfirmed in the product docs.
- **Topics** follow `gsdevme/solis-inverter-manager`'s scheme: a base topic,
  one retained JSON state document, a bridge availability topic with a Last
  Will, plus a device availability topic (new compared with the reference),
  and per-entity discovery topics. Everything is QoS 1.
- **Entities:** one table in `internal/homeassistant`, one row per typed
  reading. Enabled by default: battery state of charge and power; grid port
  power, AC output power, inverter power, on grid; the six lifetime energy
  counters; bridge health (device connected, last update). Everything else
  is disabled by default.
- **Naming follows what the registers measure on this installation:** "Grid
  port power" and "AC output power", not "house grid" or "home
  consumption". Entity IDs come from `HA_OBJECT_ID_PREFIX`, unique IDs from
  the device ID. The device block carries the firmware as `sw_version`.
- **Missing and stale values:** never read, not finite, or a stale register:
  `null` in the state document. Device unreachable or readings stale
  overall: the device availability topic goes `offline`.
- **Publishing:** a loop pulls the poller's snapshot once per fast interval
  and publishes the state document when it changed, and device availability
  on each transition. On connect and every reconnect, one republish pass.
  On a graceful stop, `offline` is published before disconnecting.
- **Configuration:** `MQTT_BROKER_URL`, `MQTT_USERNAME`, `MQTT_PASSWORD`,
  `MQTT_CLIENT_ID`, `MQTT_TOPIC_PREFIX`, `HA_DISCOVERY_PREFIX`,
  `HA_OBJECT_ID_PREFIX`. MQTT is on when `MQTT_BROKER_URL` is set in live
  mode; live without it behaves as today and logs that MQTT is off. Mock
  mode uses a discarding publisher that logs what it would send.
- **Code shape:** `internal/mqtt` (broker client), `internal/homeassistant`
  (pure payload builders), `internal/publisher` (interface, service, loop,
  discarding and recording publishers), the device ID in `internal/poller`
  and `internal/telemetry`, new variables in `internal/config`, wiring and a
  test hook in `internal/cmd/serve.go`, an MQTT section on the status page.

## Approaches considered

### Discovery: per entity or per device

1. **Per entity** — chosen. One retained config topic per entity
   (`homeassistant/sensor/<id>_<key>/config`) is the form every Home
   Assistant version since discovery began understands, the form the repo
   skill documents, and the form the reference implementation already runs.
   Each entity can be removed alone by an empty retained payload, which the
   control design will need when it replaces sensors with controls. Cost:
   38 retained messages per pass instead of one.
2. **Device-based discovery** (one `homeassistant/device/<id>/config`
   message listing every component). Fewer messages and one atomic update,
   but it needs a recent Home Assistant core, removing one entity means
   republishing the whole device message, and nothing in this repo or the
   reference has been run against it.

### State: one document or one topic per entity

1. **One retained JSON document** — chosen, as the skill prefers. One
   publish per change, every entity updated from the same moment, and one
   retained message restores everything after a broker restart. Change
   detection is a byte comparison of one document.
2. **One topic per entity.** Simpler templates and smaller messages, but 36
   publishes per change, entities updated from different moments, and 36
   retained messages to keep consistent.

### Availability: one topic or two

1. **Two topics** — chosen. The bridge topic (`<base>/availability`) says
   whether the daemon is connected to the broker, with the Last Will; the
   device topic (`<base>/device`) says whether the daemon's readings of the
   device are current. Reading entities require both
   (`availability_mode: all`); bridge-health entities require only the
   bridge. A dead device then shows its readings as unavailable while
   "Device connected" stays available and reads off.
2. **One topic, bridge only**, as the reference does. A device that stops
   answering leaves every entity showing its last value as if current; the
   skill's suggested "last update" sensor would be the only clue, and
   automations would act on frozen values.
3. **One topic carrying both** (bridge `online` only while the device is
   also fresh). Loses the distinction between "daemon gone" and "device
   gone", and the bridge-health entities could never show that the device is
   down, because they would be unavailable exactly then.

### Device identifier: serial or hash

1. **The first 12 hex characters of `sha256(serial)`** — chosen. Stable for
   the life of the device, the same in every run and in a container restart,
   and it keeps the rule that no form of the serial beyond the masked one on
   the page leaves the poller. 48 bits is ample for one or a few devices on
   one broker. It is not a secret: serials are structured, so the hash could
   be brute-forced from a known prefix (see Open points).
2. **The serial itself**, as the skill's examples and the reference
   (`<serial>_<key>`) do. Simplest, but it breaks the existing anti-goal
   "no full serial in any snapshot, page or log line", and topics and
   unique IDs are visible to every broker client and in Home Assistant's
   registry.
3. **A configured ID** (`DEVICE_ID` in `.env`). No hashing, but one more
   variable to get right, and two devices could be given the same ID.
4. **The masked serial** (`ES22XXXXXXXXXXXX`). Not unique across devices of
   one model.

## Design

### Packages and import directions

| Package | Responsibility |
|---|---|
| `internal/telemetry` (extended) | The device ID: the hash function, `Table.DeviceID`, `Snapshot.DeviceID`. Still pure. |
| `internal/poller` (extended) | Copies the table's device ID into each published snapshot. |
| `internal/homeassistant` (new) | Pure payload builders: the entity table, topics, discovery configs, the state document, availability payloads. No I/O, no clock, no goroutines. |
| `internal/publisher` (new) | The `Publisher` seam, the `Service` that publishes discovery, availability and state, the publish loop, `Discard` and `Recording` publishers, and the MQTT status the page shows. No transport. |
| `internal/mqtt` (new) | The broker client on `autopaho`: Last Will, reconnect hook, QoS 1 publish, connected state, error scrubbing. Knows nothing of Home Assistant. |
| `internal/config` (extended) | Seven variables, the password's redaction and the broker host's redaction. |
| `internal/server` (extended) | An MQTT section on the status page; the "Home" labels renamed "AC output". `/readyz` unchanged. |
| `internal/cmd` | Wiring, start-up and teardown order, the `MQTTPublisher` hook. |

Imports:

- `cmd` → everything.
- `publisher` → `homeassistant`, `telemetry`. Not `mqtt`: the service sees
  only `Publisher`, which `*mqtt.Client` satisfies, and a `Connected`
  function.
- `homeassistant` → `telemetry`, `stream` (for `stream.TierFast`).
- `mqtt` → `autopaho` and `paho` only.
- `server` → `telemetry`, `stream`, as today. It receives MQTT status as a
  plain value type it defines, through a function in its options, so it
  imports neither `publisher` nor `mqtt`.

The publisher reads the poller through the same one-method interface the
HTTP server uses, `interface{ Snapshot() *telemetry.Snapshot }`.

### The device ID (`internal/telemetry`, `internal/poller`)

The unmasked serial exists only between `stream.DecodeSpan` in the poller's
`session.read` and `telemetry.Table.Update`, which masks each value as it
stores it. The hash is computed in that same place:

- `telemetry.DeviceID(serial string) string` returns the first 12 lower-case
  hex characters of `sha256` of `serial`, or `""` when `serial` is empty.
- `Table.Update`, on a field of the `serial_number` register, sets the
  table's device ID from the decoded text (`Value.Text`, already trimmed of
  trailing NUL and space by `Decode`, not the sanitised `String()`), then
  stores the masked value exactly as today. `Table.DeviceID()` returns it.
- The poller's `publish` copies it into `Snapshot.DeviceID`. It is `""`
  until the identity block has read once, and carries over across
  reconnects, like every other value.

`Snapshot.DeviceID` is the only new field. Nothing else in the snapshot
changes, the raw row for `serial_number` stays masked, and the status page
shows the device ID in its MQTT section.

A device whose serial reads empty has no ID. It is recognised by
`Snapshot.IdentityRead` being true while `DeviceID` is `""`: MQTT then stays
off for the run, `mqtt off: device reported no serial number` is logged at
Warn, and the status page's MQTT section says so.

### Topics (`internal/homeassistant`)

With `MQTT_TOPIC_PREFIX` (default `ecoflow-stream`), `HA_DISCOVERY_PREFIX`
(default `homeassistant`) and the device ID `<id>`:

| Topic | Payload | Retained |
|---|---|---|
| `<prefix>/<id>` | the base topic, `~` in discovery payloads; nothing is published to it | — |
| `<prefix>/<id>/state` | the state document (JSON) | yes |
| `<prefix>/<id>/availability` | bridge availability: `online` / `offline`; also the Last Will | yes |
| `<prefix>/<id>/device` | device availability: `online` / `offline` | yes |
| `<discovery>/<component>/<id>_<key>/config` | one discovery config per entity | yes |

Every publish is QoS 1 and retained. The daemon subscribes to nothing.

### Entities

One table, `homeassistant.Entities()`, in this order. Each row names the
typed field it reads, so a test can check that every register in
`telemetry.Sources()` feeds exactly one row, except `manufacturer`, and that
every key is unique. The key is the state-document key and the suffix of the
unique ID and the discovery topic; once published it is permanent, because
renaming it orphans the entity in Home Assistant.

Two typed fields are placed by decision rather than by the agreed lists:

- **The manufacturer has no entity.** The device block carries the constant
  `EcoFlow`, so discovery does not depend on a register value.
- **`master_flag`** is a disabled diagnostic sensor, next to the device and
  pack counts.

**What the grid port and energy counters measure.** The Stream AC is a
plug-in unit: its grid port is its own AC connection to the house circuit,
and its AC output is its own output socket. `grid_port_power` and the two
grid port energy counters measure that port, not the house's meter. They
belong in the Energy dashboard as the house's grid consumption and return
only if nothing else in the house draws from or feeds the grid; otherwise
they describe the unit's own exchange with the house circuit. The entity
names say "grid port" for this reason, and `07-mqtt-home-assistant.md`
repeats it.

Columns: **Comp** `sensor` or `binary_sensor`; **Class** `device_class`;
**State class** `state_class`; **Cat** `entity_category`; **Prec**
`suggested_display_precision`; **Source** the typed field in
`telemetry.Reading` (or the snapshot, for bridge health) and its register. A
dash means the key is omitted.

#### Enabled by default (14)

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

#### Disabled by default (24)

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
manufacturer) and 2 bridge-health entities.

Class choices, against the skill:

- Signed powers are one signed sensor each, never split. The sign of
  `battery_power` (+ charge / − discharge) and `inverter_power`
  (+ generation / − charge) is the catalog's; the sign of `grid_port_power`
  (+ import / − export by the catalog) is unconfirmed, as
  `internal/telemetry/doc.go` records.
- Lifetime counters are `energy` / `total_increasing` / `kWh`, with no
  `last_reset`, as the owner decided: whether this unit ever resets its
  counters is unknown, and `total_increasing` turns a reset into a new meter
  cycle where `total` would book the whole lifetime figure as negative
  energy. The cost is that a spurious read far below the last value counts
  as a reset and adds the counter again; missing and non-finite values are
  published as `null`, so only a real low number from the device can do it.
- `pack1_soh` has no device class: the `battery` class means charge level,
  and state of health is not that. It keeps `%` and `measurement`. This
  departs from the skill's cheatsheet, which is updated.
- Settings carry no `state_class`, so Home Assistant keeps no long-term
  statistics for values that change only when someone changes them. Sensors
  cannot take the `config` category, so they are `diagnostic`.
- Fault and error codes are a text sensor: the non-zero codes joined with
  `, `, or `none` when the count has been read and no code is set, exactly as
  the status page formats them. That is formatting, not derivation.
- `phase_type` publishes the register's number (1 three-phase, 2
  single-phase), not a label.
- `battery_full_capacity` uses `energy_storage`, Home Assistant's class for
  stored energy, which allows `measurement`; `energy` would require `total`
  or `total_increasing`.

### Discovery payloads

Every config carries `~` (the base topic), `name`, `unique_id`
(`<id>_<key>`), `object_id` (`<HA_OBJECT_ID_PREFIX>_<key>`),
`default_entity_id` (`<component>.<HA_OBJECT_ID_PREFIX>_<key>`),
`state_topic` (`~/state`), `value_template`, the availability block, the
device block, and the class keys of its row when non-empty. A disabled row
adds `"enabled_by_default": false`; an enabled row omits the key, whose
default is true. Only `~` is abbreviated, as in the reference.

Availability, by row:

- A reading entity lists both topics and needs both:
  `"availability": [{"topic": "<base>/availability"}, {"topic": "<base>/device"}]`
  with `"availability_mode": "all"`. The list entries use full topics rather
  than `~/…`, so they do not rely on `~` expansion inside list items. The
  payloads are Home Assistant's defaults (`online`, `offline`) and are
  spelled out in each entry anyway.
- A bridge-health entity uses `"availability_topic": "~/availability"` with
  `payload_available` and `payload_not_available`, as the reference does.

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
omitted while it is nil. The service remembers the firmware it last
published discovery with; when `Tick` sees a different firmware value in the
snapshot, it publishes every discovery config again, so the device page in
Home Assistant follows a firmware update without a restart.

Value templates:

- A sensor: `{{ value_json.<key> }}`. A JSON `null` renders as `None`, which
  Home Assistant's MQTT sensor treats as unknown.
- A binary sensor:
  `{% if value_json.<key> is none %}None{% elif value_json.<key> %}ON{% else %}OFF{% endif %}`
  with `payload_on: ON`, `payload_off: OFF`. The skill's shorter
  `{{ 'ON' if … else 'OFF' }}` would turn a missing value into `OFF`, which
  for `on_grid` would read as an outage; the skill is updated to the longer
  form.

The examples use the obviously fake device ID `0123456789ab` and the default
prefixes. Each is published retained to the topic above it.

An enabled sensor, `homeassistant/sensor/0123456789ab_battery_power/config`:

```json
{
  "~": "ecoflow-stream/0123456789ab",
  "name": "Battery power",
  "unique_id": "0123456789ab_battery_power",
  "object_id": "ecoflow_stream_battery_power",
  "default_entity_id": "sensor.ecoflow_stream_battery_power",
  "state_topic": "~/state",
  "value_template": "{{ value_json.battery_power }}",
  "availability": [
    {"topic": "ecoflow-stream/0123456789ab/availability", "payload_available": "online", "payload_not_available": "offline"},
    {"topic": "ecoflow-stream/0123456789ab/device", "payload_available": "online", "payload_not_available": "offline"}
  ],
  "availability_mode": "all",
  "device_class": "power",
  "state_class": "measurement",
  "unit_of_measurement": "W",
  "suggested_display_precision": 0,
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"}
}
```

A disabled diagnostic, `homeassistant/sensor/0123456789ab_pack1_soh/config`:

```json
{
  "~": "ecoflow-stream/0123456789ab",
  "name": "Pack 1 state of health",
  "unique_id": "0123456789ab_pack1_soh",
  "object_id": "ecoflow_stream_pack1_soh",
  "default_entity_id": "sensor.ecoflow_stream_pack1_soh",
  "state_topic": "~/state",
  "value_template": "{{ value_json.pack1_soh }}",
  "availability": [
    {"topic": "ecoflow-stream/0123456789ab/availability", "payload_available": "online", "payload_not_available": "offline"},
    {"topic": "ecoflow-stream/0123456789ab/device", "payload_available": "online", "payload_not_available": "offline"}
  ],
  "availability_mode": "all",
  "state_class": "measurement",
  "unit_of_measurement": "%",
  "entity_category": "diagnostic",
  "enabled_by_default": false,
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"}
}
```

A binary sensor, `homeassistant/binary_sensor/0123456789ab_on_grid/config`:

```json
{
  "~": "ecoflow-stream/0123456789ab",
  "name": "On grid",
  "unique_id": "0123456789ab_on_grid",
  "object_id": "ecoflow_stream_on_grid",
  "default_entity_id": "binary_sensor.ecoflow_stream_on_grid",
  "state_topic": "~/state",
  "value_template": "{% if value_json.on_grid is none %}None{% elif value_json.on_grid %}ON{% else %}OFF{% endif %}",
  "payload_on": "ON",
  "payload_off": "OFF",
  "availability": [
    {"topic": "ecoflow-stream/0123456789ab/availability", "payload_available": "online", "payload_not_available": "offline"},
    {"topic": "ecoflow-stream/0123456789ab/device", "payload_available": "online", "payload_not_available": "offline"}
  ],
  "availability_mode": "all",
  "device_class": "power",
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"}
}
```

An energy counter, `homeassistant/sensor/0123456789ab_grid_port_import_energy/config`:

```json
{
  "~": "ecoflow-stream/0123456789ab",
  "name": "Grid port import energy",
  "unique_id": "0123456789ab_grid_port_import_energy",
  "object_id": "ecoflow_stream_grid_port_import_energy",
  "default_entity_id": "sensor.ecoflow_stream_grid_port_import_energy",
  "state_topic": "~/state",
  "value_template": "{{ value_json.grid_port_import_energy }}",
  "availability": [
    {"topic": "ecoflow-stream/0123456789ab/availability", "payload_available": "online", "payload_not_available": "offline"},
    {"topic": "ecoflow-stream/0123456789ab/device", "payload_available": "online", "payload_not_available": "offline"}
  ],
  "availability_mode": "all",
  "device_class": "energy",
  "state_class": "total_increasing",
  "unit_of_measurement": "kWh",
  "suggested_display_precision": 2,
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"}
}
```

A bridge-health entity, `homeassistant/binary_sensor/0123456789ab_device_connected/config`:

```json
{
  "~": "ecoflow-stream/0123456789ab",
  "name": "Device connected",
  "unique_id": "0123456789ab_device_connected",
  "object_id": "ecoflow_stream_device_connected",
  "default_entity_id": "binary_sensor.ecoflow_stream_device_connected",
  "state_topic": "~/state",
  "value_template": "{% if value_json.device_connected is none %}None{% elif value_json.device_connected %}ON{% else %}OFF{% endif %}",
  "payload_on": "ON",
  "payload_off": "OFF",
  "availability_topic": "~/availability",
  "payload_available": "online",
  "payload_not_available": "offline",
  "device_class": "connectivity",
  "entity_category": "diagnostic",
  "device": {"identifiers": ["0123456789ab"], "manufacturer": "EcoFlow", "model": "STREAM AC 5000", "name": "EcoFlow STREAM", "sw_version": "1.1.7.34"}
}
```

### The state document

One JSON object on `<base>/state`, retained. Every key of the entity table
is always present, in sorted key order (the builder marshals a map, which
`encoding/json` sorts), so two builds of the same snapshot are byte-equal
and change detection is a byte comparison.

| Value | Published as |
|---|---|
| A typed field that is nil (never read, or a float that was NaN or ±Inf) | `null` |
| A typed field any of whose source rows is stale at `now` (`Snapshot.Stale` on `Snapshot.SourceRows`) | `null` |
| An integer | a JSON integer |
| A float | the shortest float32 form, as the status page shows it (`strconv.FormatFloat(v, 'f', -1, 32)`), written as a JSON number |
| A boolean | `true` / `false` |
| A time | RFC 3339 in UTC, to the second |
| Fault or error codes | `"none"`, or the codes joined with `, `; `null` while the count has never been read or a source row is stale |
| `device_connected` | `true` while the link is connected, `false` otherwise; never `null` |
| `last_update` | the fast tier's last complete pass; `null` before the first; never nulled for staleness, since its age is its meaning |

No value is ever replaced by a zero.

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

After start-up with the slow tier not yet read, every slow-tier key
(energy counters, settings, faults, cell values among them) is `null`; while
the slow tier is stale, the same keys go `null` again although the fast keys
still carry values.

### Availability payloads

| Topic | Payload | When |
|---|---|---|
| `ecoflow-stream/0123456789ab/availability` | `online` | in every republish pass, after discovery |
| `ecoflow-stream/0123456789ab/availability` | `offline` | explicitly on a graceful stop; by the broker as the Last Will on an unexpected loss |
| `ecoflow-stream/0123456789ab/device` | `online` | while `Snapshot.Ready(now)` is true |
| `ecoflow-stream/0123456789ab/device` | `offline` | while it is false (identity never read, fast tier never completed, or fast tier older than 3 × the fast interval), and explicitly on a graceful stop |

All plain text, retained, QoS 1. Device availability uses exactly the rule
`/readyz` uses, through `Snapshot.Ready`, so the page, the probe and Home
Assistant agree on when the readings are current.

The Last Will has no delay: the broker publishes it as soon as it sees the
connection lost (session expiry 0, so the session ends with the network
connection). A short broker or network blip therefore shows the entities
unavailable until the reconnect's republish pass sets `online` again.

### Publishing (`internal/publisher`)

`Service` holds the publisher, the Home Assistant config, the snapshot
source, a `Connected` function (nil in mock mode, meaning always connected)
and a logger.

**Serialisation.** Every publishing method takes a one-slot channel
semaphore, acquired with a `select` on the caller's context, not a
`sync.Mutex`. The republish pass runs on the MQTT client's connection-up
goroutine while the loop and the teardown run on others; the semaphore
keeps their messages from interleaving (discovery before state), and because
acquiring it gives up when the context ends, `Offline` can never block
behind a pass stalled on a dead broker. The semaphore also guards what was
last published (state bytes, device availability, firmware).

- **Republish pass** (`Republish(ctx)`), in this order: every discovery
  config; bridge `online`; device availability for the current snapshot; the
  state document for the current snapshot. It checks `ctx.Err()` before each
  step and returns at once when the context has ended, so a pass cancelled
  by shutdown never publishes `online` after `offline`. A step's publish
  failure is logged at Warn and does not stop the rest. It rebuilds from the
  current snapshot rather than replaying a cache, since the snapshot is
  always available, and records what it published.
- **Loop tick** (`Tick(ctx, now)`): does nothing while `Connected` reports
  false; the next connection-up pass catches up. Otherwise: if the
  snapshot's firmware differs from the firmware discovery was last published
  with, publish every discovery config again; publish device availability if
  it differs from the last published value; build the state document and
  publish it if its bytes differ from the last published bytes. A failed
  publish leaves the remembered value unchanged, so the next tick retries.
- **Loop** (`Run(ctx, interval)`): a ticker at the fast interval calling
  `Tick`, until `ctx` ends. The interval is `POLL_FAST_INTERVAL`, so the
  state document is published at most once per fast interval.
- **Offline** (`Offline(ctx)`): publishes device `offline`, then bridge
  `offline`.
- **Status** (`Status()`): state, broker connected, last successful publish
  time, publish failure count, last error and time, and the device ID.

Every publish has its own timeout (5 s). The failure counter counts real
publish errors only; a tick skipped while disconnected counts nothing.
Failures are logged by transition: the first at Warn (`mqtt publish failed`,
topic and scrubbed error), then nothing until a publish succeeds
(`mqtt publish recovered`, with the count).

**Waiting for the device ID.** `AwaitDeviceID(ctx, src, interval)` polls the
snapshot every fast interval until `DeviceID` is non-empty and returns it,
logging it once at Info (`device id`, `id=<12 hex>`). It returns
`ErrNoSerial` when the identity has been read and the ID is still empty. The
ID is then fixed for the process: if a later snapshot carries a different
one (another device behind the same address), the service logs
`device id changed; restart to rediscover` at Error once and keeps
publishing under the first ID until a restart.

### Broker client (`internal/mqtt`)

Shaped like the reference's client, with these differences:

- **The connection manager outlives `serve`'s context.** `autopaho`'s
  `NewConnection(ctx, cfg)` derives its internal context from `ctx`;
  cancelling it makes the manager send a normal DISCONNECT (reason code 0)
  at once, which tells the broker to discard the Will, and then stop. If
  `serve`'s context were passed, a SIGTERM would disconnect cleanly before
  teardown could publish `offline`, and both retained availability topics
  would be left `online`. So `Connect` passes `context.WithoutCancel(ctx)`
  to `NewConnection`, and only `Disconnect` ends the manager.
- **`Connect` does not wait for the broker** (no `AwaitConnection`). A broker
  that is down at start-up is retried by `autopaho` in the background, and
  the daemon keeps polling and serving.
- **No Will delay.** The Will is `offline`, QoS 1, retained, on the bridge
  topic, with no `WillDelayInterval`; `SessionExpiryInterval` stays 0 and
  `CleanStartOnInitialConnection` is true, so no session state is kept on
  the broker. (With session expiry 0 a Will delay has no effect anyway,
  since the broker sends the Will when the session ends.)
- **`OnConnectionDown` returns true**, so `autopaho` keeps reconnecting, and
  clears the connected flag. `Connected()` reports the flag, set in
  `OnConnectionUp`.
- **Connection-up hooks are gated.** `OnConnectionUp` starts the hook in a
  goroutine under a hook context, tracked by a wait group, and only while
  the client is not closing. `StopHooks(ctx)` sets closing, cancels the hook
  context and waits for running hooks, bounded by `ctx`. `Disconnect` calls
  it again (it is idempotent) before ending the manager.
- **No subscription** and no inbound message handler: the client is
  publish-only until the control design.
- **Errors are scrubbed of the broker address.** Every error the client
  returns or logs (`OnConnectError`, `Publish`, `Disconnect`) has the
  broker's `host:port`, and the bare host, replaced with `REDACTED`, the
  same rule `internal/modbus` applies to the device address.

Kept from the reference: MQTT 5 through `autopaho`, keepalive 20 s, QoS 1
`Publish`. Connection attempt failures are logged by transition
(`mqtt connection attempt failed` at Warn on the first of an outage, then a
reminder every 5 minutes, the rest at Debug), matching the poller's
`dial failed`; `mqtt connected` is logged at Info and `mqtt connection lost`
at Warn.

### Mock mode and the hooks

- **Mock mode** never builds an MQTT client. The service publishes into
  `Discard`, which logs each message at Debug (`mqtt discard`, topic,
  retained, payload; the payload holds only the device ID and readings), or
  into `Hooks.MQTTPublisher` when a test sets it. The republish pass runs
  once, as soon as the device ID is known, standing in for the
  connection-up hook. `MQTT_BROKER_URL` and its companions are ignored in
  mock mode, as `DEVICE_*` are.
- **Live mode with `MQTT_BROKER_URL`** builds the client once the device ID is
  known; the republish pass runs from its connection-up hook.
- **Live mode without it**: no service and no loop. `serve starting` is
  followed by `mqtt off` at Info, and the status page's MQTT section reads
  `off`.

`Hooks` gains `MQTTPublisher publisher.Publisher`, mock mode only; the
`Hooks` doc block is updated to list it among the mock-only fields.
`publisher.Recording` stores every message in order (topic, payload copy,
retain), so tests can assert order as well as content, and offers the last
message per topic.

### Configuration (`internal/config`)

Added to `config.LoadServe` only (serve-only, like the polling variables), to
`.env.dist` and to `LogValue`:

| Variable | Default | Read in | Rule |
|---|---|---|---|
| `MQTT_BROKER_URL` | empty (MQTT off) | live only | When set: a URL with scheme `mqtt`, `tcp`, `mqtts`, `ssl`, `tls`, `ws` or `wss` (those `autopaho` dials), a host, and no user information; credentials go in the two variables below. |
| `MQTT_USERNAME` | empty | live only | Any string. |
| `MQTT_PASSWORD` | empty | live only | Any string; logged as `REDACTED` when set, empty when not. |
| `MQTT_CLIENT_ID` | `ecoflow-stream-manager` | live only | Non-empty, at most 23 characters of `[0-9A-Za-z_-]`, the set every MQTT broker must accept. |
| `MQTT_TOPIC_PREFIX` | `ecoflow-stream` | every mode | Non-empty; no `+`, `#`, NUL or leading or trailing `/`. |
| `HA_DISCOVERY_PREFIX` | `homeassistant` | every mode | As `MQTT_TOPIC_PREFIX`. |
| `HA_OBJECT_ID_PREFIX` | `ecoflow_stream` | every mode | A slug, `^[a-z0-9_]+$`. |

Validation of `MQTT_BROKER_URL` never wraps or quotes the error from
`url.Parse`, whose text quotes the whole input, user information included.
Each failure has a fixed message naming only the variable:
`MQTT_BROKER_URL: not a valid URL`, `MQTT_BROKER_URL: scheme must be one of
mqtt, tcp, mqtts, ssl, tls, ws, wss`, `MQTT_BROKER_URL: missing host`, and
`MQTT_BROKER_URL: must not contain a user name or password; use
MQTT_USERNAME and MQTT_PASSWORD`.

`Config.MQTTEnabled()` is true when `Mode` is live and `MQTTBrokerURL` is
non-empty. `LogValue` adds the seven fields; the broker URL is logged with
its host replaced by `REDACTED` (scheme and port kept), as the device host
is, and the password as `REDACTED` when set. `String` and `GoString` follow
`LogValue` as today.

### Status page (`internal/server`)

`server.Options` gains `MQTT func() MQTTStatus`; nil means MQTT is off.
`MQTTStatus` is a plain struct defined in `server` (state, device ID, last
publish, publish failures, last error and time); `cmd` adapts
`publisher.Status` into it. A new section after Link shows:

- **State**: `off`, `off: device reported no serial number`,
  `mock (discarding)`, `waiting for device identity`, `connected` or
  `disconnected`.
- **Device ID**: the 12 hex characters, or `—`.
- **Last publish**: time and age, or `—`.
- **Publish failures**: count, and the last error with its time.

The typed section's labels follow the entity names: the "Home" group becomes
"AC output" with its field labelled "Power", and the energy row "Home
consumption" becomes "AC output". Only labels change; the Go fields
(`telemetry.Home.ConsumptionW`, `Energy.HomeConsumptionKWh`) and the register
names keep their names. No test or spec asserts the old labels today.

`/readyz` is unchanged and ignores MQTT entirely.

### Start-up order (`serve`)

Steps marked *new* or *changed* differ from today's `serve`:

1. Load the configuration (*changed*: the seven new variables).
2. Apply the two-key live guard.
3. Build the logger; log `serve starting` with the redacted config and the
   version. *New*: in live mode without a broker URL, log `mqtt off`.
4. In mock mode, start the mock device.
5. Build the poller.
6. Bind `HTTP_ADDR` synchronously; call `OnServe`; serve HTTP in a goroutine.
   The page's MQTT function is already wired; it reports
   `waiting for device identity` until step 8 gets one.
7. Start the poller.
8. *New*: start the MQTT goroutine, unless MQTT is off. It waits for the
   device ID (`AwaitDeviceID`), builds the Home Assistant config and the
   service, then:
   - with a broker: `mqtt.Connect` with `context.WithoutCancel(ctx)`, the
     Will on the bridge topic and `OnConnectionUp` set to the republish
     pass, then the loop;
   - in mock mode: one republish pass into `Discard` or the hook's
     publisher, then the loop;
   - on `ErrNoSerial`: log the warning, set the status, and return.
   A broker that is down does not stop start-up or the poller.
9. Wait for the context to end or the HTTP server to fail.

**A device unreachable at start-up.** MQTT connects only after the first
identity read, because the Will's topic contains the device ID. Until then
nothing is published, and Home Assistant keeps what the previous run left
retained, normally bridge and device `offline`, so the entities show
unavailable. The cost is that a broker misconfiguration (wrong URL or
credentials) is not visible until the device answers; meanwhile the status
page's MQTT section reads `waiting for device identity`.

### Teardown order

Once serving, every exit still takes one teardown path. *New* steps run
first, so `offline` is published while the poller and page still run. Their
timeouts derive from `context.WithoutCancel(ctx)`, as `shutdownHTTP` does,
since `ctx` is usually already cancelled.

1. *New*: cancel the MQTT goroutine and wait for it: the loop stops, and an
   `AwaitDeviceID` still waiting returns.
2. *New*: if a client was built, `StopHooks` with a 5 s timeout: no new
   connection-up hook starts, and a running republish pass is cancelled
   (it stops at its next step) and drained.
3. *New*: if a service was built, `Offline` with a 5 s timeout: device
   `offline`, then bridge `offline` (into `Discard` or the hook's publisher
   in mock mode, so tests see them).
4. *New*: if a client was built, `Disconnect` with a 5 s timeout: the
   manager sends a normal DISCONNECT, so the broker discards the Will, which
   is no longer needed.
5. Stop the poller and wait for it; it closes the device connection.
6. Shut HTTP down within 5 s.
7. Close the mock device.

A failure in steps 2 to 4 is logged at Warn and never changes the exit
status. In code, the MQTT steps are one deferred function registered after
the poller's, so the existing deferred order runs them first.

## Go API sketch

Shapes for the implementer; names may change within the package.

```go
// Package homeassistant builds Home Assistant MQTT discovery and state
// payloads from a telemetry snapshot. It is pure: no I/O, no clock (callers
// pass now), no goroutines.
package homeassistant

const (
	Sensor       = "sensor"
	BinarySensor = "binary_sensor"
)

const (
	Manufacturer           = "EcoFlow"
	Model                  = "STREAM AC 5000"
	DeviceName             = "EcoFlow STREAM"
	DefaultTopicPrefix     = "ecoflow-stream"
	DefaultDiscoveryPrefix = "homeassistant"
	DefaultObjectIDPrefix  = "ecoflow_stream"
	Online, Offline        = "online", "offline"
)

// Config names one device's topics and identity.
type Config struct {
	DiscoveryPrefix string
	TopicPrefix     string
	DeviceID        string
	ObjectIDPrefix  string
}

func (c Config) BaseTopic() string               // <TopicPrefix>/<DeviceID>
func (c Config) StateTopic() string              // <base>/state
func (c Config) AvailabilityTopic() string       // <base>/availability
func (c Config) DeviceAvailabilityTopic() string // <base>/device
func (c Config) DiscoveryTopic(component, key string) string

// Message is one publish; the publisher applies QoS 1 and retain.
type Message struct {
	Topic   string
	Payload []byte
}

// Entity is one row of the entity table.
type Entity struct {
	Component, Key, Name                    string
	DeviceClass, StateClass, Unit, Category string
	Precision                               int // -1 omits the key
	Enabled                                 bool
	// Bridge marks bridge-health entities, which use only the bridge
	// availability topic.
	Bridge bool
	// value returns the state-document value for snap at now: nil for
	// null.
	value func(snap *telemetry.Snapshot, now time.Time) any
}

func Entities() []Entity

// BuildDiscovery returns one retained config per entity, in table order;
// firmware fills sw_version and is omitted when empty.
func (c Config) BuildDiscovery(firmware string) ([]Message, error)

// BuildState returns the state document for snap at now.
func (c Config) BuildState(snap *telemetry.Snapshot, now time.Time) (Message, error)

// DeviceAvailable reports whether the readings in snap are current at now,
// by snap.Ready.
func DeviceAvailable(snap *telemetry.Snapshot, now time.Time) bool

func (c Config) Availability(online bool) Message       // bridge
func (c Config) DeviceAvailability(online bool) Message // device
```

```go
// Package publisher publishes Home Assistant discovery, availability and
// state for one device through a Publisher, and runs the publish loop.
package publisher

// Publisher sends one message; the transport fixes QoS at 1.
type Publisher interface {
	Publish(ctx context.Context, topic string, payload []byte, retain bool) error
}

// SnapshotSource is the poller as the publisher sees it; the HTTP server
// takes the same one-method interface.
type SnapshotSource interface {
	Snapshot() *telemetry.Snapshot
}

// ErrNoSerial reports a device whose identity was read but whose serial
// number is empty, so it has no device ID.
var ErrNoSerial = errors.New("device reported no serial number")

// Discard logs each message at Debug and drops it.
type Discard struct{ Log *slog.Logger }

// Recording keeps every message in order, for tests.
type Recording struct{ /* mutex, []Record */ }
type Record struct {
	Topic   string
	Payload []byte
	Retain  bool
}
func NewRecording() *Recording
func (r *Recording) Records() []Record
func (r *Recording) Last(topic string) (Record, bool)

type Options struct {
	Publisher Publisher
	Config    homeassistant.Config
	Source    SnapshotSource
	Log       *slog.Logger
	// Mode is shown in Status: "mock" or "broker".
	Mode string
	// Connected reports the broker connection; nil means always connected
	// (mock mode).
	Connected func() bool
}

// Service serialises its publishes with a one-slot channel semaphore that
// gives up when the caller's context ends.
type Service struct{ /* sem chan struct{}; last published state … */ }

func NewService(opts Options) *Service
func (s *Service) Republish(ctx context.Context)
func (s *Service) Tick(ctx context.Context, now time.Time)
func (s *Service) Run(ctx context.Context, interval time.Duration)
func (s *Service) Offline(ctx context.Context) error // device, then bridge
func (s *Service) Status() Status

type Status struct {
	Mode        string
	Connected   bool
	DeviceID    string
	LastPublish time.Time
	Failures    int
	LastError   string
	LastErrorAt time.Time
}

// AwaitDeviceID returns the snapshot's device ID once it is non-empty,
// checking every interval; ErrNoSerial once the identity has been read
// with an empty serial; or ctx's error.
func AwaitDeviceID(ctx context.Context, src SnapshotSource, interval time.Duration) (string, error)
```

```go
// Package mqtt is the broker client: an autopaho connection manager with a
// retained "offline" Last Will, a gated reconnect hook and QoS 1 publish.
// Its errors never name the broker's address.
package mqtt

type Options struct {
	BrokerURL, Username, Password, ClientID string
	// WillTopic receives the retained "offline" Last Will.
	WillTopic string
	Log       *slog.Logger
	// OnConnectionUp runs in a goroutine on every (re)connect, under a
	// context that StopHooks cancels.
	OnConnectionUp func(ctx context.Context)
}

type Client struct{ /* … */ }

// Connect starts the connection manager under context.WithoutCancel(ctx)
// and returns without waiting for the broker.
func Connect(ctx context.Context, opts Options) (*Client, error)
func (c *Client) Publish(ctx context.Context, topic string, payload []byte, retain bool) error
func (c *Client) Connected() bool
// StopHooks stops new connection-up hooks, cancels running ones and waits
// for them, bounded by ctx. Idempotent.
func (c *Client) StopHooks(ctx context.Context)
// Disconnect calls StopHooks, then ends the connection manager with a
// normal DISCONNECT.
func (c *Client) Disconnect(ctx context.Context) error
```

```go
// internal/telemetry
func DeviceID(serial string) string // first 12 hex of sha256, "" for ""
func (t *Table) DeviceID() string
type Snapshot struct {
	// existing fields unchanged, plus:
	// DeviceID is the first 12 hex characters of sha256 of the serial
	// number, "" until it has been read. It is the only form of the serial
	// a snapshot carries besides the masked raw row.
	DeviceID string
}
```

```go
// internal/config
type Config struct {
	// existing fields unchanged, plus:
	MQTTBrokerURL, MQTTUsername, MQTTPassword, MQTTClientID string
	MQTTTopicPrefix, HADiscoveryPrefix, HAObjectIDPrefix    string
}
func (c *Config) MQTTEnabled() bool
```

```go
// internal/cmd
type Hooks struct {
	// existing fields unchanged, plus:
	// MQTTPublisher, when set, receives everything serve would publish in
	// MODE=mock instead of the discarding publisher.
	MQTTPublisher publisher.Publisher
}
```

```go
// internal/server
type MQTTStatus struct {
	State, DeviceID, LastError string
	LastPublish, LastErrorAt   time.Time
	Failures                   int
}
type Options struct {
	// existing fields unchanged, plus:
	// MQTT reports the MQTT publisher's status; nil shows MQTT as off.
	MQTT func() MQTTStatus
}
```

## Requirement IDs proposed

New prefixes in `REQUIREMENTS.md`:

| Prefix | Area |
|---|---|
| `MQ` | MQTT: the broker client, the publisher service, the publish loop and its status |
| `HA` | Home Assistant payloads: entities, topics, discovery, state and availability |

### MQ — MQTT

- **REQ-MQ-01** The broker client uses `autopaho` (MQTT 5) with a 20 s keepalive, clean start, session expiry 0 and a Last Will of `offline`, QoS 1, retained, on the bridge availability topic, with no Will delay. → `internal/mqtt/client.go`
- **REQ-MQ-02** `Connect` starts the connection manager under `context.WithoutCancel` of its context and returns without waiting for the broker; only `Disconnect` ends the manager; `autopaho` reconnects by itself, `OnConnectionDown` always returns true, and `Connected` reports the connection from the up and down callbacks. → `internal/mqtt/client.go`
- **REQ-MQ-03** `OnConnectionUp` runs the hook in a tracked goroutine under a cancellable hook context, only while the client is not closing; `StopHooks` stops new hooks, cancels and drains running ones within its context, and `Disconnect` calls it before ending the manager with a normal DISCONNECT. → `internal/mqtt/client.go`
- **REQ-MQ-04** The client publishes at QoS 1 and subscribes to nothing. → `internal/mqtt/client.go`
- **REQ-MQ-05** Errors the client returns or logs never contain the broker's host or `host:port`; both are replaced with `REDACTED`. → `internal/mqtt/client.go`
- **REQ-MQ-06** `Publisher` is the only seam between the service and a transport; `Discard` logs each message at Debug and drops it; `Recording` keeps every message in order with a copy of its payload. → `internal/publisher/publisher.go`
- **REQ-MQ-07** The service serialises every publishing method with a one-slot channel semaphore acquired under the caller's context, so no call blocks past its context behind another. → `internal/publisher/service.go`
- **REQ-MQ-08** The republish pass publishes, in order, every discovery config, bridge `online`, device availability and the state document for the current snapshot, retained; it checks its context before each step and stops when the context has ended; a failing publish is logged at Warn and does not stop the rest. → `internal/publisher/service.go`
- **REQ-MQ-09** The loop ticks once per `POLL_FAST_INTERVAL`; a tick does nothing while the broker is disconnected; otherwise it republishes discovery when the firmware differs from the one discovery was last published with, publishes device availability only on a change and the state document only when its bytes differ from the last successfully published document, and retries a failed publish on the next tick. → `internal/publisher/service.go`
- **REQ-MQ-10** Nothing is published until the snapshot carries a device ID; an identity read with an empty serial keeps MQTT off for the run with a Warn log; the first ID is kept for the process, and a different later ID is logged at Error once and ignored. → `internal/publisher/service.go`
- **REQ-MQ-11** Each publish is bounded by a 5 s timeout; only publish errors are counted, they are logged by transition (first failure, recovery), and they never affect `/readyz` or the poller. → `internal/publisher/service.go`
- **REQ-MQ-12** `Offline` publishes device `offline`, then bridge `offline`. → `internal/publisher/service.go`
- **REQ-MQ-13** `Status` reports state, broker connection, device ID, last successful publish, failure count and last error. → `internal/publisher/service.go`
- **REQ-MQ-14** A test against a real broker runs only when `MQTT_TEST_BROKER_URL` is set, and CI runs it in a job that starts `eclipse-mosquitto` (pinned by digest) with a `docker run` step, published on `127.0.0.1` only and using the image's no-authentication config. → `internal/mqtt/integration_test.go`

### HA — Home Assistant payloads

- **REQ-HA-01** The entity table has one row per typed field except the manufacturer, plus `device_connected` and `last_update`: 38 rows, 14 enabled by default, unique keys, and every register of `telemetry.Sources` feeding exactly one row except `manufacturer`. → `internal/homeassistant/entities.go`
- **REQ-HA-02** Topics are `<MQTT_TOPIC_PREFIX>/<id>/state`, `/availability`, `/device` and `<HA_DISCOVERY_PREFIX>/<component>/<id>_<key>/config`, where `<id>` is the snapshot's device ID. → `internal/homeassistant/topics.go`
- **REQ-HA-03** Each discovery config carries `~`, `name`, `unique_id` `<id>_<key>`, `object_id` `<HA_OBJECT_ID_PREFIX>_<key>`, `default_entity_id`, `state_topic` `~/state`, a `value_template` reading `value_json.<key>`, the row's non-empty classes, `enabled_by_default: false` for a disabled row, and one shared device block (identifiers `[<id>]`, manufacturer `EcoFlow`, model, name, and `sw_version` from the firmware when known). → `internal/homeassistant/discovery.go`
- **REQ-HA-04** Reading entities list the bridge and device availability topics in full with `availability_mode: all`; bridge-health entities use only the bridge topic. → `internal/homeassistant/discovery.go`
- **REQ-HA-05** Binary sensors render `ON`, `OFF`, or `None` for a null value, with `payload_on: ON` and `payload_off: OFF`. → `internal/homeassistant/discovery.go`
- **REQ-HA-06** The state document holds every entity key, sorted; a value is `null` when never read, not finite or stale at `now` (any source row stale), and never a substituted zero; floats are the shortest float32 form; powers keep the device's sign. → `internal/homeassistant/state.go`
- **REQ-HA-07** Device availability is `online` exactly when `Snapshot.Ready(now)` is true. → `internal/homeassistant/state.go`
- **REQ-HA-08** The six lifetime energy counters are `device_class: energy`, `state_class: total_increasing`, `kWh`, with no `last_reset`. → `internal/homeassistant/entities.go`
- **REQ-HA-09** No topic, payload or unique ID contains the serial number, full or masked; the device ID is the only identifier. → `internal/homeassistant/discovery.go`
- **REQ-HA-10** The package is pure: no I/O, no clock, no goroutines, and imports no internal package but `telemetry` and `stream`. → `internal/homeassistant/doc.go`

### Amended and added in existing prefixes

Each line is the full replacement text.

- **REQ-SC-01** (amended) The module is `github.com/gsdevme/ecoflow-stream-manager` at `go 1.27.0` with no `toolchain` line, and its only direct dependencies are `github.com/spf13/cobra`, `github.com/joho/godotenv` and `github.com/eclipse/paho.golang` (MQTT 5 with automatic reconnect for the Home Assistant bridge; the standard library has no MQTT client). → `go.mod`
- **REQ-SC-13** (amended) Nothing below `main` reads the process arguments, environment, standard streams or `.env`: `Run` and `RunWith` take args, a getenv function and stdout/stderr writers, and `Hooks` lets tests replace the mock device's words and options and the MQTT publisher (`MockWords`, `MockOptions`, `OnMock`, `MQTTPublisher`, mock mode only) and learn `serve`'s bound HTTP address (`OnServe`, fired in both modes). → `internal/cmd/root.go`
- **REQ-CF-10** (amended) `.env.dist` lists every variable with its default and ships `MODE=mock`, an empty `DEVICE_HOST` and an empty `MQTT_BROKER_URL`. → `.env.dist`
- **REQ-CF-15** (amended) The polling, HTTP and MQTT variables are serve-only: `config.LoadServe` validates `POLL_FAST_INTERVAL`, `POLL_SLOW_INTERVAL`, `POLL_PACE`, `HTTP_ADDR`, `MQTT_TOPIC_PREFIX`, `HA_DISCOVERY_PREFIX` and `HA_OBJECT_ID_PREFIX` in every mode and the other MQTT variables in live mode, their errors joined with the rest; `config.Load` (used by `capture`) neither reads nor validates any of them and keeps their defaults; `LogValue` logs them. → `internal/config/config.go`
- **REQ-CF-16** `config.LoadServe` reads `MQTT_BROKER_URL`, `MQTT_USERNAME`, `MQTT_PASSWORD` and `MQTT_CLIENT_ID` (default `ecoflow-stream-manager`) only when `MODE=live`; a set broker URL must have one of the schemes `mqtt`, `tcp`, `mqtts`, `ssl`, `tls`, `ws`, `wss`, a host and no user information, each failure reported with a fixed message that neither wraps the `url.Parse` error nor quotes the URL; the client ID must be 1–23 characters of `[0-9A-Za-z_-]`. → `internal/config/config.go`
- **REQ-CF-17** `MQTT_TOPIC_PREFIX` (default `ecoflow-stream`) and `HA_DISCOVERY_PREFIX` (default `homeassistant`) are read in every mode and must be non-empty, without `+`, `#`, NUL or a leading or trailing `/`; `HA_OBJECT_ID_PREFIX` (default `ecoflow_stream`) must match `^[a-z0-9_]+$`. → `internal/config/config.go`
- **REQ-CF-18** Neither the MQTT password nor the broker host is ever printed: `LogValue`, `String` and `GoString` show the password as `REDACTED` when set and the broker URL with its host replaced by `REDACTED`, and no validation error quotes either. → `internal/config/config.go`
- **REQ-TM-10** `Table.Update` sets the device ID, the first 12 hex characters of `sha256` of the decoded serial text, when it stores `serial_number`, then masks the value as before; `Snapshot.DeviceID` carries it, `""` until read or when the serial is empty, and it is the only form of the serial a snapshot holds besides the masked raw row. → `internal/telemetry/raw.go`
- **REQ-PL-12** (amended) `Snapshot` loads an atomic pointer and never returns nil; a snapshot is published at construction and after every read and every link change, and carries the raw table's device ID. → `internal/poller/poller.go`
- **REQ-LC-02** (amended) `serve` loads config, applies the guard, logs the redacted config and the version (and `mqtt off` in live mode without a broker URL), starts the mock in mock mode, builds the poller, binds `HTTP_ADDR` synchronously (a bind error exits 1 before any dial), calls `OnServe` with the bound address, starts the poller, then, unless MQTT is off, starts a goroutine that waits for the device ID and connects to the broker under `context.WithoutCancel` (live) or uses the discarding or hooked publisher (mock) and runs the republish pass and the loop; a failed first dial is not fatal, and a broker that is down never stops start-up. → `internal/cmd/serve.go`
- **REQ-LC-03** (amended) Once serving, every exit takes one teardown path (exits before serving close only what was started): the MQTT goroutine is stopped and awaited; connection-up hooks are stopped, cancelled and drained; device `offline` and bridge `offline` are published and the client disconnected, each within 5 s of a context derived with `context.WithoutCancel`; then the poller is stopped and awaited, HTTP is shut down within 5 s, and the mock is closed; a signal exits 0. → `internal/cmd/serve.go`
- **REQ-LC-06** MQTT is on in live mode only when `MQTT_BROKER_URL` is set, and `mqtt off` is logged otherwise; mock mode never builds a broker client. → `internal/cmd/serve.go`
- **REQ-HS-09** The status page has an MQTT section (state, including `waiting for device identity`, device ID, last publish, publish failures and last error), shown as off when the server has no MQTT status function; the typed section labels `system_consumption_power` and `energy_home_consumption` as "AC output"; `/readyz` ignores MQTT. → `internal/server/page.go`

## Calls made on the owner's behalf

Made while writing the design and accepted by the owner with it; any can
still be corrected.

1. **Two availability topics.** A dead device shows its readings as
   unavailable rather than frozen at their last values, while "Device
   connected" stays available to say why.
2. **No Will delay, no broker session.** The Will is sent as soon as the
   broker sees the connection lost; session expiry is 0 with clean start.
   A short broker blip shows the entities unavailable until the reconnect's
   republish pass, which is honest about the gap and keeps no session state
   on the broker. (The reference sets a Will delay, which with session
   expiry 0 has no effect.)
3. **No derived values.** No unsigned halves of signed powers, no balance, no
   daily counters. Home Assistant can derive them, and the polling design's
   rule stands until signs are confirmed.
4. **The state document at most once per fast interval (5 s), and only when
   it changed.** Faster would publish the same poll twice; slower would
   leave automations behind the page. Because `last_update` moves with every
   fast pass, the document changes every fast interval while polling is
   healthy; the change check mostly saves publishes during stalls.
5. **No subscription to `homeassistant/status`.** Every message is retained,
   so a restarted Home Assistant reads discovery and state from the broker
   without a birth-message trigger; the republish pass covers broker
   restarts. It also keeps the client publish-only until the control design.
6. **MQTT problems never make the daemon unready.** `/readyz` is about the
   device; if a broker outage made the deployment restart the daemon, it
   would also restart the poller and lose its stall and reconnect record.
7. **An integration test against a real broker**, run only when
   `MQTT_TEST_BROKER_URL` is set, plus a CI job. The unit tests cannot catch
   an `autopaho` behaviour change (the Will, a reconnect, retained
   delivery); a real broker can, and the job keeps it off every developer's
   `make test`. The job starts Mosquitto with a `docker run` step rather
   than a `services:` entry, because a service container cannot override
   its command and `eclipse-mosquitto:2` without a config listens only
   inside its container; the step runs the image's bundled
   no-authentication config, published on `127.0.0.1` only.
8. **The broker's address is treated like the device's.** The logged config
   redacts its host, the client scrubs it from errors, and config validation
   never quotes the URL.

Refinements made while writing this design, also open to review:

9. The connection manager runs under `context.WithoutCancel`, and only
   `Disconnect` ends it, so a signal cannot disconnect cleanly (discarding
   the Will) before `offline` is published. The reference passes the run
   context and has this gap.
10. `Connect` does not wait for the broker, unlike the reference, so a broker
    that is down never holds up polling or the page.
11. MQTT starts only once the device ID is known, because the Will's topic
    contains it; until then the previous run's retained `offline` stands.
12. A different device behind the same address keeps the first ID until a
    restart; an empty serial keeps MQTT off for the run.
13. Discovery is republished when the firmware changes, so `sw_version`
    follows a firmware update.
14. The manufacturer is a constant in the device block, not an entity;
    `master_flag` is a disabled diagnostic sensor; `pack1_soh` has no device
    class.
15. The status page's "Home" labels become "AC output", matching the
    entities.
16. Reading entities' availability entries use full topics, not `~/…`;
    binary sensors render a null value as unknown, not `OFF`.
17. The republish pass rebuilds the state from the current snapshot instead
    of replaying a cache, and device availability uses `Snapshot.Ready`, the
    `/readyz` rule.

## Open points

None. The two questions this design raised were put to the owner and
answered:

- **The AC output counter** from `energy_home_consumption` is keyed
  `ac_output_energy` and named "AC output energy". It matches "AC output
  power" and says what the register measures on this installation. Keys
  cannot be renamed after the first release without orphaning the entity.
- **The device ID** is the unkeyed 12-hex `sha256` of the serial, in topics,
  unique IDs and logs. It keeps the serial out of the broker, the Home
  Assistant registry and logs. It is unkeyed and serials are structured, so
  a determined reader of the broker could recover the serial by brute force;
  that is accepted for a private broker. A keyed hash would need a secret in
  configuration and would change every ID if the secret changed.

## Left to the builder

- Exact Go type shapes, field names and the file split within packages.
- Log message wording beyond the names given here.
- The status page markup for the MQTT section.
- Whether the integration test gets a `make` target.

## Verification

- Per task: `make build vet test test-e2e lint fmt-check` and
  `go test -race ./...` clean.
- `homeassistant`: exact-payload tests (byte comparison against golden JSON)
  for `battery_power`, `pack1_soh`, `on_grid`, `grid_port_import_energy`,
  `device_connected` and `last_update`; the entity table invariants of
  REQ-HA-01; the state document for a full snapshot, a never-read snapshot
  (all `null` but `device_connected`), a snapshot with a stale slow tier
  (slow keys `null`, fast keys set) and NaN floats; device availability for
  ready, never-ready and stale snapshots; topics with non-default prefixes.
- No serial anywhere: with the synthetic serial `ES22SYNTH0000001` in the
  snapshot's source rows, no discovery payload, topic, state document,
  status or captured log line contains `SYNTH0000001` or the masked form,
  and the device ID equals the first 12 hex characters of its `sha256`.
- `telemetry`: `DeviceID` of a known string and of `""`; `Table.Update` sets
  the ID and still stores the masked value; the ID survives later reads.
- `publisher`, with `Recording` and `testing/synctest`: republish order;
  state published once for an unchanged snapshot over several ticks and
  again after a change; device availability published only on transitions
  (ready → stale → ready); nothing published and nothing counted while
  `Connected` is false; a failed publish retried on the next tick and
  counted once; failure logging by transition; discovery republished when
  the firmware changes and not otherwise; nothing published before the
  device ID; `ErrNoSerial` for an identity read with an empty serial; a
  changed ID ignored; a pass with a cancelled context publishes nothing
  further; `Offline` acquires the semaphore or returns when its context
  ends while a pass holds it on a blocking publisher.
- Shutdown race: with a publisher that blocks until released, a connection-up
  republish pass fired during teardown (before, during and after
  `StopHooks`) never leaves `online` as the last retained message on either
  availability topic.
- `mqtt`: the client config with no I/O (Will topic, payload, QoS, retain,
  no Will delay, clean start, session expiry 0, credentials passed
  through); `OnConnectionDown` returns true; hooks refused after
  `StopHooks` and drained by it; error scrubbing of the broker host and
  `host:port` from a dial failure.
- `config`: defaults, bounds and redaction of the seven variables; the
  broker variables ignored in mock mode; a URL with user information, a bad
  scheme, a missing host and an unparseable URL each refused with their
  fixed message, none quoting the URL or its password.
- `server`: the MQTT section for off, no-serial, mock, waiting and connected
  states; the "AC output" labels; `/readyz` unchanged by MQTT status.
- e2e through `cmd.RunWith`: mock-mode `serve` with `Hooks.MQTTPublisher` set
  to a `Recording` receives 38 discovery configs, bridge `online`, a state
  document holding the synthetic values, and, waiting for the latest device
  availability message rather than the first, device `online`; on cancel,
  device `offline` then bridge `offline` are the last two messages; no
  recorded topic or payload, nor stdout or stderr, contains the synthetic
  serial; a mock run with `MQTT_BROKER_URL` set opens no connection.
- Real broker, when `MQTT_TEST_BROKER_URL` is set (locally against a
  throwaway Mosquitto on loopback, and in the CI job): connect, retained
  publish read back by a second client, the Will delivered at once after
  the client's connection is dropped without a DISCONNECT, no Will after
  `Disconnect`, cancelling the context given to `Connect` does not
  disconnect, and the connection-up hook run again after the broker
  restarts.
- End of branch: `/spec-reconcile` reports no drift; CI green on the pull
  request.
- The owner, after merge: run the release image with `MODE=live`, `--live`
  and `MQTT_BROKER_URL` pointing at the deployment's private broker, and
  check in Home Assistant that the device appears with 14 enabled entities,
  that the energy counters are accepted by the Energy dashboard, that
  pulling the device's network shows the readings unavailable within
  3 × the fast interval while "Device connected" reads off, and that a
  graceful stop leaves both availability topics `offline`.

## Docs to change in the implementation

- New `docs/specs/07-mqtt-home-assistant.md`: topics, the entity table,
  payload rules, availability and the Will, missing values, configuration,
  start-up and teardown, mock behaviour, the unconfirmed grid sign, and that
  the grid port counters measure the unit's grid port, not the house meter,
  for anyone setting up the Energy dashboard.
- `docs/specs/REQUIREMENTS.md`: the `MQ` and `HA` prefixes and lines above,
  and the amended `SC`, `CF`, `TM`, `PL`, `LC` and `HS` lines.
- `docs/specs/00-overview.md`: MQTT moves from "does not exist" to "exists";
  three direct dependencies.
- `docs/specs/04-telemetry.md`: the device ID.
- `docs/specs/05-serve.md`: the new variables, start-up and teardown order,
  the MQTT section of the page and the "AC output" labels.
- `docs/specs/06-container.md`: the MQTT variables in the configuration
  section and in the placeholder deployment snippet (broker URL and
  password as placeholders).
- `README.md`, `.env.dist`, `CLAUDE.md` ("MQTT and control are not built
  yet" becomes "control is not built yet").
- `.claude/skills/home-assistant-mqtt-discovery/SKILL.md`: a hashed device
  ID in place of the serial; the second availability topic with
  `availability_mode: all`; `enabled_by_default: false` for secondary
  entities; the null-safe binary sensor template; full topics in
  `availability` list entries; no device class for state of health; the
  Will without delay and explicit `offline` before a clean disconnect;
  `total_increasing` for a lifetime counter whose reset behaviour is
  unknown.

## After this design

1. The implementation plan in
   `docs/superpowers/plans/2026-12-08-mqtt-home-assistant.md`, one task per
   commit, in the order: device ID (telemetry, poller) → config →
   `homeassistant` → `publisher` → `mqtt` with the integration test and CI
   job → status page → `serve` wiring and e2e → product specs, requirements
   and the skill.
2. The `go-http-pattern-planner` agent is run before the status page and
   `serve` tasks, as `CLAUDE.md` requires.
3. Execution as before: one implementer and one reviewer per task, a
   whole-branch review, `/spec-reconcile`, then a pull request.
