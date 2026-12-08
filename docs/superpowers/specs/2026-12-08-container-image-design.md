# Container image for `serve` — design

Date: 2026-12-08
Size: small (packaging; one small code change for version stamping)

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

## Intent

`serve` polls the Stream AC 5000 read-only and serves a status page,
`/healthz` and `/readyz`, but it only runs from a local build. The owner
wants it running in the homelab now, still read-only, to gather real
readings (stalls, reconnects, the unconfirmed grid-power sign) before the
MQTT design is written. That needs a published container image whose
version can be read from the running process.

This design delivers the image, its build and publish workflow, and version
stamping. The deployment itself is made in the owner's separate
infrastructure repository and is not part of this repo.

## Goals

- A small, non-root, static image of the existing binary, defaulting to
  `serve` in `MODE=mock`, published to
  `ghcr.io/gsdevme/ecoflow-stream-manager` only when release-please cuts a
  release.
- The running version visible in three places: `--version`, the
  `serve starting` and `capture starting` log lines, and the status page.
- Every pull request proves the image still builds; nothing outside a
  release publishes.
- A missed publish can be redone by hand for an existing tag.

## Non-goals

- Kubernetes, Helm or Flux manifests. They live in the owner's
  infrastructure repository; `docs/specs/06-container.md` shows the intended
  shape with placeholders only.
- MQTT and Home Assistant discovery. The next design.
- Any change to what `serve` reads or how it polls.
- A docker compose stack. With no broker yet there is nothing to compose.

## Constraints

- `.env` must never enter the image's build context.
- The image must not be able to reach the real device on its own: the
  default is `MODE=mock`, and live polling still needs both `MODE=live` and
  `serve --live`, which the deployment supplies.
- No device address in any tracked file, the image included.
- GitHub Actions are pinned by full commit SHA with a version comment, as
  the existing workflows are.
- Stdlib first; no new Go dependency.

## Decisions made with the owner

- Mirror the image and publishing pattern of the reference repository
  (`gsdevme/solis-inverter-manager`): two-stage `golang` → distroless build,
  a build-only image job on pull requests, a push job in the release
  workflow gated on release-please.
- The image is public on `ghcr.io/gsdevme/ecoflow-stream-manager`, pushed
  only when release-please creates a release, tagged with the release tag
  and `latest`.
- The pending release PR (0.2.0) is held until this merges, so `v0.2.0` is
  the first published image.
- The image defaults to `MODE=mock`; the deployment supplies both live keys.
- The version is shown by `--version`, in the start-up log and on the
  status page.
- No deploy manifests in this repository.

## Approaches considered

### Where the version lives

- **Chosen: a tiny `internal/buildinfo` package** holding
  `var Version = "dev"`, set at link time with
  `-ldflags "-X github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo.Version=<v>"`.
  `cmd/main.go` stays thin and untouched, and the `cmd.Run` / `cmd.RunWith`
  signatures, with their many test call sites, do not change. `internal/cmd`
  reads the variable; `internal/server` receives it through
  `server.Options.Version`, so the server package stays free of build-time
  globals and its tests set any value they like.
- **Rejected: threading the version through `cmd.Run`** from a `main`
  variable. It changes the entry-point signature and every call site of
  `Run` and `RunWith` for a value that never varies within a process.
- **Rejected: `runtime/debug.ReadBuildInfo`** alone. A module build inside
  Docker from a source copy without `.git` reports `(devel)`, not the
  release tag, so the tag has to be injected anyway.

### Base images: tag or digest

Referenced by tag (`golang:1.27`, `gcr.io/distroless/static:nonroot`), as
the reference repository does. Digest pinning would need an update bot to
stay current, and this repo has none; the release build pulls the current
patch of each tag. `golang:1.27` matches `go.mod`'s `go 1.27.0`.

### Architectures

Release images are multi-arch (`linux/amd64,linux/arm64`, arm64 under
QEMU). The pull-request job builds `linux/amd64` only: the binary is
static (`CGO_ENABLED=0`), so the emulated arm64 leg adds little signal for
its cost.

### Requirement prefix

A new `DP` (deployment) prefix in `REQUIREMENTS.md` for the image, its
context, `make image` and the two workflow jobs; it is unused here and
matches the reference repository. Version stamping amends existing `SC`,
`HS`, `LC` lines and adds `SC`/`CP` lines, since it belongs to the entry
point, the page and the commands rather than to packaging.

### Checking out the tag, and a manual `tag` dispatch

Two additions beyond the reference repository, both prompted by the
release run for `v0.1.0`. The `release` workflow run on the release commit
e538f0f ended with the conclusion `startup_failure`, yet every job in it,
release-please included, completed successfully, and that release-please
job published the `v0.1.0` release. A run's overall result therefore does
not prove which of its jobs ran, and an image job in such a run might not
start while the release is still created.

- **The image job checks out `ref: refs/tags/<tag>`**, not the commit that
  triggered the run, so the image always matches the tagged commit,
  whichever run builds it.
