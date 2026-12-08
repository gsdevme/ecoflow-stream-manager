# ecoflow-stream-manager image. Two stages: build a static binary with the
# toolchain that matches go.mod (go 1.27.0), then ship that binary alone on
# distroless/static:nonroot, which has no shell, package manager or libc and
# runs as an unprivileged user.
#
# The image runs `serve` in MODE=mock by default (the code's default; there is
# deliberately no ENV MODE here). Polling the real device needs both
# MODE=live and `serve --live`, which the deployment supplies.
#
# Both base images are pinned by the digest of their multi-platform index
# (the tag stays for readability), so rebuilding the same commit uses the
# same bases rather than whatever the tag points at that day. Refresh a
# digest by hand: run `docker buildx imagetools inspect <image>:<tag>` (it
# asks the registry directly, no daemon needed), check that the top-level
# MediaType is an image index listing linux/amd64 and linux/arm64, and paste
# its top-level Digest. Take the index digest, never a per-platform manifest
# digest, or the other architecture's build gets the wrong base.

# --- build stage ---
# --platform=$BUILDPLATFORM runs this stage on the builder's own architecture
# for every target, so the Go toolchain never runs under emulation; Go
# cross-compiles to the target instead (GOOS/GOARCH below).
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:45a63811b083527861ca094c776af896eba8e071db662f16be72e4b0d5aa4c40 AS build
WORKDIR /src

# Download modules in their own layer so a source edit does not re-download
# them. Modules are platform-independent, so one download serves every target.
COPY go.mod go.sum ./
RUN go mod download

# The version stamped into internal/buildinfo.Version; releases pass the tag
# (for example v0.2.0). Declared after the module download so a new version
# does not invalidate that layer.
ARG VERSION=dev

# The platform being built for (for example linux and arm64). BuildKit, the
# default builder in current Docker and in buildx, sets these automatically
# from --platform; the legacy builder leaves them empty, so `make image` needs
# BuildKit too. Declared here, after the module download, for the same cache
# reason as VERSION.
ARG TARGETOS
ARG TARGETARCH

# Static cross-build: CGO off so the binary needs no libc at runtime and no
# target C toolchain; -trimpath and -s -w drop local paths and debug
# information.
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -trimpath \
    -ldflags "-s -w -X github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo.Version=${VERSION}" \
    -o /out/ecoflow-stream-manager ./cmd

# --- runtime stage ---
# Resolved per target platform from the index digest. This stage has no RUN,
# so nothing in it executes at build time and nothing needs emulation.
FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
WORKDIR /

COPY --from=build /out/ecoflow-stream-manager /ecoflow-stream-manager

# The status page, /healthz and /readyz (HTTP_ADDR defaults to :8080).
EXPOSE 8080

# distroless's nonroot user and group (UID/GID 65532), given numerically so
# Kubernetes runAsNonRoot can verify a non-root user from the image alone; a
# user name cannot be checked without the image's /etc/passwd.
USER 65532:65532
ENTRYPOINT ["/ecoflow-stream-manager"]
CMD ["serve"]
