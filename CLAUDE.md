# CLAUDE.md

## What this is

`ecoflow-stream-manager` is a Go 1.27 daemon that bridges an EcoFlow STREAM
system to MQTT with Home Assistant autodiscovery. `capture` confirms the
register map, and `serve` polls the device, builds typed telemetry and
serves a status page and health endpoints, and, when `MQTT_BROKER_URL` is
set in live mode, also publishes to MQTT with Home Assistant discovery
(`docs/specs/07-mqtt-home-assistant.md`); with `CONTROL_ENABLED=true`,
`serve` also applies timed control windows from Home Assistant
(`docs/specs/08-device-control.md`); a container image of `serve` is
published to GHCR on each release (`docs/specs/06-container.md`).
Supported device: the Stream AC 5000, over local Modbus TCP, never the cloud.
The reference implementation for structure and conventions is
`../solis-inverter-manager` (`gsdevme/solis-inverter-manager`); copy nothing
specific to its device.

## How work is done here

1. Brainstorm to a design in
   `docs/superpowers/specs/YYYY-MM-DD-<topic>-design.md`.
2. Plan in `docs/superpowers/plans/YYYY-MM-DD-<topic>.md`.
3. Implement test-first, one task per subagent.
4. Review before merge.

- Product specs live in `docs/specs/NN-*.md`, with
  `docs/specs/REQUIREMENTS.md` holding stable `REQ-XX-NN` IDs that are never
  renumbered; each ID line carries a one-line requirement and a `→ file`
  implementation pointer, the shape `/spec-reconcile` parses. Update both in
  the same change as the behaviour.
- `/spec-reconcile` (read-only) reports drift between `REQ-*` IDs and code.
- Skill `go-1.27`: load before writing or reviewing Go, for current-toolchain
  idioms (iterators, `slices`, `maps`, `slog`, `synctest`, `t.Context`).
- Skill `effective-go`: load when shaping packages, interfaces, constructors,
  error wrapping and tests.
- Skill `home-assistant-mqtt-discovery`: load before touching MQTT topics,
  discovery payloads, the device block, availability or entity classes.
- Agent `go-http-pattern-planner`: run it to plan HTTP server code in
  `internal/server` and `cmd` before implementing; it is read-only.

## Commands

```sh
make build
make vet
make test
make test-e2e
make test-mqtt  # real-broker tests; needs MQTT_TEST_BROKER_URL on loopback
make lint
make fmt-check  # fails and lists files if gofmt -l . prints anything
make image      # local container image, tagged ecoflow-stream-manager:$(VERSION)
```

## Run modes

`MODE=mock|live`. `.env.dist` ships `MODE=mock`: everything, tests included,
runs with no hardware and no network, and anything new needs a mock path.
`MODE=live` talks to the real device and also needs the `--live` flag on the
same command (either one alone is refused); only the owner runs it.

## Conventions

- Stdlib first.
- Log with `log/slog`, with secrets redacted.
- `cmd/main.go` stays thin; logic lives in `internal/*`.
- Tests use stdlib `testing` with hand-written fakes and `testing/synctest`
  for time; no testify.
- Doc blocks on files, types and functions over inline comments.
- Conventional Commits, one atomic commit per change.

## Guardrails

- Never log credentials.
- Do not read or commit `.env`. `.claude/settings.json` also denies reading
  `.env` and `.env.*`, except `.env.dist`, which lists the variables.
- `.dockerignore` is an allowlist that keeps the Docker build context to
  `go.mod`, `go.sum`, `cmd/` and `internal/` and excludes `.env` and `.env.*`
  everywhere; never weaken it, and never pass `.env` to `docker build` or
  `docker run`.
- Any write to the real device is run by the owner, never by an agent: prepare
  the command or script, then hand the owner a line to run with the `!` prefix
  in the Claude Code prompt.
- Read before write: the daemon's control code and any command prepared for
  the owner read the register first and skip the write if it already matches.
- No cloud: no EcoFlow cloud API, account or cloud MQTT, for reads or control,
  and no dependency that needs one.
- The settings cannot fully enforce the device-write, live-mode or `.env`
  rules: the Read deny covers the file tools and simple shell reads only;
  `make`, `go run`, `go test` and `docker compose` run project code that can
  reach the device or open `.env`; and flags such as `-exec`, `-toolexec` and
  `--eval` run arbitrary programs. An allowlisted command is not permission to
  break the rules: run nothing with `MODE=live`, and add no Makefile target or
  test that reads `.env` or writes to the device.
- The real-broker tests run only against a throwaway broker on loopback (they
  refuse any other host); never point `MQTT_TEST_BROKER_URL` at a real broker,
  and never put broker credentials in a tracked file.
- `git commit`, `git push` and `gh pr create|merge` are allowed without a
  prompt when run from the repo root. `go get` and `go install` always prompt
  by design; do not work around the prompt. The one exception is `make lint`,
  which installs the pinned golangci-lint into `bin/` on first use.
- A hook runs `gofmt -w` on every `.go` file after an edit (it needs `jq` and
  `gofmt` on `PATH`; if either is missing it does nothing). Run `git` from the
  repo root without `-C`: the git allow rules match only that form,
  and commit and push with `-C` still prompt.
- New dependencies need a stated reason.

## Device access

- Modbus TCP on the LAN, port 502 by default, enabled in the EcoFlow app under
  Third-party control with "View and control" access. Never the EcoFlow cloud.
- The device address lives in `.env`, never in a tracked file.
- The register map is documented in `internal/stream/table.go` and
  `docs/specs/01-register-map.md` (94 registers from EcoFlow's documentation).
  Each register carries a status; no register is trusted until the owner's
  capture from the real device has confirmed it. A write-only register
  (`heartbeat`) cannot be confirmed by a capture; it is relied on only on the
  evidence of the owner's control probe, recorded in
  `docs/specs/01-register-map.md`.
