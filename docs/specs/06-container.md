# 06 — Container image

`serve` (see [`05-serve.md`](05-serve.md)) ships as a container image,
`ghcr.io/gsdevme/ecoflow-stream-manager`. Releases build and publish it from
CI; `make image` builds it locally. Nothing in this repository deploys it.

## The image

Built from `Dockerfile` in two stages:

- **Build**: `golang:1.27`, the toolchain `go.mod` names, run on the
  builder's own platform (`--platform=$BUILDPLATFORM`). Modules are
  downloaded in their own layer, then `./cmd` is cross-compiled for the
  target platform (`GOOS=$TARGETOS`, `GOARCH=$TARGETARCH`) as a static binary
  (`CGO_ENABLED=0`, `-trimpath`, `-ldflags "-s -w"`), stamped with the
  `VERSION` build argument (default `dev`). The Go toolchain therefore never
  runs under emulation. `TARGETOS` and `TARGETARCH` are supplied by BuildKit,
  the default builder in current Docker and Buildx; the legacy builder does
  not set them.
- **Runtime**: `gcr.io/distroless/static:nonroot`, holding only the binary at
  `/ecoflow-stream-manager`: no shell, package manager or libc. The stage has
  no `RUN`, so nothing executes for the target platform at build time.

Both base images are pinned by the digest of their multi-platform index, with
the tag kept for readability (`golang:1.27@sha256:…`,
`gcr.io/distroless/static:nonroot@sha256:…`), and the `Dockerfile` has no
`# syntax=` line, so the build's inputs do not float: rebuilding a tag uses
the same base images it was released with. No dependency bot is configured,
so the digests are refreshed by hand: `docker buildx imagetools inspect
<image>:<tag>` (which asks the registry directly, no Docker daemon needed)
prints the index digest; confirm it is an image index listing `linux/amd64`
and `linux/arm64`, and use that top-level digest, never a per-platform one.

| Setting | Value |
|---|---|
| User | `65532:65532`, distroless's `nonroot` user and group, numeric so Kubernetes `runAsNonRoot` can verify it from the image alone |
| Port | `EXPOSE 8080` (the status page, `/healthz`, `/readyz`) |
| Entry point | `ENTRYPOINT ["/ecoflow-stream-manager"]` |
| Default command | `CMD ["serve"]` |
| Platforms | `linux/amd64`, `linux/arm64` |
| Tags | `vX.Y.Z` (the release tag) and `latest` |
| Labels | `org.opencontainers.image.source` (this repository) and `org.opencontainers.image.version` (the tag), set by release builds only (the release `image` job); `make image` and the pull-request build set none |

Pin the version tag in a deployment, never `latest`. The package is meant to
be public on GHCR so that a cluster pulls it without a pull secret; making it
public is a one-off setting on the package page after the first push.

## Defaults

- **Mock mode.** The image sets no `MODE`, so the code's default, `mock`,
  applies: a bare `docker run` starts the mock device on the container's
  loopback and polls it, and never dials anything else.
- **`HTTP_ADDR`** is `:8080`, all interfaces inside the container.
- **No `.env`.** The image holds none and needs none: a missing `.env` is not
  an error, and every variable has its default.
- **Read-only root filesystem.** `serve` writes no files (logs go to stderr),
  so the root filesystem can be mounted read-only.

## Configuration

