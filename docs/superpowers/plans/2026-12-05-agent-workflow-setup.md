# Agent Workflow Setup Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give the empty `ecoflow-stream-manager` repo a project-level agent configuration (`CLAUDE.md`, `.claude/`, `.gitignore`) so later work runs through the superpowers flow.

**Architecture:** Config and docs only. Skills, the command and the agent are copied from the sibling repo and stripped of inverter specifics; `settings.json`, `.gitignore` and `CLAUDE.md` are written fresh. Tasks 1 to 3 touch disjoint files and can run in parallel; Task 4 verifies and makes the single commit.

**Tech Stack:** Claude Code project settings (JSON), Markdown skills/commands/agents, `jq`, `gofmt` (Go 1.27.1 is installed).

**Spec:** `docs/superpowers/specs/2026-12-05-agent-workflow-setup-design.md`

## Global Constraints

- Repo root: `/Users/gavin/GolandProjects/ecoflow-stream-manager`. Sibling (read-only source): `/Users/gavin/GolandProjects/solis-inverter-manager`. Never modify the sibling.
- Use absolute paths in Bash; do not `cd`.
- Branch is `master`. Do not create a branch, do not push.
- **Tasks 1 to 3 do not commit.** The spec requires one commit, made in Task 4.
- No Go code, `go.mod`, Makefile, CI, Dockerfile or compose file is created.
- No file in this repo may mention Solis register details: the strings `Modbus`, `register`, `INVERTER_SERIAL`, `Solarman`, `amps` must not appear under `.claude/`. The word `solis` may appear only in `CLAUDE.md` and `docs/`, as the name of the reference repo.
- No hand-maintained status in `CLAUDE.md`: no release numbers, no "in progress"/"complete" notes, no per-package inventory.
- Markdown prose wraps at about 80 columns; doc blocks over inline comments in any example code.

## Review Focus

1. **Hook on a `.go` file that does not parse** (mid-edit syntax error): the edit must not be blocked; the hook exits 0. Pinned in Task 1 Step 5.
2. **Hook on a path containing spaces**: the file is still formatted. Pinned in Task 1 Step 5.
3. **Hook on a non-Go file, or on input with no `file_path`**: nothing happens, exit 0. Pinned in Task 1 Step 5.
4. **`.env.dist` must stay readable while `.env` is denied**: a deny rule that globs `.env.*` would block it, and deny beats allow. Pinned in Task 1 Step 3.
5. **Leftover sibling specifics in copied files**, including in different case or inside code blocks. Pinned in Task 2 Step 5 with a case-insensitive grep.

---

### Task 1: `.gitignore` and `.claude/settings.json`

**Files:**
- Create: `.gitignore`
- Create: `.claude/settings.json`

**Interfaces:**
- Produces: the permission and hook behaviour that `CLAUDE.md` (Task 3) describes in its Guardrails section: `.env` unreadable by agents; commit, push, `go install` and `go get` still prompt.

- [ ] **Step 1: Write `.gitignore`** with exactly these entries, grouped under `# Go`, `# Env`, `# Editor/OS`, `# Agent scratch` comment headings:

```gitignore
/bin/
/dist/
*.out
*.test
coverage.out
.env
.DS_Store
.idea/
*.swp
.claude/settings.local.json
.claude/worktrees/
.claude/scheduled_tasks.lock
.superpowers/
```

- [ ] **Step 2: Verify the ignore rules**

Run: `git -C /Users/gavin/GolandProjects/ecoflow-stream-manager check-ignore -v .env .claude/worktrees/x .superpowers/sdd/progress.md bin/app`
Expected: four lines, one per path.

Run: `git -C /Users/gavin/GolandProjects/ecoflow-stream-manager check-ignore .env.dist .claude/settings.json docs/superpowers/plans/x.md; echo "exit=$?"`
Expected: no paths printed, `exit=1`.

- [ ] **Step 3: Write `.claude/settings.json`** with this content:

