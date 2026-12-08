# Container Image Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A published, non-root container image of `serve` on `ghcr.io/gsdevme/ecoflow-stream-manager`, pushed only when release-please cuts a release, with the build's version visible through `--version`, the start-up log lines and the status page.

**Architecture:** A new `internal/buildinfo` package holds `Version`, stamped by the linker. `internal/cmd` exposes it through cobra's `--version` and the `serve starting` / `capture starting` logs, and hands it to `internal/server` through `server.Options.Version`. A two-stage `Dockerfile` (`golang:1.27` → `gcr.io/distroless/static:nonroot`) builds the image; `ci.yml` builds it on every pull request without pushing, and `release.yml` pushes it multi-arch for the tag release-please created, or for a tag given to a manual dispatch.

**Tech Stack:** Go 1.27 stdlib, existing `cobra`; Docker Buildx; GitHub Actions (`docker/setup-qemu-action`, `docker/setup-buildx-action`, `docker/login-action`, `docker/build-push-action`). No new Go dependency.

**Spec:** `docs/superpowers/specs/2026-12-08-container-image-design.md` — the authority. Read it before any task; where this plan and the spec disagree, the spec wins and the implementer reports the conflict.

## As built

This document records the plan as written before implementation and review.
What shipped departs from it in the points below; where this text and the
repository disagree, the files in the repository (`Dockerfile`,
`.dockerignore`, `Makefile`, `internal/buildinfo`, `.github/workflows/`) and
`docs/specs/06-container.md` and `docs/specs/REQUIREMENTS.md` are
authoritative.

- **`.dockerignore` is an allowlist**: it ignores everything, re-includes
  only `go.mod`, `go.sum`, `cmd/` and `internal/`, and excludes `**/.env` and
  `**/.env.*` last. The original denylist would have let unlisted files such
  as editor state into the context.
- **The tag check is a whole-string bash match**,
  `[[ $TAG =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]`, not `grep -Eqx`, which matches
  line by line and so accepts a multi-line value containing one valid line.
- **The image is cross-compiled, with no QEMU**: the build stage runs on
  `$BUILDPLATFORM` and compiles for `$TARGETOS`/`$TARGETARCH` (set by
  BuildKit), the runtime stage has no `RUN`, `docker/setup-qemu-action` is
  gone, and the pull-request `image` job builds both `linux/amd64` and
  `linux/arm64`.
- **`latest` follows the newest release for every trigger**: the release
  `image` job asks the GitHub API for the newest release and pushes
  `:latest` if and only if the tag being built is it (failing if the API
  cannot answer). A `tag` dispatch for the newest release therefore moves
  `latest`; a rebuild or re-run of an older tag never does. There is no
  `PUSH_LATEST`.
- **An empty stamped version reads `dev`**: `internal/buildinfo` normalises
  `Version` in an `init` (`orDev`), so `-X …Version=` cannot yield an empty
  version; the tautological `TestVersionDefaultsToDev` became a table test
  of `orDev`.
- **`make` takes `VERSION` from its command line only**
  (`ifneq ($(origin VERSION),command line)`), so an environment `VERSION` is
  ignored, and the `-X` value is quoted so a space cannot split the flag.
- **The image user is numeric**, `USER 65532:65532`, so Kubernetes
  `runAsNonRoot` can verify it from the image alone.
- **Both base images are pinned by multi-platform index digest** (tag kept
  for readability), refreshed by hand with
  `docker buildx imagetools inspect`, and the `# syntax=docker/dockerfile:1`
  line is removed.
- **Pull requests do not write the build cache**: the PR `image` job keeps
  `cache-from` and has no `cache-to`.

## Global Constraints

Every task's requirements include all of these.

