# Studio, the control plane: management API, web UI and bundle endpoint.
# Build from the repository root:
#   docker build -f studio-api/Dockerfile -t dastur/studio .
# One static binary with the UI built in, non-root, no shell. All
# configuration comes from outside (docs/configuration.md).
# The compiler runs on the machine that builds and compiles for the target,
# so an image for another architecture needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY config ./config
COPY core ./core
COPY evaluators ./evaluators
COPY spec ./spec
COPY telemetry ./telemetry
COPY studio-api ./studio-api
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/studio ./studio-api/cmd/studio

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/studio /studio
USER 65532:65532
# Inside a container the listener must leave loopback. Startup then requires
# the token (DASTUR_STUDIO_AUTH_TOKEN or ..._FILE) and a key for the bundle
# endpoint, or the explicit acknowledgment option (FR-8.6).
ENV DASTUR_STUDIO_INTERFACES_LISTEN=0.0.0.0:8081
EXPOSE 8081
ENTRYPOINT ["/studio"]
