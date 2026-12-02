# syntax=docker/dockerfile:1

# Phlox-GW container image.
#
# The build stage always runs on the build machine's own architecture and
# cross-compiles for the target, so a multi-architecture build needs no
# emulation. The dashboard assets in frontend/dist are checked in and embedded
# by the Go build, so no Node.js stage is needed.

ARG GO_VERSION=1.27.4

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-bookworm AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG TARGETOS=linux
ARG TARGETARCH
# VERSION defaults to the repository's VERSION file. COMMIT and BUILD_DATE are
# stamped into `phlox-gw --version` the same way the release scripts do.
ARG VERSION=
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
RUN version="${VERSION:-$(tr -d '[:space:]' < VERSION)}" && \
    CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" \
    go build -trimpath \
      -ldflags="-s -w -X github.com/robert-mcdermott/phlox-gw.BuildVersion=${version} -X github.com/robert-mcdermott/phlox-gw.BuildCommit=${COMMIT} -X github.com/robert-mcdermott/phlox-gw.BuildDate=${BUILD_DATE}" \
      -o /out/phlox-gw ./cmd/phlox-gw && \
    mkdir -p /out/data

# distroless/static has CA certificates and time zone data but no shell or
# package manager, and the nonroot variant runs as UID 65532.
FROM gcr.io/distroless/static-debian12:nonroot

LABEL org.opencontainers.image.title="Phlox-GW" \
      org.opencontainers.image.description="Self-hosted enterprise LLM gateway" \
      org.opencontainers.image.source="https://github.com/robert-mcdermott/phlox-gw" \
      org.opencontainers.image.licenses="Apache-2.0"

COPY --from=build /out/phlox-gw /usr/local/bin/phlox-gw
# An empty, writable data directory for the SQLite database and key files.
# Mount a volume here to keep them.
COPY --from=build --chown=65532:65532 /out/data /data

# Listen on every interface inside the container; publish the port to choose
# who can reach it.
ENV PHLOX_GW_ADDR=0.0.0.0:8080 \
    PHLOX_GW_DATA_DIR=/data

EXPOSE 8080
VOLUME ["/data"]
USER 65532:65532

ENTRYPOINT ["/usr/local/bin/phlox-gw"]