- Never read `.env` or `.env.*` (except `.env.dist`), with any tool, and never copy, print or `cat` them. Never run anything with `MODE=live` or `--live`. No test, Makefile target, workflow or verification command reads `.env` or reaches a real device; everything runs in `MODE=mock`, sockets in tests go to loopback only.
- No device writes of any kind. No cloud.
- No deploy manifests (Kubernetes, Helm, Flux, compose for deployment) in this repo, and no real device address, hostname, serial or cluster detail in any tracked file. Examples use placeholders such as `<device-address>`.
- `cmd/main.go` stays thin and is not modified by this plan. The `cmd.Run` and `cmd.RunWith` signatures do not change.
- Stdlib first; no new dependencies (none are expected; any would need a stated reason and owner approval); `go get` and `go install` are not to be run. Log with `log/slog`. Tests use stdlib `testing`, hand-written fakes and `t.Context()`; no testify.
- Go: doc blocks on files (package comment), types and functions; lean bodies, no narrating inline comments. Load the `go-1.27` and `effective-go` skills before writing Go.
- YAML, Dockerfile, `.dockerignore` and Makefile have no doc-block construct: comment them generously (why each non-obvious key or value is set).
- GitHub Actions are pinned by full commit SHA with a `# vX.Y.Z` comment, exactly as given in this plan. Workflow-level `permissions: {}` stays; each job grants only what it needs.
- The module path is `github.com/gsdevme/ecoflow-stream-manager` (from `go.mod`, `go 1.27.0`), so the version symbol is `github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo.Version`.
- Per-task verification before commit: `make build vet test test-e2e lint fmt-check` and `go test -race ./...` all clean, plus the task's own checks.
- Run `git` from the repo root without `-C`. Commit: Conventional Commits (types `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `revert`; never `chore`; no `!`), subject ≤72 chars, one commit per task, each message ending with:

  ```
  Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
  Claude-Session: https://claude.ai/code/session_016xSfYeEG7ZgGMjHQy3kPTY
  ```

  These two trailers override any other attribution an implementer's session suggests: use them exactly as written.

## Review Focus

Failure modes the spec implies but does not spell out; each has a check in the task named.

1. `.env` reaches the Docker build context (and so the local daemon, a cache or a pushed layer) → `.dockerignore` excludes `.env` and `.env.*`; a throwaway build proves it (Task 2, Step 4).
2. The image can reach the real device without both live keys → no `ENV MODE` in the `Dockerfile`; a bare `docker run` is ready in mock mode (Task 2, Step 5).
3. A manual dispatch builds `master` instead of the tag, or moves `latest` backwards → the release image job checks out `refs/tags/<tag>` and pushes `latest` only on a release-please release (Task 3).
4. An unvalidated `tag` input reaches a shell → the input reaches `run:` only through an environment variable and is checked against `^v[0-9]+\.[0-9]+\.[0-9]+$` before checkout (Task 3).
5. A token with more than it needs → `packages: write` only on the release `image` job; the PR `image` job has `contents: read` only; checkout never persists credentials (Task 3).
6. The version is hard-wired somewhere other than `internal/buildinfo` → one variable, one `-X` path, used by `make build`, the `Dockerfile` and nothing else (Tasks 1 and 2).

---

## Pre-flight (controller, before Task 1)

- `git rev-parse --abbrev-ref HEAD` prints `feat/container-image`; `git status --porcelain` is empty (the design and this plan are already committed); `git fetch origin master` and `git log --oneline origin/master -1` shows the commit this branch is based on (`e792a14` at the time of writing). If `master` has moved, ask the owner whether to rebase first.
- `make build vet test test-e2e lint fmt-check` and `go test -race ./...` are clean on the untouched branch, so any later failure belongs to a task.
- `grep '^go ' go.mod` prints `go 1.27.0` (the `Dockerfile` uses `golang:1.27`).
- `docker info` either works or does not; note which, so Task 2's reviewer knows whether the image was run locally. Do not start a Docker daemon (Colima or otherwise) without asking the owner.
- `actionlint --version` works (it is installed at `/opt/homebrew/bin/actionlint`); Task 3 uses it.

## File Structure

```
internal/buildinfo/buildinfo.go        Version = "dev", set by the linker                     (Task 1)
internal/buildinfo/buildinfo_test.go   default value                                           (Task 1)
internal/cmd/root.go                   root command Version → --version / -v                   (Task 1)
internal/cmd/serve.go                  version attr on "serve starting"; Options.Version       (Task 1)
internal/cmd/capture.go                version attr on "capture starting"                      (Task 1)
internal/cmd/version_test.go           --version output and both start log lines               (Task 1)
internal/server/server.go              Options.Version                                         (Task 1)
internal/server/page.go                statusView.Version                                      (Task 1)
internal/server/status.html.tmpl       Version row in the summary list                         (Task 1)
internal/server/page_test.go           TestBuildStatusViewVersion                              (Task 1)
internal/server/server_test.go         testOptions Version; TestStatusShowsVersion             (Task 1)
Makefile                               VERSION ?= dev, LDFLAGS (Task 1); image target (Task 2)
Dockerfile, .dockerignore                                                                      (Task 2)
.github/workflows/ci.yml               image job (build only, amd64)                           (Task 3)
.github/workflows/release.yml          tag input; image job (push, amd64+arm64)                (Task 3)
docs/specs/06-container.md (new), docs/specs/REQUIREMENTS.md, 00-overview.md,
05-serve.md, README.md, CLAUDE.md                                                              (Task 4)
```

## Interfaces fixed by this plan

```go
// ---- internal/buildinfo (Task 1) ----
var Version = "dev" // set with -ldflags "-X github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo.Version=<v>"

// ---- internal/server (Task 1) ----
type Options struct {
	Mode    string
	Version string // new; shown on the status page, "—" when empty
	Started time.Time
	Now     func() time.Time
}
```

Fixed strings:

- `--version` output (stdout): `ecoflow-stream-manager version <Version>\n` (cobra's default template; the root's `Use` is `ecoflow-stream-manager`).
- Log attribute key: `version`, value `buildinfo.Version`, on `serve starting` and `capture starting` only.
- Status page summary row: `<dt>Version</dt><dd>{{.Version}}</dd>`, between Mode and Uptime.
- Image name: `ghcr.io/gsdevme/ecoflow-stream-manager`; local image `ecoflow-stream-manager:$(VERSION)`.
- Build argument: `VERSION`, default `dev`; release value is the tag, such as `v0.2.0`.

## Resolved action pins

Resolved on 2026-12-08 with `gh api repos/docker/<name>/releases/latest` then `gh api repos/docker/<name>/git/ref/tags/<tag>`; every one of these tags is a lightweight tag pointing straight at the commit. `actions/checkout` reuses this repo's existing pin.

```yaml
uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
uses: docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0
uses: docker/setup-buildx-action@f87e5991a6d7451dcb8d9637bfbc97413f497069 # v4.4.1
uses: docker/login-action@8aa5831fb8d48d8f76594c7ddde61ae58019f550 # v4.8.0
uses: docker/build-push-action@c3c9e263c25d99ce0380d002d59b67737d91b0dc # v7.4.0
```

## Rulings on design ambiguities

The spec leaves these open; the plan decides them. Reviewers hold tasks to these.

1. An empty `server.Options.Version` shows `—` (the page's existing `dash` constant), so a test or caller that sets no version still renders a complete row.
2. `internal/server` never imports `internal/buildinfo`; `internal/cmd/serve.go` passes `buildinfo.Version` in `server.Options`.
3. `--version` comes from cobra (`Version` on the root command); there is no `version` subcommand. Cobra also adds `-v`; no other command uses `-v`, so that is kept.
4. `ARG VERSION=dev` sits after `go mod download` in the build stage so a new version never invalidates the module layer.
5. `make image` builds for the local platform only, with plain `docker build` (no Buildx flags), tagged `ecoflow-stream-manager:$(VERSION)`; it never pushes.
6. The PR image job passes `VERSION=pr-<number>`; nothing is pushed, so the value only proves the build argument path.
7. The release image job's tag is `needs.release-please.outputs.tag_name` when `release_created == 'true'`, else the dispatch `tag` input. `latest` is pushed only when `release_created == 'true'`. A dispatch needs the `checks` and `release-please` jobs to succeed on the dispatched ref (the job keeps `needs: release-please` with the implicit `success()`).
8. Image labels: `org.opencontainers.image.source=https://github.com/gsdevme/ecoflow-stream-manager` (links the package to the repo on GHCR) and `org.opencontainers.image.version=<tag>`.
9. Product docs and `REQUIREMENTS.md` land in Task 4, not per task; Task 4 reconciles every earlier task.

---

### Task 1: version stamping — `internal/buildinfo`, `--version`, logs and the status page

**Files:**
- Create: `internal/buildinfo/buildinfo.go`, `internal/buildinfo/buildinfo_test.go` (package `buildinfo_test`), `internal/cmd/version_test.go` (package `cmd_test`)
- Modify: `internal/cmd/root.go`, `internal/cmd/serve.go`, `internal/cmd/capture.go`, `internal/server/server.go`, `internal/server/page.go`, `internal/server/status.html.tmpl`, `internal/server/page_test.go`, `internal/server/server_test.go`, `Makefile`

**Interfaces:**
- Produces: `buildinfo.Version`; `server.Options.Version`; `statusView.Version`.
- Consumes: `newRootCommand` (`internal/cmd/root.go:59`), the `serve starting` log at `internal/cmd/serve.go:89`, the `server.Options` literal at `internal/cmd/serve.go:123`, the `capture starting` log at `internal/cmd/capture.go:95`, `statusView` (`internal/server/page.go:28`) and `buildStatusView` (`internal/server/page.go:100`), the summary `<dl>` at `internal/server/status.html.tmpl:38-43`, `testOptions` (`internal/server/server_test.go:32`), the existing test helpers `env` (`internal/cmd/capture_test.go:16`) and `serveEnv` (`internal/cmd/serve_test.go:20`).

- [ ] **Step 1: Write the failing tests**

`internal/buildinfo/buildinfo_test.go`:

```go
func TestVersionDefaultsToDev(t *testing.T) {
	if buildinfo.Version != "dev" {
		t.Errorf("Version = %q, want dev in an unstamped test build", buildinfo.Version)
	}
}
```

`internal/cmd/version_test.go` (package `cmd_test`; reuses `env` and `serveEnv` from the package's other test files). Add a small hand-written `lockedBuffer` (an `io.Writer` guarding a `bytes.Buffer` with a `sync.Mutex`, with a `String()` method) because serve's goroutines share the log writer, and a helper:

```go
// startLine returns the JSON log record whose msg is msg, failing if none.
func startLine(t *testing.T, logs, msg string) map[string]any {
	t.Helper()
	for line := range strings.Lines(logs) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %v\n%s", err, line)
		}
		if rec["msg"] == msg {
			return rec
		}
	}
	t.Fatalf("no %q record in:\n%s", msg, logs)
	return nil
}
```

Tests:

- `TestRunVersionFlag` — `cmd.Run(t.Context(), []string{"--version"}, func(string) string { return "" }, &out, &errOut)` returns nil; `out.String() == "ecoflow-stream-manager version " + buildinfo.Version + "\n"`; `errOut` is empty.
- `TestRunVersionShorthand` — the same with `[]string{"-v"}`, same output.
- `TestServeStartingLogsVersion` — `ctx, cancel := context.WithCancel(t.Context()); cancel()`; `cmd.RunWith(ctx, []string{"serve"}, env(serveEnv(map[string]string{"LOG_FORMAT": "json"})), io.Discard, &logs, cmd.Hooks{})` returns nil (serve logs `serve starting`, binds 127.0.0.1:0, then sees the cancelled context and tears down); `startLine(t, logs.String(), "serve starting")["version"] == buildinfo.Version`.
- `TestCaptureStartingLogsVersion` — `out := filepath.Join(t.TempDir(), "f.json")`; `cmd.RunWith(t.Context(), []string{"capture", "--pace", "0", "--out", out}, env(map[string]string{"MODE": "mock", "LOG_FORMAT": "json"}), io.Discard, &logs, cmd.Hooks{})` returns nil; `startLine(t, logs.String(), "capture starting")["version"] == buildinfo.Version`.

`internal/server/page_test.go` (package `server`):

- `TestBuildStatusViewVersion` — table: `{"v1.2.3", "v1.2.3"}`, `{"", "—"}`; for each, `buildStatusView(viewSnapshot(t, 5*time.Second), Options{Mode: "mock", Version: tc.in, Started: viewNow}, viewNow).Version == tc.want`.

`internal/server/server_test.go` (package `server_test`):

- `testOptions()` gains `Version: "v9.9.9"`; update its doc block ("mock mode, version v9.9.9, started an hour before t0, …").
- `TestStatusShowsVersion` — `body := statusPage(t, testSnapshot(t, nil))`; body contains `<dt>Version</dt><dd>v9.9.9</dd>`.

- [ ] **Step 2: Run** `go test ./internal/buildinfo/ ./internal/cmd/ ./internal/server/` — expected: FAIL to build (no package `internal/buildinfo`, unknown field `Version` in `server.Options`).

- [ ] **Step 3: Implement**

`internal/buildinfo/buildinfo.go`:

```go
// Package buildinfo holds facts stamped into the binary when it is linked.
// It has no logic and imports nothing, so any package may read it.
package buildinfo

// Version is the release the binary was built from, such as "v0.2.0". The
// linker sets it with
// -ldflags "-X github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo.Version=<v>",
// as make build and the Dockerfile do; an unstamped build (go run, go test,
// a plain go build) reports "dev".
var Version = "dev"
```

`internal/cmd/root.go` — in `newRootCommand` add `Version: buildinfo.Version,` to the root `cobra.Command` literal (after `Short`), import `internal/buildinfo`, and extend the function's doc block with one sentence: `--version` (or `-v`) prints `ecoflow-stream-manager version <buildinfo.Version>`.

`internal/cmd/serve.go`:
- line 89 becomes `log.InfoContext(ctx, "serve starting", "config", cfg, "version", buildinfo.Version)`;
- line 123's options become `server.Options{Mode: string(cfg.Mode), Version: buildinfo.Version, Started: time.Now()}`.

`internal/cmd/capture.go` line 95 becomes `log.InfoContext(ctx, "capture starting", "config", cfg, "version", buildinfo.Version, "pace", fl.pace, "probe_connections", fl.probeConnections)`.

`internal/server/server.go` — `Options` gains, after `Mode`:

```go
	// Version is the build's version, shown on the status page; empty shows
	// a dash.
	Version string
```

`internal/server/page.go` — `statusView` gains `Version string` after `Mode`; `buildStatusView` sets it to `opts.Version`, or `dash` when that is empty (a two-line `if` before the literal, or a small `orDash(s string) string` helper with a doc block next to `str`).

`internal/server/status.html.tmpl` — in the summary list, between the Mode and Uptime rows:

```html
<dt>Version</dt><dd>{{.Version}}</dd>
```

`Makefile`:

```make
BINARY  := ecoflow-stream-manager
BIN_DIR := bin
PKG     := ./cmd
MODULE  := github.com/gsdevme/ecoflow-stream-manager

# VERSION is stamped into internal/buildinfo.Version at link time and shown by
# --version, the start-up log and the status page. Releases pass the tag
# (make build VERSION=v0.2.0); a plain build reports dev.
VERSION ?= dev
LDFLAGS := -X $(MODULE)/internal/buildinfo.Version=$(VERSION)
```

(keep the golangci-lint lines as they are) and:

```make
## build: compile the binary into ./bin, stamped with VERSION (default dev)
build:
	go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(BINARY) $(PKG)
```

- [ ] **Step 4: Run** `go test -race ./internal/buildinfo/ ./internal/cmd/ ./internal/server/` — expected: PASS.

- [ ] **Step 5: Verify** — Global Constraints per-task verification, then:

```sh
make build VERSION=v9.9.9 && bin/ecoflow-stream-manager --version
```

Expected: `ecoflow-stream-manager version v9.9.9`. Then `make build && bin/ecoflow-stream-manager --version` prints `ecoflow-stream-manager version dev`. Check `go list -f '{{join .Imports " "}}' ./internal/server` names no `internal/buildinfo`.

- [ ] **Step 6: Commit** — `feat(cmd): stamp the build version into --version, logs and the page`

---

### Task 2: image — `Dockerfile`, `.dockerignore`, `make image`

**Files:**
- Create: `Dockerfile`, `.dockerignore`
- Modify: `Makefile`

**Interfaces:**
- Consumes: Task 1's `buildinfo.Version` symbol path and the Makefile's `VERSION` / `BINARY` variables. `cmd/main.go` already treats a missing `./.env` as no error (`loadEnv`, `cmd/main.go:38-47`) and `HTTP_ADDR` defaults to `:8080`, so no Go change is needed.
- Produces: the image contract Task 3 builds and Task 4 documents.

- [ ] **Step 1: Write `.dockerignore`** exactly:

```
# Keep the Docker build context to exactly what `go build ./cmd` needs.
#
# This is an allowlist: ignore everything, then re-include the build inputs.
# A denylist has to name every file to keep out and silently misses the ones
# nobody thought of: editor state such as .idea/, whose run configurations can
# hold the device address, and any stray file added to the tree later.
#
# A new top-level build input (a directory or file outside go.mod, go.sum,
# cmd/ and internal/) must be re-included here, or the image build fails.
*

# The module definition and its checksums.
!go.mod
!go.sum

# Every Go package `go build ./cmd` compiles, including the only go:embed
# input (internal/server/status.html.tmpl).
!cmd
!internal

# Secrets last, so they have the final word. .env holds the real device
# address and must never enter the build context, a build cache or an image
# layer; .env.* goes too (the image needs no config file). The ** patterns
# keep them out even inside the re-included directories above.
**/.env
**/.env.*
```

- [ ] **Step 2: Write `Dockerfile`** exactly:

```dockerfile
# syntax=docker/dockerfile:1

# ecoflow-stream-manager image. Two stages: build a static binary with the
# toolchain that matches go.mod (go 1.27.0), then ship that binary alone on
# distroless/static:nonroot, which has no shell, package manager or libc and
# runs as an unprivileged user.
#
# The image runs `serve` in MODE=mock by default (the code's default; there is
# deliberately no ENV MODE here). Polling the real device needs both
# MODE=live and `serve --live`, which the deployment supplies.

# --- build stage ---
FROM golang:1.27 AS build
WORKDIR /src

# Download modules in their own layer so a source edit does not re-download
# them.
COPY go.mod go.sum ./
RUN go mod download

# The version stamped into internal/buildinfo.Version; releases pass the tag
# (for example v0.2.0). Declared after the module download so a new version
# does not invalidate that layer.
ARG VERSION=dev

# Static build: CGO off so the binary needs no libc at runtime; -trimpath and
# -s -w drop local paths and debug information.
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags "-s -w -X github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo.Version=${VERSION}" \
    -o /out/ecoflow-stream-manager ./cmd

# --- runtime stage ---
FROM gcr.io/distroless/static:nonroot
WORKDIR /

COPY --from=build /out/ecoflow-stream-manager /ecoflow-stream-manager

# The status page, /healthz and /readyz (HTTP_ADDR defaults to :8080).
EXPOSE 8080

USER nonroot:nonroot
ENTRYPOINT ["/ecoflow-stream-manager"]
CMD ["serve"]
```

- [ ] **Step 3: Add `make image`** — add `image` to `.PHONY` and, after `fmt-check`:

```make
## image: build the container image for this machine's platform, tagged
## ecoflow-stream-manager:$(VERSION); it never pushes (releases publish from CI)
image:
	docker build --build-arg VERSION=$(VERSION) -t $(BINARY):$(VERSION) .
```

- [ ] **Step 4: Prove `.env` stays out of the build context** (only if `docker info` works; if it does not, do not start a daemon, skip Steps 4 and 5, and say so in the report — the PR's `image` job is then the build check). First `grep -qx '\*\*/.env' .dockerignore && grep -qx '\*\*/.env.\*' .dockerignore` must succeed. Then build a throwaway image from the same context; it lists names only and never reads a file's contents:

```sh
docker build --no-cache --progress=plain -t esm-context-check -f - . <<'EOF'
FROM busybox:1.37
COPY . /ctx
RUN ls -A /ctx && test -z "$(find /ctx -name '.env*')" && test ! -e /ctx/.git && test ! -e /ctx/bin
EOF
docker image rm esm-context-check
```

Expected: the build succeeds; the listing shows only `cmd`, `go.mod`, `go.sum` and `internal`, and no `.env`, `.env.dist`, `.git`, `bin` or `docs`.

- [ ] **Step 5: Build and run the image** (Docker only):

```sh
make image
docker image inspect --format '{{.Config.User}}' ecoflow-stream-manager:dev
docker run --rm ecoflow-stream-manager:dev --version
make image VERSION=v9.9.9 && docker run --rm ecoflow-stream-manager:v9.9.9 --version
docker run -d --rm --name esm-check -p 127.0.0.1:18080:8080 ecoflow-stream-manager:dev
curl -fsS --retry 30 --retry-delay 1 --retry-all-errors http://127.0.0.1:18080/readyz
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:18080/healthz
docker logs esm-check 2>&1 | grep 'serve starting'
docker stop esm-check
docker image rm ecoflow-stream-manager:v9.9.9
```

Expected, in order: `nonroot:nonroot`; `ecoflow-stream-manager version dev`; `ecoflow-stream-manager version v9.9.9`; a container ID; `ready`; `200`; a `serve starting` line with `mode=mock`, `device_host=REDACTED` and `version=dev`; the container stops within a few seconds (SIGTERM is handled). No environment variable is passed to `docker run`.

- [ ] **Step 6: Verify** — Global Constraints per-task verification (Go is unchanged, but run it). `git status --porcelain` shows only `Dockerfile`, `.dockerignore` and `Makefile`.

- [ ] **Step 7: Commit** — `build(docker): add the container image and make image`

---

### Task 3: workflows — build the image on pull requests, push it on release

**Files:**
- Modify: `.github/workflows/ci.yml`, `.github/workflows/release.yml`

**Interfaces:**
- Consumes: the `Dockerfile` and `.dockerignore` from Task 2; release-please's job outputs, already exposed in `release.yml` lines 46-49 as `needs.release-please.outputs.release_created` (`'true'` only on the run that cut a release) and `needs.release-please.outputs.tag_name` (for this repo's root package with release type `go`, a tag such as `v0.2.0`, as for `v0.1.0`); the pins under **Resolved action pins**.
- `checks.yml` is not changed.

- [ ] **Step 1: Replace `.github/workflows/ci.yml`** with exactly:

```yaml
name: ci

# Pull-request gate: runs the full verification suite from checks.yml and
# builds the container image without pushing it, so a broken Dockerfile or
# .dockerignore fails before merge. Nothing here publishes or releases;
# publishing lives only in release.yml.
on:
  pull_request:
    branches: [master]

# Deny everything at the workflow level; each job grants read access only.
permissions: {}

# One run per ref: a new push to a pull request cancels the run it supersedes.
concurrency:
  group: ci-${{ github.ref }}
  cancel-in-progress: true

jobs:
  checks:
    # A called workflow can use no more than the caller grants, so this is
    # the ceiling for every job in checks.yml.
    permissions:
      contents: read
    uses: ./.github/workflows/checks.yml

  # Build-only image check. Native linux/amd64 only: the binary is static
  # (CGO_ENABLED=0), so the emulated arm64 leg, built at release time, adds
  # little signal here for its cost.
  image:
    runs-on: ubuntu-latest
    # A cold single-arch build takes a few minutes; a hung step fails fast
    # instead of holding a runner for the default six hours.
    timeout-minutes: 15
    permissions:
      # Read-only access is enough to check out and build; nothing is pushed,
      # so no packages permission.
      contents: read
    steps:
      # Pinned to a full commit SHA, like every action in this repo, so a
      # re-pointed tag cannot change what runs here (this repo is public).
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          # No later step pushes, so the job token is not left in .git/config.
          persist-credentials: false
      - uses: docker/setup-buildx-action@f87e5991a6d7451dcb8d9637bfbc97413f497069 # v4.4.1
      - name: Build the image (no push)
        uses: docker/build-push-action@c3c9e263c25d99ce0380d002d59b67737d91b0dc # v7.4.0
        with:
          # The checked-out directory, so .dockerignore applies; the action's
          # default Git context would fetch the ref from GitHub instead.
          context: .
          file: Dockerfile
          push: false
          platforms: linux/amd64
          # Only proves the build-argument path; the image is thrown away.
          build-args: |
            VERSION=pr-${{ github.event.pull_request.number }}
          # GitHub Actions cache for Buildx layers, shared with the release
          # job's scope so module downloads are rarely repeated.
          cache-from: type=gha,scope=image
          cache-to: type=gha,mode=max,scope=image
```

- [ ] **Step 2: Replace `.github/workflows/release.yml`** with exactly:

```yaml
name: release

# On every push to master (a merged pull request): re-run the verification
# gate, then let release-please maintain the Release PR. Merging that PR makes
# the next run cut the tag, the GitHub Release and the CHANGELOG entry, and the
# image job then builds and pushes the container image for that tag.
#
# The image job lives in THIS workflow, gated on release-please's
# release_created output, because a tag pushed with GITHUB_TOKEN does not
# trigger other workflows.
#
# Published image: ghcr.io/gsdevme/ecoflow-stream-manager, multi-arch
# (linux/amd64, linux/arm64), tagged with the release tag (vX.Y.Z) and
# latest. The package must be public on ghcr so the cluster pulls it without
# a pull secret (a one-off setting on the package page after the first push).
# Pull requests and branch pushes never publish.
on:
  push:
    branches: [master]
  # Manual run from the Actions tab. With no input it re-runs release-please,
  # e.g. after a failed run. With `tag` it also builds and pushes the image for
  # that existing release tag: the run for the v0.1.0 release commit ended
  # `startup_failure` although its jobs, release-please included, succeeded,
  # so a run's result does not prove its image job ran; this redoes a missed
  # publish by hand.
  workflow_dispatch:
    inputs:
      tag:
        description: Existing release tag to build and push, such as v0.2.0. Leave empty to only re-run release-please.
        required: false
        type: string
        default: ""

# Deny everything at the workflow level; each job grants only what it needs.
permissions: {}

concurrency:
  group: ${{ github.workflow }}-${{ github.ref }}
  # Never interrupt a run that may be cutting a tag, a release or pushing an
  # image; a second push queues behind the first instead.
  cancel-in-progress: false

jobs:
  checks:
    # A called workflow can use no more than the caller grants, so this is
    # the ceiling for every job in checks.yml.
    permissions:
      contents: read
    uses: ./.github/workflows/checks.yml

  release-please:
    # No release PR and no tag from a commit that fails the gate.
    needs: checks
    runs-on: ubuntu-latest
    # release-please only calls the GitHub API; minutes are plenty.
    timeout-minutes: 10
    permissions:
      # Push the release branch, the tag and the GitHub Release.
      contents: write
      # Open and update the Release PR. The repository setting "Allow GitHub
      # Actions to create and approve pull requests" must also be on.
      pull-requests: write
    outputs:
      # Read by the image job: 'true' only on the run that cut a release,
      # and the tag it cut (vX.Y.Z).
      release_created: ${{ steps.release.outputs.release_created }}
      tag_name: ${{ steps.release.outputs.tag_name }}
    steps:
      # Pinned to a commit SHA like every third-party action in this repo; no
      # checkout is needed, the action reads the repository through the API.
      - id: release
        uses: googleapis/release-please-action@45996ed1f6d02564a971a2fa1b5860e934307cf7 # v5.0.0
        with:
          config-file: release-please-config.json
          manifest-file: .release-please-manifest.json
          token: ${{ secrets.GITHUB_TOKEN }}

  # Builds and pushes the image for a release. Runs only when this run cut a
  # release, or when a manual run named a tag. `needs` also means a failed
  # gate or release-please job publishes nothing, on a dispatch too.
  image:
    needs: release-please
    if: needs.release-please.outputs.release_created == 'true' || (github.event_name == 'workflow_dispatch' && inputs.tag != '')
    runs-on: ubuntu-latest
    # Two architectures, arm64 under QEMU emulation: slower than the PR build.
    timeout-minutes: 30
    permissions:
      # Check out the tagged source.
      contents: read
      # Push to ghcr.io with this workflow's GITHUB_TOKEN; granted to this
      # job alone.
      packages: write
    env:
      # The tag to build: the release this run created; otherwise the manual
      # input. If a dispatch also creates a release, the new release wins and
      # the input is ignored (dispatch again for the other tag).
      TAG: ${{ needs.release-please.outputs.release_created == 'true' && needs.release-please.outputs.tag_name || inputs.tag }}
      # latest moves only with a release-please release, never on a manual
      # rebuild, so rebuilding an old tag can never move latest backwards.
      PUSH_LATEST: ${{ needs.release-please.outputs.release_created == 'true' }}
    steps:
      # The manual input is free text: refuse anything but vX.Y.Z before it
      # reaches a checkout ref or an image tag. The whole value must be
      # exactly vX.Y.Z; a multi-line value is refused, so it cannot smuggle
      # extra lines into the multi-line tags, labels or build-args inputs. It
      # reaches the shell only as an environment variable, never interpolated
      # into the script, and is not echoed back.
      - name: Check the tag
        run: |
          if [[ ! $TAG =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
            echo "::error::the tag must look like v1.2.3"
            exit 1
          fi
      # Check out the tag, not the commit that triggered the run: on a
      # dispatch github.sha is the head of master, and on a release run this
      # still guarantees the image is exactly the tagged commit.
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          ref: refs/tags/${{ env.TAG }}
          # Pushing uses docker/login-action below, not git; keep the token
          # out of .git/config.
          persist-credentials: false
      # QEMU lets the amd64 runner build the arm64 image.
      - uses: docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0
        with:
          platforms: arm64
      - uses: docker/setup-buildx-action@f87e5991a6d7451dcb8d9637bfbc97413f497069 # v4.4.1
      - uses: docker/login-action@8aa5831fb8d48d8f76594c7ddde61ae58019f550 # v4.8.0
        with:
          registry: ghcr.io
          username: ${{ github.actor }}
          password: ${{ secrets.GITHUB_TOKEN }}
      - name: Build and push the image
        uses: docker/build-push-action@c3c9e263c25d99ce0380d002d59b67737d91b0dc # v7.4.0
        with:
          # The checked-out tag, so .dockerignore applies.
          context: .
          file: Dockerfile
          push: true
          platforms: linux/amd64,linux/arm64
          # Stamped into the binary: --version, the start-up log and the
          # status page show the release tag.
          build-args: |
            VERSION=${{ env.TAG }}
          cache-from: type=gha,scope=image
          cache-to: type=gha,mode=max,scope=image
          # source links the package to this repository on ghcr.
          labels: |
            org.opencontainers.image.source=https://github.com/gsdevme/ecoflow-stream-manager
            org.opencontainers.image.version=${{ env.TAG }}
          # An empty line (no latest on a manual rebuild) is ignored.
          tags: |
            ghcr.io/gsdevme/ecoflow-stream-manager:${{ env.TAG }}
            ${{ env.PUSH_LATEST == 'true' && 'ghcr.io/gsdevme/ecoflow-stream-manager:latest' || '' }}
```

- [ ] **Step 3: Check the workflows locally**

```sh
actionlint .github/workflows/ci.yml .github/workflows/release.yml .github/workflows/checks.yml
ruby -ryaml -e 'ARGV.each { |f| YAML.load_file(f); puts "ok #{f}" }' .github/workflows/*.yml
grep -n 'uses:' .github/workflows/*.yml
```

Expected: actionlint prints nothing and exits 0; three `ok` lines; every `uses:` line is either the local `./.github/workflows/checks.yml` or `owner/action@<40-hex SHA> # vX.Y.Z`. Then confirm by reading: `packages: write` appears once, in `release.yml`'s `image` job; `ci.yml`'s `image` job has `push: false`; no `run:` line contains `${{`.

- [ ] **Step 4: Verify** — Global Constraints per-task verification. The pull request's own `ci` run is the proof of the build job; the push job is first exercised by merging the 0.2.0 release PR after this branch merges (record that in the PR description's test plan).

- [ ] **Step 5: Commit** — `ci: build the image on pull requests and push it on release`

---

### Task 4: product docs and requirements

**Files:**
- Create: `docs/specs/06-container.md`
- Modify: `docs/specs/REQUIREMENTS.md`, `docs/specs/00-overview.md`, `docs/specs/05-serve.md`, `README.md`, `CLAUDE.md`

**Interfaces:**
- Consumes: Tasks 1–3 as built. Every `→ file` pointer must name one file that exists and implements the line; check each with `grep`. Pointers name a single file, in the existing shape `→ \`<path>\``.

- [ ] **Step 1: Write `docs/specs/06-container.md`** in the house style of `05-serve.md` (present tense, what exists, no design history; title `# 06 — Container image`). Sections:
  - **The image** — `ghcr.io/gsdevme/ecoflow-stream-manager`, built from `Dockerfile`: `golang:1.27` build stage, static `CGO_ENABLED=0` binary on `gcr.io/distroless/static:nonroot`, user `nonroot:nonroot` (UID/GID 65532), `EXPOSE 8080`, `ENTRYPOINT ["/ecoflow-stream-manager"]`, `CMD ["serve"]`; `linux/amd64` and `linux/arm64`; tags `vX.Y.Z` and `latest`; pin the version tag in a deployment, never `latest`; the package is public so no pull secret is needed.
  - **Defaults** — no `MODE` in the image, so the code default `mock` applies and a bare run polls the loopback mock; `HTTP_ADDR` `:8080`; no `.env` in the image and none needed (a missing `.env` is not an error); the root filesystem can be read-only because `serve` writes nothing.
  - **Configuration** — environment variables only, as listed in `.env.dist` and `05-serve.md`; polling the real device needs `MODE=live`, `DEVICE_HOST` and the args `["serve", "--live"]`; either key alone makes the container exit 1 (the two-key rule). `LOG_FORMAT=json` suits a cluster.
  - **Version** — `--version`, the `version` attribute on `serve starting`, and the Version row on the status page all show the release tag; a local build shows `dev`.
  - **Running it locally** —

    ```sh
    make image
    docker run --rm -p 8080:8080 ecoflow-stream-manager:dev
    ```

    then open `http://localhost:8080/`; `/readyz` answers 200 within seconds in mock mode.
  - **Deploying it (reference shape)** — manifests are not carried in this repository; the deployment lives in the owner's infrastructure repository. This snippet shows the intended shape, with placeholders only:

    ```yaml
    # Reference only: placeholders, not applied from this repository.
    apiVersion: apps/v1
    kind: Deployment
    metadata:
      name: ecoflow-stream-manager
    spec:
      replicas: 1                  # one Modbus TCP connection to the device
      strategy:
        type: Recreate             # never two pollers at once
      selector:
        matchLabels:
          app: ecoflow-stream-manager
      template:
        metadata:
          labels:
            app: ecoflow-stream-manager
        spec:
          automountServiceAccountToken: false
          securityContext:
            runAsNonRoot: true
            runAsUser: 65532
            runAsGroup: 65532
            seccompProfile:
              type: RuntimeDefault
          containers:
            - name: ecoflow-stream-manager
              image: ghcr.io/gsdevme/ecoflow-stream-manager:<vX.Y.Z>
              args: ["serve", "--live"]   # the second live key
              env:
                - name: MODE
                  value: live              # the first live key
                - name: DEVICE_HOST
                  value: <device-address>
                - name: DEVICE_PORT
                  value: "502"
                - name: LOG_FORMAT
                  value: json
              ports:
                - name: http
                  containerPort: 8080
              livenessProbe:
                httpGet: { path: /healthz, port: http }
                periodSeconds: 20
                failureThreshold: 3
              readinessProbe:
                # /readyz answers 503 while the fast tier is stale, e.g. during
                # a device stall; tolerate a minute of that before going unready.
                httpGet: { path: /readyz, port: http }
                periodSeconds: 10
                failureThreshold: 6
              securityContext:
                allowPrivilegeEscalation: false
                readOnlyRootFilesystem: true
                capabilities:
                  drop: ["ALL"]
    ```

    and a note: the status page is unauthenticated (`05-serve.md` Security), so expose it beyond the cluster only deliberately; `kubectl port-forward` is enough to look at it.
  - **Build and publish** — the PR `image` job in `ci.yml` (amd64, no push); the release `image` job in `release.yml` (gated on `release_created`, checks out the tag, amd64 + arm64, `VERSION=<tag>`, pushes `:<tag>` and `:latest`, `contents: read` and `packages: write` on that job only); the manual dispatch with `tag` (checked against `vX.Y.Z`, pushes only `:<tag>`); `.dockerignore` keeps `.env` and `.env.*` out of the build context.

- [ ] **Step 2: Update `REQUIREMENTS.md`**
  - Add `| \`DP\` | Deployment: container image, build context and image publishing |` as the last row of the prefix table.
  - Amend, IDs unchanged (wording may be tightened, the facts may not change):
    - **REQ-SC-02** `make build` compiles `./cmd` to `bin/ecoflow-stream-manager`, stamping `VERSION` (default `dev`) into `buildinfo.Version` with `-ldflags -X`. → `Makefile`
    - **REQ-SC-09** CI runs on every pull request to `master`, cancels a superseded run on the same ref, grants only `contents: read`, calls the reusable checks workflow and builds the image without pushing it (REQ-DP-04). → `.github/workflows/ci.yml`
    - **REQ-SC-14** Run bare, the root command prints its help listing `capture` and `serve`; `--version` (or `-v`) prints `ecoflow-stream-manager version <version>`; an unknown positional argument is an error; cobra prints no usage or error itself. → `internal/cmd/root.go`
    - **REQ-SC-15** keep the existing text but replace "and nothing is built or published" with "and only the `image` job (REQ-DP-05, REQ-DP-06) builds or publishes anything". → `.github/workflows/release.yml`
    - **REQ-HS-02** add the version to the list: "readiness, mode, version (`—` when empty), uptime, link, …". → `internal/server/page.go`
    - **REQ-LC-02** "logs the redacted config and the version" in place of "logs the redacted config". → `internal/cmd/serve.go`
  - Add:
    - **REQ-SC-17** `buildinfo.Version` is `dev` unless the linker sets it with `-X github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo.Version=<v>`; `make build` and the `Dockerfile` set it from `VERSION`. → `internal/buildinfo/buildinfo.go`
    - **REQ-CP-24** `capture` logs `capture starting` with the redacted config, the version, the pace and whether connections are probed. → `internal/cmd/capture.go`
    - A new `## DP — Deployment` section after `## LC`, with:
      - **REQ-DP-01** The image is two-stage, `golang:1.27` to `gcr.io/distroless/static:nonroot`: a static `CGO_ENABLED=0`, `-trimpath`, `-s -w` binary stamped from the `VERSION` build argument (default `dev`), no `MODE` set (so `mock`), `EXPOSE 8080`, `USER nonroot:nonroot`, `ENTRYPOINT ["/ecoflow-stream-manager"]`, `CMD ["serve"]`. → `Dockerfile`
      - **REQ-DP-02** The build context is an allowlist holding only `go.mod`, `go.sum`, `cmd/` and `internal/`, with `.env` and `.env.*` excluded everywhere; `.env` never enters the context, a cache or an image. → `.dockerignore`
      - **REQ-DP-03** `make image` builds the image for the local platform, tagged `ecoflow-stream-manager:$(VERSION)` (default `dev`), and never pushes. → `Makefile`
      - **REQ-DP-04** The pull-request `image` job builds the image with Buildx for `linux/amd64` only, `push: false`, a GHA layer cache and `contents: read` only, its actions pinned by commit SHA. → `.github/workflows/ci.yml`
      - **REQ-DP-05** The release `image` job runs after release-please only when it created a release, with `contents: read` and `packages: write` on that job alone; it checks out `refs/tags/<tag>`, builds `linux/amd64` and `linux/arm64` with `VERSION=<tag>` and the `org.opencontainers.image.source` label, and pushes `ghcr.io/gsdevme/ecoflow-stream-manager:<tag>` and `:latest`. → `.github/workflows/release.yml`
      - **REQ-DP-06** A manual dispatch with the `tag` input rebuilds and pushes the image for that existing tag, after checking it matches `vX.Y.Z`; it pushes only `:<tag>`, never `latest`, and a release created by the same run takes precedence. → `.github/workflows/release.yml`
      - **REQ-DP-07** Deployment manifests are not carried in this repository and no tracked file names the device address; the intended deployment shape is documented with placeholders only. → `docs/specs/06-container.md`

- [ ] **Step 3: Update `00-overview.md`** — in "What exists", extend the project-skeleton bullet so CI also builds the container image on every pull request, and add a bullet: **Container image.** `serve` packaged on distroless, non-root, `MODE=mock` by default, published to `ghcr.io/gsdevme/ecoflow-stream-manager` (`linux/amd64`, `linux/arm64`) on each release; the version shows in `--version`, the start-up log and the status page. See [`06-container.md`](06-container.md). In "What does not exist yet", delete the bullet at lines 61-62 ("Container images, published build artefacts and version stamping…") and add "Deployment manifests: the deployment lives in the owner's infrastructure repository." Update "What comes next": the owner runs the published image with `serve --live` on their own network for several days to see whether stalls and reconnects occur; then MQTT with Home Assistant discovery; then control.

- [ ] **Step 4: Update `05-serve.md`** — Lifecycle step 3 logs `serve starting` with the redacted config and the version; the status page's **Header** bullet lists mode, version, uptime, readiness and the render time.

- [ ] **Step 5: Update `README.md`**
  - Make targets table: `make build` row becomes "Compile the binary to `bin/ecoflow-stream-manager`, stamped with `VERSION` (default `dev`)"; add `| \`make image\` | Build the container image \`ecoflow-stream-manager:$(VERSION)\` for this machine |`.
  - In `## Serve`, one sentence: `--version` prints the build's version, which the status page and the `serve starting` log line also show.
  - New `## Container image` section after `## Serve`: the image name, that releases publish it (`vX.Y.Z` and `latest`), the mock `make image` / `docker run --rm -p 8080:8080 ecoflow-stream-manager:dev` lines, that live polling in a container needs `MODE=live`, `DEVICE_HOST` and `serve --live`, and a link to [`docs/specs/06-container.md`](docs/specs/06-container.md).
  - Specs list: add `06-container.md` ("the container image, its defaults, build and publishing, and the reference deployment shape").

- [ ] **Step 6: Update `CLAUDE.md`** — only these three edits:
  - "What this is": after the sentence about `serve`, add that a container image of it is published to GHCR on each release (`docs/specs/06-container.md`).
  - Commands block: add `make image      # local container image, tagged ecoflow-stream-manager:$(VERSION)` (align with the existing comment style).
  - Guardrails: add one bullet: `.dockerignore` keeps `.env` and `.env.*` out of the Docker build context; never weaken it, and never pass `.env` to `docker build` or `docker run`.

- [ ] **Step 7: Verify** — per-task verification; every `→` pointer resolves:

```sh
grep -o '→ `[^`]*`' docs/specs/REQUIREMENTS.md | sed 's/→ `\(.*\)`/\1/' | sort -u | while read -r f; do test -e "$f" || echo "missing: $f"; done
```

prints nothing; `grep -c 'REQ-DP-0' docs/specs/REQUIREMENTS.md` is 7; IDs are unique (`grep -o 'REQ-[A-Z]*-[0-9]*' docs/specs/REQUIREMENTS.md | sort | uniq -d` prints nothing); no real address appears (`grep -rnE '([0-9]{1,3}\.){3}[0-9]{1,3}' docs/specs/06-container.md` finds nothing but loopback, if anything); run `/spec-reconcile` if available and resolve any drift it reports.

- [ ] **Step 8: Commit** — `docs(specs): document the container image and version stamping`