Environment variables only, as listed in `.env.dist` and
[`05-serve.md`](05-serve.md#configuration). Polling the real device needs
all three of:

- `MODE=live`,
- `DEVICE_HOST` (a bare host or IP literal, no port), and
- the arguments `["serve", "--live"]`, replacing the default command.

Either live key alone makes the container exit 1 before it binds or dials
(the two-key rule in [`05-serve.md`](05-serve.md#modes-and-the-two-key-live-rule)).
`LOG_FORMAT=json` suits a cluster's log collector.

Publishing to MQTT needs `MQTT_BROKER_URL` in live mode, and usually
`MQTT_USERNAME` and `MQTT_PASSWORD`; see
[`07-mqtt-home-assistant.md`](07-mqtt-home-assistant.md#configuration).

**Device control** is off by default. `CONTROL_ENABLED=true` turns it on,
with `CONTROL_MAX_CHARGE_POWER` (default 1000 W) and
`CONTROL_MAX_DISCHARGE_POWER` (default 800 W) as the caps; in live mode it
also needs `MQTT_BROKER_URL`, and `DEVICE_TIMEOUT` at most 10 s (see
[`08-device-control.md`](08-device-control.md#configuration)). Before
enabling it:

- **Broker permissions.** Anyone who can publish to `<base>/plan/set`, or
  plant a retained `<base>/plan`, can command the device (`<base>` is
  `<MQTT_TOPIC_PREFIX>/<device id>`). Restrict the broker so only Home
  Assistant's user may publish to `<base>/plan/set` and only the daemon's
  user to `<base>/plan`; TLS is recommended.
- **Stop grace period** of at least 20 s, 30 s recommended (see below): at
  the 10 s `DEVICE_TIMEOUT` cap the device is released by 13 s and the whole
  shutdown is done by 20 s. A container killed before then leaves the
  override to the device's watchdog, which drops it within about 65 s.
- **`Recreate`, never a rolling update.** The device serves one Modbus
  client and the broker one session per client ID, so the old container
  must stop before the new one starts; two at once starve each other's
  reads and fight over the broker session.

## Version

The binary carries the version it was built with. `--version` prints
`ecoflow-stream-manager version <version>`, the `serve starting` log line has
a `version` attribute, and the status page header has a Version row; on a
release image all three show the release tag. A build without a `VERSION`
(`make build`, `make image` or `go build` with no override) shows `dev`, and
so does a build stamped with an empty one (`make build VERSION=`):
`buildinfo` turns an empty stamp into `dev` when the program starts. `make`
takes `VERSION` from its command line only (`make build VERSION=v0.2.0`); a
`VERSION` exported in the shell's environment is ignored, so an unrelated
variable of that name cannot stamp the binary.

## Running it locally

With Docker installed, from the repo root:

```sh
make image
docker run --rm -p 8080:8080 ecoflow-stream-manager:dev
```

then open <http://localhost:8080/>. In mock mode `/readyz` answers 200 within
seconds, once the first identity and fast passes complete. `make image`
builds for this machine's platform only, tagged
`ecoflow-stream-manager:$(VERSION)` (default `dev`), and never pushes. It
needs BuildKit (the default builder), which supplies the target-platform
arguments the build stage uses.

Never pass `.env` to `docker build` or `docker run`.

## Deploying it (reference shape)

Deployment manifests are not carried in this repository; the deployment
lives in the owner's infrastructure repository. This snippet shows the
intended shape, with placeholders only:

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
        runAsNonRoot: true             # verifiable from the image's numeric USER
        runAsUser: 65532               # explicit, though the image already sets it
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
            - name: MQTT_BROKER_URL
              value: mqtt://<broker-address>:1883
            - name: MQTT_USERNAME
              value: <mqtt-username>
            - name: MQTT_PASSWORD      # the password belongs in a Secret, never inline
              valueFrom:
                secretKeyRef: { name: <secret-name>, key: <secret-key> }
            - name: CONTROL_ENABLED    # "true" only once the broker restricts the plan topics
              value: "false"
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

The status page is unauthenticated (see [`05-serve.md`](05-serve.md#security)),
so expose it beyond the cluster only deliberately; `kubectl port-forward` is
enough to look at it.

**Stop grace period.** On a stop signal `serve` publishes MQTT `offline`
before it stops the poller and HTTP (see
[`07-mqtt-home-assistant.md`](07-mqtt-home-assistant.md#start-up-and-teardown)).
Its three MQTT teardown steps and the HTTP shutdown are bounded by 5 s
each, so with a broker that has stalled a clean stop can take up to about
20 s. With control on, the poller's release of the control point runs at
the same time as the MQTT teardown and is done within `DEVICE_TIMEOUT`
plus 3 s (13 s at the 10 s cap). Give the container a stop grace period of
at least 20 s, or it is killed before `offline` is published or the device
is released: Kubernetes' default
`terminationGracePeriodSeconds` of 30 s is enough; Docker's default of
10 s is not (`docker stop --time 30`, or `stop_grace_period: 30s` in
Compose).

## Build and publish

- **Pull requests.** The `image` job in `.github/workflows/ci.yml` builds the
  image with Buildx for both `linux/amd64` and `linux/arm64`, so the arm64
  leg is exercised before merge, with `VERSION=pr-<number>`, and does not
  push it. No QEMU is involved: the `Dockerfile` cross-compiles. It has
  `contents: read` only and reads the release job's GitHub Actions layer
  cache but never writes one (a pull request's cache would be visible only
  to that pull request and could evict the checks jobs' Go caches). A broken
  `Dockerfile` or `.dockerignore` fails the CI run.
- **Releases.** The `image` job in `.github/workflows/release.yml` runs after
  release-please, only on the run that created a release. It checks out
  `refs/tags/<tag>`, builds `linux/amd64` and `linux/arm64` (both
  cross-compiled natively, no QEMU) with `VERSION=<tag>`, and pushes
  `ghcr.io/gsdevme/ecoflow-stream-manager:<tag>`, plus `:latest` under the
  rule below. It is the only job granted `packages: write` (alongside
  `contents: read`); every other job lacks it.
- **`latest`.** One rule for every trigger: `:latest` is pushed if and only
  if the tag being built is the repository's newest release, which the job
  asks the GitHub API for (`releases/latest`) just before building. If that
  call fails the job fails before pushing anything, and can be re-run. So
  building the newest release moves `latest` however the build was started,
  and building an older tag never moves it backwards.
- **Manual rebuild.** Running the release workflow by hand with the `tag`
  input rebuilds and pushes the image for that existing tag. The whole value
  must be exactly `vX.Y.Z`, or the job fails before checkout. Under the
  `latest` rule, a dispatch for the newest release also moves `latest`, so
  it recovers a release whose image job never ran; a dispatch for an older
  tag pushes only `:<tag>`. If the same run also creates a release, the new
  release's tag is built instead. Like a release, it needs the checks and
  release-please jobs to pass first. Only tags from `v0.2.0` on can be
  rebuilt; earlier tags have no `Dockerfile`. Because the base images are
  pinned by digest in the tagged `Dockerfile`, a rebuild uses the same base
  images; it can still produce a new digest for `:vX.Y.Z` (the build is not
  bit-for-bit reproducible), which it overwrites. If the image job of a
  release run ran and failed, either "Re-run failed jobs" on that run (it
  reuses release-please's outputs) or a dispatch with the tag does the
  same: both apply the same `latest` rule.
- **Build context.** `.dockerignore` is an allowlist: it ignores
  everything, then re-includes only `go.mod`, `go.sum`, `cmd/` and
  `internal/`, the inputs `go build ./cmd` needs. Its last rules exclude
  `.env` and `.env.*` everywhere, even inside those directories, so the
  device address never enters a context, a cache or an image. A new
  top-level build input must be added to the allowlist, or the image build
  fails.

All actions are pinned by full commit SHA, and both workflows deny every
permission at the workflow level.