- **`workflow_dispatch` gains an optional `tag` input.** Given an existing
  tag, the image job builds and pushes it (after checking the tag looks like
  `vX.Y.Z`), so a missed publish is redone by hand from the Actions tab.
  On a dispatch, `github.sha` is the head of `master`, which is why the
  checkout by tag is required rather than a nicety. A dispatched rebuild
  pushes only the version tag, never `latest`, so rebuilding an old tag can
  never move `latest` backwards. If the same run also creates a release,
  the new release wins and the input is ignored; dispatch again for the
  other tag. The image job still needs the checks and release-please jobs
  to succeed on the dispatched ref.

### Mode in the image

No `ENV MODE` in the image: the code's default is `mock`, so a bare
`docker run` polls the loopback mock device and is ready within seconds.
The reference repository bakes in `MODE=live`; here that would make the
image one flag away from the real device, and the two-key rule wants the
deployment to say so explicitly.

### `.env` and the build context

`.dockerignore` excludes `.env` and `.env.*` (so `.env.dist` too, which the
image does not need), `.git`, `.github`, `.claude`, `.superpowers`, `bin/`,
`docs/` and `*.md`. The image needs no config file: a missing `./.env` is
not an error (`cmd/main.go` `loadEnv`), and the default `HTTP_ADDR=:8080`
suits a container, so neither needs a code change.

## Design

### Version stamping

- `internal/buildinfo`: `var Version = "dev"`, with a doc block saying the
  linker sets it.
- `internal/cmd/root.go`: the root command's `Version` is
  `buildinfo.Version`, so cobra adds `--version` / `-v`, printing
  `ecoflow-stream-manager version <v>` on stdout.
- `internal/cmd/serve.go` and `capture.go`: the existing `serve starting`
  and `capture starting` log lines gain a `version` attribute.
- `internal/server`: `Options.Version`, shown in the status page's summary
  list next to Mode and Uptime; empty shows `—`.
- `Makefile`: `VERSION ?= dev`, stamped into `make build`.

### Image

- `Dockerfile`: build stage `golang:1.27`, module download in its own
  layer, then `CGO_ENABLED=0 GOOS=linux go build -trimpath
  -ldflags "-s -w -X …/internal/buildinfo.Version=${VERSION}"` with
  `ARG VERSION=dev`; runtime `gcr.io/distroless/static:nonroot`,
  `EXPOSE 8080`, `USER nonroot:nonroot`,
  `ENTRYPOINT ["/ecoflow-stream-manager"]`, `CMD ["serve"]`.
- `make image`: a local single-arch build tagged
  `ecoflow-stream-manager:$(VERSION)` (`:dev` by default).

### Workflows

- `ci.yml` gains an `image` job: Buildx, `linux/amd64`, `push: false`, GHA
  cache, `contents: read` only.
- `release.yml` gains an `image` job after release-please: `contents: read`
  and `packages: write` on that job alone; QEMU, Buildx, GHCR login with
  the workflow token; checkout of the tag; `linux/amd64,linux/arm64`;
  `VERSION=<tag>` build arg; the `org.opencontainers.image.source` label;
  tags `:<tag>` and, on a release-please release, `:latest`.

### Product docs

`docs/specs/06-container.md` describes the image, its defaults, how
configuration reaches it, a mock `docker run`, and a placeholder-only
Kubernetes snippet (live keys, `/healthz` liveness, `/readyz` readiness
with a tolerant failure threshold since it can answer 503 during a device
stall, non-root, read-only root filesystem). `REQUIREMENTS.md`,
`00-overview.md`, `README.md` and `CLAUDE.md` are brought up to date.

## Calls made on the owner's behalf

- The version lives in `internal/buildinfo`, injected by ldflags.
- Base images by tag, not digest.
- The pull-request image job builds amd64 only.
- `DP` as the requirement prefix.
- Checkout by tag and the manual `tag` dispatch; a dispatched rebuild does
  not move `latest`.

## Verification

- Every task: `make build vet test test-e2e lint fmt-check` and
  `go test -race ./...`.
- Version: `make build VERSION=v9.9.9 && bin/ecoflow-stream-manager --version`
  prints `ecoflow-stream-manager version v9.9.9`; unit tests cover the
  default, the flag, both log lines and the page.
- Image, when Docker is available locally: `make image`; a run with no
  environment and a published port answers `/readyz` 200 in mock mode; the
  image user is `nonroot:nonroot`; `--version` prints the stamped value; a
  throwaway build proves the context holds no `.env`. Without Docker, the
  pull request's `image` job is the check.
- Workflows: the YAML parses locally; the pull-request run proves the build
  job. The push job cannot run before the first release: merging the 0.2.0
  release PR is its test, confirmed by the `v0.2.0` and `latest` tags
  appearing on the package.

## After this design

The owner makes the package public on its GHCR page after the first push,
and the deployment is made in the infrastructure repository. MQTT with Home
Assistant discovery follows as its own design.
