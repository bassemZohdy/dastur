# The bundle mirror. Build from the repository root:
#   docker build -f mirror/Dockerfile -t dastur/mirror .
# The image holds one static binary, runs as a non-root user and has no
# shell. All configuration comes from outside (docs/configuration.md,
# docs/mirror.md).
# The compiler runs on the machine that builds and compiles for the target,
# so an image for another architecture needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY config ./config
COPY core ./core
COPY spec ./spec
COPY mirror ./mirror
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/mirror ./mirror/cmd/mirror

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/mirror /mirror
USER 65532:65532
# Inside a container the listener must leave loopback, so startup requires
# a key for runtimes (DASTUR_MIRROR_INTERFACES_API_KEY or its _FILE form) or the
# explicit acknowledgment option. DASTUR_MIRROR_UPSTREAM_URL is required.
ENV DASTUR_MIRROR_INTERFACES_LISTEN=0.0.0.0:8083
EXPOSE 8083
ENTRYPOINT ["/mirror"]