```json
{
  "$schema": "https://json.schemastore.org/claude-code-settings.json",
  "permissions": {
    "allow": [
      "Bash(make *)",
      "Bash(go build *)",
      "Bash(go test *)",
      "Bash(go vet *)",
      "Bash(go run *)",
      "Bash(go list *)",
      "Bash(go mod *)",
      "Bash(go doc *)",
      "Bash(go env *)",
      "Bash(go version)",
      "Bash(gofmt *)",
      "Bash(git status *)",
      "Bash(git diff *)",
      "Bash(git log *)",
      "Bash(git show *)",
      "Bash(git branch *)",
      "Bash(git rev-parse *)",
      "Bash(git fetch *)",
      "Bash(gh pr view *)",
      "Bash(gh pr list *)",
      "Bash(gh pr diff *)",
      "Bash(gh pr checks *)",
      "Bash(gh issue view *)",
      "Bash(gh issue list *)",
      "Bash(gh run view *)",
      "Bash(gh run list *)",
      "Bash(docker compose up *)",
      "Bash(docker compose down *)",
      "Bash(docker compose ps *)",
      "Bash(docker compose logs *)",
      "Bash(docker compose build *)"
    ],
    "deny": [
      "Read(./.env)",
      "Read(./.env.local)",
      "Read(./.env.*.local)"
    ]
  },
  "hooks": {
    "PostToolUse": [
      {
        "matcher": "Edit|Write",
        "hooks": [
          {
            "type": "command",
            "command": "f=$(jq -r '.tool_input.file_path // empty' 2>/dev/null); case \"$f\" in *.go) gofmt -w \"$f\" 2>/dev/null ;; esac; exit 0"
          }
        ]
      }
    ]
  }
}
```

The deny list names `.env` variants explicitly instead of globbing `.env.*`, so `.env.dist` stays readable. `git commit`, `git push`, `gh pr create`, `gh pr merge`, `go install` and `go get` are deliberately absent from `allow`.

Before saving, check the rule and hook syntax against current Claude Code settings documentation (permission rule format for `Bash(...)` and `Read(...)`, the `PostToolUse` hook shape, and that hook input arrives as JSON on stdin with `tool_input.file_path`). If the documented syntax differs, follow the documentation, keep the same set of commands, and say what changed in your report.

- [ ] **Step 4: Verify the file parses and the sensitive commands are absent**

Run: `jq -e '.permissions.allow | length' /Users/gavin/GolandProjects/ecoflow-stream-manager/.claude/settings.json`
Expected: `31`

Run: `jq -r '.permissions.allow[]' /Users/gavin/GolandProjects/ecoflow-stream-manager/.claude/settings.json | grep -E 'commit|push|pr (create|merge)|go (install|get)'; echo "exit=$?"`
Expected: no rules printed, `exit=1`.

- [ ] **Step 5: Verify the hook command against four inputs.** Work in the session scratchpad, not the repo. Extract the command with
`jq -r '.hooks.PostToolUse[0].hooks[0].command' <settings.json>` into a variable `HOOK`, and run each case as `printf '%s' "$JSON" | sh -c "$HOOK"; echo "exit=$?"`.

| Case | Setup | Input JSON | Expected |
|------|-------|-----------|----------|
| formats Go | `"<scratch>/a.go"` containing `package a\nfunc  F( ){  }\n` | `{"tool_input":{"file_path":"<scratch>/a.go"}}` | `exit=0`; `gofmt -l <scratch>/a.go` prints nothing |
| path with spaces | same content at `"<scratch>/my dir/b.go"` | path to that file | `exit=0`; `gofmt -l` on it prints nothing |
| unparseable Go | `"<scratch>/c.go"` containing `package c\nfunc {` | path to that file | `exit=0`; file content unchanged |
| not Go / no path | `"<scratch>/d.md"` containing `x  y`; then `{}` | path to `d.md`; then `{}` | `exit=0` both times; `d.md` unchanged |

Delete the scratch files afterwards.

---

