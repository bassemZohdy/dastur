# Verdict, the decision runtime. Build from the repository root:
#   docker build -f verdict/Dockerfile -t dastur/verdict .
# The image holds one static binary, runs as a non-root user and has no
# shell. All configuration comes from outside (docs/configuration.md).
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
COPY verdict ./verdict
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/verdict ./verdict/cmd/verdict

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/verdict /verdict
USER 65532:65532
# Inside a container the listeners must leave loopback; publish only what
# callers need and keep 9090 for probes and scraping. Because the decision
# interface then listens beyond loopback, startup requires an authentication
# mode (DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey with a key) or the explicit
# acknowledgment option (FR-8.6). The operations interface has no
# authentication, so on 0.0.0.0:9090 it needs its own acknowledgment (ADR-041):
# publish 9090 only to a network that may reach probes and metrics.
ENV DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=0.0.0.0:8080 \
    DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=0.0.0.0:9090 \
    DASTUR_VERDICT_INTERFACES_MANAGEMENT_ALLOW_UNAUTHENTICATED_NON_LOOPBACK=true
EXPOSE 8080 9000 9090
ENTRYPOINT ["/verdict"]
