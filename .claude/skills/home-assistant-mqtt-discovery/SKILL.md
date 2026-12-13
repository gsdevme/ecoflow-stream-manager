---
name: home-assistant-mqtt-discovery
description: Use when building or reviewing MQTT payloads and topics for Home Assistant autodiscovery (discovery configs, device blocks, availability/LWT, device_class/state_class, shared-state-topic pattern). Source of truth for internal/homeassistant.
---

# Home Assistant MQTT autodiscovery

Home Assistant (HA) can create entities automatically from **retained** MQTT
"discovery" config messages. This skill captures the rules this project
follows.

## Topic structure

Per-entity discovery topic:

```
<discovery_prefix>/<component>/<node_id>/<object_id>/config
```

- `discovery_prefix` — default `homeassistant`.
- `component` — `sensor`, `binary_sensor`, `number`, `select`, `switch`, `button`, etc.
- We use `<discovery_prefix>/<component>/<device_id>_<key>/config`
  (object_id only form), where `<device_id>` is the first 12 lower-case hex
  characters of `sha256(serial)`. The serial number, full or masked, never
  appears in a topic, payload, `unique_id` or `identifiers`.
- Publish **retained, QoS 1** so HA rebuilds entities after a broker restart
  with no producer restart. An empty retained payload on the same topic
  **deletes** the entity.

## Shared state topic pattern (preferred)

Instead of one topic per value, publish **one retained JSON document** per
device and point every entity at it with a `value_template`:

```json
{ "state_topic": "ecoflow-stream/<device_id>/state",
  "value_template": "{{ value_json.battery_soc }}" }
```

Benefits: fewer topics, atomic multi-value updates, one retained message to
restore full state. A missing value is JSON `null`, which a sensor template
renders as `None` (unknown). Booleans render null-safe via
`{% if value_json.on_grid is none %}None{% elif value_json.on_grid %}ON{% else %}OFF{% endif %}`
with `payload_on: ON` / `payload_off: OFF`, so a missing value is unknown
rather than `OFF` (which, for `on_grid`, would read as an outage); never
`{{ 'ON' if … else 'OFF' }}`.

## The `~` base-topic abbreviation

Set `~` once and reference it with a leading `~`:

```json
{ "~": "ecoflow-stream/<device_id>",
  "state_topic": "~/state",
  "availability_topic": "~/availability" }
```

## Shared device block

Give every entity the **same** `device` block so HA groups them under one
device:

```json
{ "device": {
    "identifiers": ["<device_id>"],
    "manufacturer": "EcoFlow",
    "model": "STREAM AC 5000",
    "name": "EcoFlow STREAM" } }
```

`unique_id` = `<device_id>_<key>` (stable, unique) — required for the entity
to be editable in the HA UI, and deliberately device-scoped so a rename never
orphans the registry row. **Entity ids come from a separate prefix**
(`HA_OBJECT_ID_PREFIX`, default `ecoflow_stream`): publish `object_id` =
`<prefix>_<key>` **and** `default_entity_id` = `<component>.<prefix>_<key>`,
so HA assigns `sensor.ecoflow_stream_battery_soc`. Current cores read
`default_entity_id` and ignore a payload `object_id`; older cores read only
`object_id`; emitting both is safe because the MQTT platform discovery schemas
drop unknown keys (`extra=vol.REMOVE_EXTRA`).

Secondary entities (such as pack, cell, count, fault, setting and identity
values) carry `"enabled_by_default": false`, so HA registers them disabled
and the owner enables what they want; primary entities omit the key, whose
default is true.

## Availability (LWT)

Two retained availability topics, both `online` / `offline`:

- **Bridge** `~/availability`: the daemon's broker connection. Set a **Last
  Will** on it = `offline`, QoS 1, retained, with **no Will delay**, so the
  broker publishes it at once when the connection drops without a
  DISCONNECT. Publish `online` (retained) after every connect.
- **Device** `~/device`: whether the readings are current (identity read and
  the fast tier fresh), published on transitions.
- On graceful stop, publish `offline` (retained) **explicitly**, device
  first, then bridge, then disconnect normally (a normal DISCONNECT discards
  the Will).
- A reading entity lists both and needs both:
  `"availability": [{"topic": "ecoflow-stream/<device_id>/availability", …}, {"topic": "ecoflow-stream/<device_id>/device", …}]`
  with `"availability_mode": "all"`, each entry spelling out
  `payload_available: online` and `payload_not_available: offline`. List
  entries use **full topics**, not `~/…`, so they do not rely on `~`
  expansion inside list items.
- A bridge-health entity (`device_connected`, `last_update`) uses the bridge
  topic only (`availability_topic: ~/availability` with the two payloads),
  so it stays available, and can say the device is unreachable, while the
  device topic is `offline`. Daemon-side entities (below) do the same.

## device_class / state_class cheatsheet

- **Power** (W): `device_class: power`, `state_class: measurement`. Where
  power is **signed**, the sign encodes direction (e.g. battery charge versus
  discharge) — expose the signed value, don't split into two entities.