### Task 2: Carry over skills, command and agent from the sibling

**Files:**
- Create: `.claude/skills/go-1.27/SKILL.md`
- Create: `.claude/skills/effective-go/SKILL.md`
- Create: `.claude/skills/home-assistant-mqtt-discovery/SKILL.md`
- Create: `.claude/commands/spec-reconcile.md`
- Create: `.claude/agents/go-http-pattern-planner.md`

Source for each is the same relative path under `/Users/gavin/GolandProjects/solis-inverter-manager/`.

**Interfaces:**
- Produces: skill names `go-1.27`, `effective-go`, `home-assistant-mqtt-discovery`; command `/spec-reconcile`; agent `go-http-pattern-planner`. Task 3 refers to them by these exact names.

- [ ] **Step 1: Copy the five files** to the same relative paths in this repo, keeping each file's frontmatter `name` and `description` unchanged.

- [ ] **Step 2: Trim `go-1.27/SKILL.md` and `effective-go/SKILL.md`.**
  - Delete the repo-specific register-decode section from `go-1.27` whole.
  - Delete or generalise every example that uses inverter concepts (register addresses, amps clamping, the `INVERTER_SERIAL` redaction note). Where an example illustrates a general Go idiom, keep the idiom and swap in a neutral domain: a battery state-of-charge percentage or an MQTT topic string. The secret-redaction guidance becomes "config redacts secrets; never log credentials" with no variable names.
  - Leave all general Go guidance as written, including: stdlib tests with no testify, `testing/synctest` with an injected clock, interfaces defined where consumed, `%w` wrapping.

- [ ] **Step 3: Adapt `home-assistant-mqtt-discovery/SKILL.md`.** Keep the structure. Replace device names, identifiers and topic prefixes in examples with `ecoflow-stream-manager` equivalents (manufacturer `EcoFlow`, model `STREAM AC`, topic prefix `ecoflow-stream`). Do not invent entity lists for the device; examples stay illustrative (battery level, power in watts, energy in kWh).

- [ ] **Step 4: Adapt the command and the agent.**
  - `spec-reconcile.md`: change only repo-name mentions, if any. The `docs/specs` + `REQUIREMENTS.md` + `REQ-*` convention is kept as is.
  - `go-http-pattern-planner.md`: keep `model: inherit` and the tools line. Rewrite the "Scope for THIS repo" section to say: scope is `internal/server` and `cmd`; these packages do not exist yet and will follow the sibling's layout (thin `cmd/main.go`, cobra `serve`, health endpoints `/healthz` and `/readyz`); when they are absent, the agent plans the initial structure instead of reviewing.

- [ ] **Step 5: Verify nothing sibling-specific is left**

Run: `grep -rinE 'solis|modbus|register|inverter|solarman|amps|rhi-' /Users/gavin/GolandProjects/ecoflow-stream-manager/.claude; echo "exit=$?"`
Expected: no lines printed, `exit=1`. (If `register` appears in a legitimately general sense, for example "register a handler", reword it so the check stays strict.)

- [ ] **Step 6: Verify frontmatter survived**

Run: `head -5 /Users/gavin/GolandProjects/ecoflow-stream-manager/.claude/skills/*/SKILL.md /Users/gavin/GolandProjects/ecoflow-stream-manager/.claude/commands/spec-reconcile.md /Users/gavin/GolandProjects/ecoflow-stream-manager/.claude/agents/go-http-pattern-planner.md`
Expected: each file opens with `---` and has a `description:` line; the three skills and the agent also have `name:` matching the Interfaces block.

---

### Task 3: `CLAUDE.md`

**Files:**
- Create: `CLAUDE.md`

**Interfaces:**
- Consumes: names from Task 2 (`go-1.27`, `effective-go`, `home-assistant-mqtt-discovery`, `/spec-reconcile`, `go-http-pattern-planner`); permission behaviour from Task 1.

