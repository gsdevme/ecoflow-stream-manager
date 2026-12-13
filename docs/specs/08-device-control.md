# 08 — Device control

Home Assistant queues timed charge and discharge windows over MQTT, and the
daemon applies them to the device over local Modbus TCP. This file grows with
the feature and is completed at the end of the branch.

## Package import rules

Each package may import only the internal packages in its row; imports from
outside the module are not checked.

| Package | May import (internal) |
|---|---|
| `cmd` | `internal/cmd` |
| `internal/cmd` | any internal package |
| `internal/buildinfo` | none |
| `internal/config` | none |
| `internal/stream` | none |
| `internal/modbus` | none |
| `internal/mqtt` | none |
| `internal/control` | none |
| `internal/telemetry` | `stream` |
| `internal/telemetry/telemetrytest` | `telemetry`, `stream`, `mockdevice` |
| `internal/mockdevice` | `stream` |
| `internal/poller` | `stream`, `telemetry` |
| `internal/homeassistant` | `telemetry`, `stream` |
| `internal/publisher` | `homeassistant`, `telemetry` |
| `internal/server` | `telemetry`, `stream` |

The table guarantees that only `internal/cmd` imports `modbus`, `mqtt` or
`control`, and that the poller imports neither `control` nor `modbus`.
`internal/archtest` enforces it on every non-test `.go` file in the module,
failing on a forbidden internal import or on a package with no row.
Test files and the `e2e` suite are exempt.
A new package needs a row here and in the test's table before it can land.
