# syntax=docker/dockerfile:1
FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /suite-sync ./cmd/suite-sync

# Runs as its own user; everything it stores is in /data.
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home /data suitesync && mkdir -p /data && chown suitesync /data
COPY --from=build /suite-sync /usr/local/bin/suite-sync
USER suitesync
ENV SYNC_DATA=/data SYNC_ADDR=0.0.0.0:8099
VOLUME /data
EXPOSE 8099
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["suite-sync", "health"]
ENTRYPOINT ["suite-sync"]
CMD ["serve"]