- [ ] **Step 1: Write `CLAUDE.md`** at the repo root, at most 90 lines, with exactly these `##` sections in this order. The content of each is fixed by the spec's "`CLAUDE.md`" subsection; the points below add what the spec leaves open.

1. `## What this is`: one paragraph. Go 1.27 daemon bridging an EcoFlow STREAM system to MQTT with Home Assistant autodiscovery; supported device is the Stream AC 5000; `../solis-inverter-manager` (`gsdevme/solis-inverter-manager`) is the reference implementation for structure and conventions.
2. `## How work is done here`: numbered list. (1) brainstorm to a design in `docs/superpowers/specs/YYYY-MM-DD-<topic>-design.md`; (2) plan in `docs/superpowers/plans/YYYY-MM-DD-<topic>.md`; (3) implement test-first, one task per subagent; (4) review before merge. Then one line each on: product specs live in `docs/specs/NN-*.md` with `docs/specs/REQUIREMENTS.md` holding stable, never-renumbered `REQ-XX-NN` IDs updated in the same change as the behaviour; `/spec-reconcile` reports drift; the three skills and the planner agent by name with when to use each.
3. `## Commands`: a `sh` block listing `make build`, `make vet`, `make test`, `make test-e2e`, `make lint`, `gofmt -l .  # must print nothing`. Above it, one sentence: these targets are the contract the scaffolding work must deliver; until a Makefile exists they will fail.
4. `## Run modes`: `MODE=mock|live`; `.env.dist` ships `MODE=mock`; everything, tests included, runs with no hardware and no network.
5. `## Conventions`: the spec's list as bullets.
6. `## Guardrails`: the spec's list as bullets, plus: agents cannot read `.env` (denied in `.claude/settings.json`); `git commit`, `git push`, `go get` and `go install` prompt for approval by design; new dependencies need a stated reason.
7. `## Device access`: the daemon talks to the Stream AC 5000 over Modbus TCP on the LAN (default port 502, enabled in the EcoFlow app under Third-party control with "View and control" access) and never uses the EcoFlow cloud, for reads or control. The device address lives in `.env`. The register map is not yet known: the first product design establishes it from EcoFlow's documentation and captures from the real device, and no register is trusted until confirmed against the device.

- [ ] **Step 2: Verify structure and the no-status rule**

Run: `grep -c '^## ' /Users/gavin/GolandProjects/ecoflow-stream-manager/CLAUDE.md`
Expected: `7`

Run: `wc -l < /Users/gavin/GolandProjects/ecoflow-stream-manager/CLAUDE.md`
Expected: 90 or fewer.

Run: `grep -niE 'v[0-9]+\.[0-9]+\.[0-9]+|in progress|current status|latest release' /Users/gavin/GolandProjects/ecoflow-stream-manager/CLAUDE.md; echo "exit=$?"`
Expected: no lines printed, `exit=1`.

- [ ] **Step 3: Verify every name it cites exists** (run after Task 2 has finished)

Run: `for n in go-1.27 effective-go home-assistant-mqtt-discovery spec-reconcile go-http-pattern-planner; do grep -q -- "$n" /Users/gavin/GolandProjects/ecoflow-stream-manager/CLAUDE.md && echo "ok $n" || echo "MISSING $n"; done`
Expected: five `ok` lines.

---

### Task 4: Whole-change verification and the single commit

**Files:**
- No new files. Commits everything from Tasks 1 to 3 plus the spec and this plan.

**Interfaces:**
- Consumes: all files from Tasks 1 to 3.

- [ ] **Step 1: Confirm the file set**

Run: `git -C /Users/gavin/GolandProjects/ecoflow-stream-manager status --short --untracked-files=all`
Expected: exactly these ten untracked paths and nothing else:

```
.claude/agents/go-http-pattern-planner.md
.claude/commands/spec-reconcile.md
.claude/settings.json
.claude/skills/effective-go/SKILL.md
.claude/skills/go-1.27/SKILL.md
.claude/skills/home-assistant-mqtt-discovery/SKILL.md
.gitignore
CLAUDE.md
docs/superpowers/plans/2026-12-05-agent-workflow-setup.md
docs/superpowers/specs/2026-12-05-agent-workflow-setup-design.md
```