- **Energy** (kWh): `device_class: energy`. A counter that only goes up and
  may restart from 0 → `state_class: total_increasing`; HA takes a drop as a
  new meter cycle. That covers a **daily** counter that resets at midnight
  and a lifetime counter whose reset behaviour is unknown, such as this
  device's: `total` there would book a reset as the whole lifetime figure of
  negative energy. Publish missing or non-finite values as `null`, never 0,
  or a spurious 0 counts as a reset. Use `total` with `last_reset`
  (`last_reset_value_template` in MQTT) only for a value that can also go
  down and resets at known moments.
- **Voltage / current / temperature / frequency**: matching `device_class`
  (`voltage`, `current`, `temperature`, `frequency`),
  `state_class: measurement`.
- **Battery SOC** (%): `device_class: battery`, `state_class: measurement`.
- **Battery SOH** (%): **no** `device_class` (`battery` means charge level,
  which state of health is not), `state_class: measurement`,
  `entity_category: diagnostic`.
- **Duration** (seconds): `device_class: duration`,
  `unit_of_measurement: s`. A point in time is a `timestamp` sensor (RFC3339
  string, no unit).
- **binary_sensor**: e.g. `battery_charging`; `problem` from a status value.
- **Controls**: a settable value as `number` (with `min`, `max`, `step`,
  `unit_of_measurement`, e.g. a percentage with min 0, max 100); a mode as
  `select` or `switch`. Each control write goes through a read-before-write
  guard: read the current value and skip the write when it already matches.
- `entity_category: diagnostic` demotes non-primary entities (e.g. battery
  SOH, last-updated) out of the main area.

## Daemon-side entities: a second state topic

Entities that describe the daemon rather than the device's readings (here
the device-control entities) read their own retained JSON document, not the
state document: `state_topic: ~/plan` with a per-entity `value_template`
(`{{ value_json.control.state }}`). They use bridge availability only, like
bridge-health entities. Render a missing value as `None` (unknown) in the
template, never a substituted 0 when 0 is a real value (a 0 W target):
`{% if value_json.active %}{{ … }}{% else %}None{% endif %}`.

## enum sensors

`device_class: enum` with `options: [...]`, the full list of states the
template can render. No `state_class` and no unit. A template that renders
`None` is unknown, not an invalid option. Keep the option strings
snake_case so they work in templates and automations.

## JSON attributes

`json_attributes_topic` (a topic, `~` works) plus `json_attributes_template`,
which must render a JSON **object**:
`{{ {'windows': value_json.windows, 'revision': value_json.revision} | tojson }}`.
Each top-level key becomes an entity attribute. Use it for structured detail
(a list, a timestamp beside an enum) that does not fit one state, which is
capped at 255 characters.

## button

`component: button` takes `command_topic` and `payload_press` (default
`PRESS`), with `qos` and `retain` (keep `retain: false` for a command, or
the broker replays it). It has **no** `state_topic` or `value_template`;
availability and the device block work as for any entity. Example:
`command_topic: ~/plan/set`, `payload_press: {"windows":[]}`, `qos: 1`.

## Removing entities

Publish an **empty retained payload** on an entity's discovery topic to
delete it; HA removes the entity and the broker drops the retained config.
Do the same on any retained state topic that only those entities read, so
no stale document stays on the broker. Removal is how a feature that can be
switched off cleans up after itself: publish the configs while it is on and
the empty payloads while it is off.

## Common abbreviations (optional, compact payloads)

`~`, `stat_t` (state_topic), `avty_t` (availability_topic), `json_attr_t`
(json_attributes_topic), `dev` (device), `uniq_id`, `obj_id`, `name`,
`dev_cla` (device_class), `stat_cla` (state_class), `unit_of_meas`, `val_tpl`
(value_template), `ent_cat` (entity_category), `pl_on`/`pl_off`,
`pl_avail`/`pl_not_avail`. Full keys are equally valid; don't mix
half-and-half within a payload confusingly.

## Pitfalls

- Forgetting `retain=true` → entities vanish after a broker restart.
- `total` without `last_reset` on a counter that can reset (a **daily**
  counter at midnight, or a lifetime counter whose reset behaviour is
  unknown) → HA records the drop as negative energy; use
  `total_increasing`.
- Splitting a signed power value into **two independently sourced** entities
  → they can disagree; publish one signed value. Deriving unsigned
  `battery_charge_power` / `battery_discharge_power` as
  `max(±battery_power, 0)` *from* that one signed value is not the same thing
  and is fine — HA's Riemann-sum integration helper needs unsigned inputs —
  as long as the signed sensor stays the source of truth.
- Reusing a `unique_id` across entities → HA rejects/merges them.
- Not setting `availability_topic` on entities → they never show
  "unavailable".
- Changing a discovery topic's `<object_id>` orphans the old retained config
  (publish an empty payload to the old topic to clean it up).
