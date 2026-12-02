# syntax=docker/dockerfile:1
#
# Two stages: build a static binary, then ship it on distroless with nothing else.
# CGO is off, so the binary has no libc dependency and the runtime image needs no
# package manager, no shell and no libc.

FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS build

# TARGETOS/TARGETARCH are filled in by buildx for a multi-arch build.
ARG TARGETOS
ARG TARGETARCH
# VERSION is injected into the binary and reported by /healthz and -version.
ARG VERSION=dev

WORKDIR /src

# Dependencies first: this layer is cached until go.mod/go.sum change.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/dlma-api ./cmd/dlma-api

# The genre table lives here, flat. /config is a general config root rather than a
# data directory: today it holds only the genre files, and a future setting that
# needs to persist something can join them without moving anything. It is created
# in the build stage because distroless has no shell to mkdir in; the ownership
# makes a bind-mounted host directory workable without a chown on the outside.
RUN mkdir -p /out/config


FROM gcr.io/distroless/static-debian12:nonroot

# The default bind is every interface, so a container works with no configuration.
# The token is the boundary: pass AUTH_TOKEN (e.g. `-e AUTH_TOKEN=…`) whenever the
# port is reachable from an untrusted network.
ENV DLMA_ADDR=0.0.0.0:8787 \
    DLMA_CONFIG_DIR=/config

COPY --from=build /out/dlma-api /dlma-api
COPY --from=build --chown=nonroot:nonroot /out/config /config

USER nonroot:nonroot
WORKDIR /config

EXPOSE 8787

# There is no HEALTHCHECK: distroless has no shell or curl to run one. Probe
# GET /healthz from the platform instead — it reports the genre table's state and
# never touches the network.
ENTRYPOINT ["/dlma-api"]