- [ ] **Step 2: Re-run the cross-task checks**: Task 1 Step 4, Task 2 Step 5, Task 3 Steps 2 and 3. All must give their expected output.

- [ ] **Step 3: Confirm the sibling is untouched**

Run: `git -C /Users/gavin/GolandProjects/solis-inverter-manager status --short`
Expected: same output as before the work started (record it at the start of Task 2 if executing in one session).

- [ ] **Step 4: Commit** (this prompts for approval by design)

```bash
git -C /Users/gavin/GolandProjects/ecoflow-stream-manager add .gitignore CLAUDE.md .claude docs/superpowers
git -C /Users/gavin/GolandProjects/ecoflow-stream-manager commit -m "build: add agent workflow configuration" -m "Add project-level Claude Code configuration for the superpowers flow: CLAUDE.md, a permission allowlist with a gofmt hook, Go and Home Assistant discovery skills, the spec-reconcile command and the HTTP pattern planner agent, carried over from solis-inverter-manager with device specifics removed. Design and plan are under docs/superpowers/."
```

Append the attribution trailer the session specifies. Do not push.

- [ ] **Step 5: Verify**

Run: `git -C /Users/gavin/GolandProjects/ecoflow-stream-manager log --oneline; git -C /Users/gavin/GolandProjects/ecoflow-stream-manager status --short`
Expected: one commit, `build: add agent workflow configuration`; clean status.

- [ ] **Step 6: Tell the owner what only a fresh session can prove**: that `/spec-reconcile`, the three skills and the `go-http-pattern-planner` agent are listed, and that editing a `.go` file triggers the hook. Settings and skills are loaded at session start, so this cannot be checked from the session that created them.

---

## Amendments during execution

The task text above is the plan as approved. Review during execution changed
the following; where the task text differs, the committed files are
authoritative, and the spec has been updated to describe them.

- **Transport decided.** The owner settled the device transport while the
  plan was running: Modbus TCP on the LAN, never the EcoFlow cloud. The spec
  gained a Constraints section and Task 3 item 7 was rewritten to match.
- **Task 1 permission rules tightened.** The `settings.json` block in Task 1
  Step 3 is superseded:
  - deny is `Read(.env)`, `Read(.env.*)`, `Read(!.env.dist)`, `Read(/.env)`.
    The explicit list in Step 3 left files such as `.env.production`
    readable; the documented `!` negation keeps `.env.dist` readable.
  - `git fetch` and `git branch` are allowed only in exact read-only forms.
    `git fetch *` let `--upload-pack` run arbitrary commands.
  - `go run` is allowed for local packages only (`go run ./*`), `go mod` for
    `tidy`, `download`, `verify`, `graph` and `why`, `go env` for reads.
  - an `ask` list makes `git commit`, `git push`, `gh pr create`,
    `gh pr merge`, `go install` and `go get` always prompt.
  - the `ask` list also covers the `git -C <dir> commit|push` form, `go`
    flags that run a named program (`-exec`, `-toolexec`, `-vettool`),
    `make --eval`, and `git diff|log|show --output`.
  - the allow list has 41 rules, not 31.
- **`.gitignore`** also ignores `.env.*`, with `!.env.dist`.
- **Task 2.** `spec-reconcile.md` no longer lists requirement prefixes; they
  are defined in `REQUIREMENTS.md`. The Home Assistant skill's energy
  `state_class` guidance was corrected against Home Assistant's sensor
  documentation (a daily counter that resets is `total_increasing`; a
  lifetime counter is `total` without `last_reset`).
- **Task 3.** The `CLAUDE.md` line cap was raised from 90 to 100.
  `CLAUDE.md` states that the device-write, live-mode and `.env`
  rules are conventions the permission settings cannot fully enforce,
  because `make`, `go run`, `go test` and `docker compose` run project code.
