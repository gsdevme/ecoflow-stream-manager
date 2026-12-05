# Agent workflow setup — design

Date: 2026-12-05
Size: small change (config and docs only, no Go code)

## Intent

`ecoflow-stream-manager` will be a Go 1.27 daemon that bridges an EcoFlow
STREAM system (target device: the owner's Stream AC 5000) to MQTT with Home
Assistant autodiscovery, the same shape as the sibling
`solis-inverter-manager`. The repo is empty. Before any product code exists,
it needs project-level agent configuration so that all later work runs
through the superpowers flow (design, plan, subagent-driven implementation,
review) with the same conventions as the sibling and without its gaps.

## Goals

- An agent opening this repo cold knows what it is, how work is done here,
  and which Go conventions apply.
- Routine Go commands run without permission prompts.
- Designs and plans produced by the superpowers flow are kept in the repo.
- The skills, command and agent that already work in the sibling are
  available here.

## Non-goals

- `go.mod`, Makefile, CI, Dockerfile, compose, package layout or any Go code.
  Those are the first piece of work run through this setup.
- The device's Modbus register map, polling design and control surface. The
  transport itself is decided (see Constraints); everything built on it
  belongs to the first product design.
- Changing user-level config (`~/.claude/`, `agent-dotfiles`).

## Constraints

- The daemon talks to the device over **Modbus TCP on the local network**
  (the device's "Third-party control" feature, default port 502, with "View
  and control" access). It never uses the EcoFlow cloud, for reads or for
  control. Decided by the owner on 2026-12-05.
- The device's address is deployment config (`.env`), never committed.

## Anti-goals

- Hand-maintained status in `CLAUDE.md` (release numbers, "in progress"
  notes). The sibling's drifted; status lives in git, issues and plans.
- Sibling-specific content left in copied files (Modbus registers, amps
  clamps, `INVERTER_SERIAL`).
- An allowlist that lets an agent write to the real device or push.

## Approaches

1. **Straight mirror** of the sibling's `.claude/` and `CLAUDE.md`. Fastest,
   but inherits: no `settings.json`, plans kept outside the repo, stale
   status text, unignored worktrees.
2. **Mirror plus fix the gaps** — chosen by the owner. Same carried-over
   content, plus the fixes listed under Design.
3. **Lean start**: `CLAUDE.md` and `settings.json` only, skills added on
   demand. Less to maintain, but discards skills that already work.

## Design

Files created, all on `master` (matching the sibling's default branch):

| Path | Content |
|------|---------|
| `CLAUDE.md` | Sections: What this is · How work is done here · Commands · Run modes · Conventions · Guardrails · Device access |
| `.claude/settings.json` | Permission allowlist, deny rules, gofmt hook |
| `.claude/skills/go-1.27/SKILL.md` | From sibling, Solis specifics removed |
| `.claude/skills/effective-go/SKILL.md` | From sibling, Solis specifics removed |
| `.claude/skills/home-assistant-mqtt-discovery/SKILL.md` | From sibling, near verbatim |
| `.claude/commands/spec-reconcile.md` | From sibling; requirement prefixes left to `REQUIREMENTS.md` |
| `.claude/agents/go-http-pattern-planner.md` | From sibling, scope section rewritten for this repo |
| `.gitignore` | Go, env and agent-scratch entries |
| `docs/superpowers/specs/`, `docs/superpowers/plans/` | In-repo home for designs and plans |

### `CLAUDE.md`

- **What this is**: one paragraph; names the Stream AC 5000 as the supported
  device and the sibling as the reference implementation.
- **How work is done here**: brainstorm to a design in
  `docs/superpowers/specs/`, plan in `docs/superpowers/plans/`, implement
  test-first via subagents, review before merge. Specs carry stable `REQ-*`
  IDs, updated in the same change as the behaviour (sibling convention).
- **Commands**: the intended `make build / vet / test / test-e2e / lint`
  surface plus `gofmt -l .`, marked as the contract the scaffolding work must
  deliver.
- **Run modes**: `MODE=mock|live`, mock by default so everything runs with no
  hardware.
- **Conventions**: stdlib-first; `log/slog` with secret redaction; thin
  `cmd/main.go` over `internal/*`; stdlib tests with hand-written fakes and
  `testing/synctest`, no testify; doc blocks over inline comments;
  Conventional Commits, one atomic commit per change.
- **Guardrails**: never log credentials; `.env` is never read or committed;
  any write to the real device is run by the owner via `!`, never by an
  agent; read before write (read the current value and skip the write when
  it already matches); no cloud, ever.
- **Device access**: Modbus TCP on the LAN, port 502 by default, enabled in
  the EcoFlow app under Third-party control; never the EcoFlow cloud. The
  register map is not yet known and is established by the first product
  design from EcoFlow's documentation and captures from the real device; no
  register is trusted until confirmed against the device.

### `.claude/settings.json`

- **Allow**: `make *`, `go build|test|vet|list|doc *`, `go version`,
  `go run ./*` (local packages only, so no remote `pkg@version`),
  `go mod tidy|download|verify|graph|why`, `go env` for reading only (no
  `-w`), `gofmt`, read-only `git` (`status`, `diff`, `log`, `show`,
  `rev-parse`; `branch` only as bare, `--show-current` and `-a`; `fetch` only
  as bare, `origin`, `origin main`, `origin master`), read-only `gh`
  (`pr view|list|diff|checks`, `issue view|list`, `run view|list`),
  `docker compose` (`up`, `down`, `ps`, `logs`, `build`).
- **Deny**: reading `.env` and `.env.*` (except `.env.dist`).
- **Ask** (always prompted, including when nested in another command):
  `git commit` and `git push` (also in the `git -C <dir>` form),
  `gh pr create|merge`, `go install`, `go get`; `go` flags that run a named
  program (`-exec`, `-toolexec`, `-vettool`); `make --eval`; and
  `git diff|log|show --output`, which writes a file.
- **Known limit**: `make`, `go run`, `go test` and `docker compose` execute
  project code, so the allowlist cannot itself stop that code from reaching
  the device or reading `.env`. Those guardrails are conventions stated in
  `CLAUDE.md`; the allowlist only keeps the obvious routes behind a prompt.
- **Hook**: after `Edit`/`Write` on a `*.go` file, run `gofmt -w` on that
  file.

### `.gitignore`

`.env`, `.env.*` (except `.env.dist`), `/bin/`, `/dist/`, `*.out`, `*.test`, `coverage.out`, `.DS_Store`,
`.idea/`, `*.swp`, `.claude/settings.local.json`, `.claude/worktrees/`,
`.claude/scheduled_tasks.lock`, `.superpowers/`.

## Left to the builder

- Exact wording of `CLAUDE.md` and the trimmed skills.
- Exact permission rule syntax and the hook command, checked against current
  Claude Code settings documentation.
- Whether `go-http-pattern-planner` keeps `model: inherit`.

## Done when

- `.claude/settings.json` parses as JSON and the gofmt hook reformats a
  deliberately mis-indented scratch `.go` file.
- No copied file mentions Solis, Modbus, registers or `INVERTER_SERIAL`.
- A fresh session lists the three skills, the command and the agent.
- The work lands as one commit: `build: add agent workflow configuration`.
