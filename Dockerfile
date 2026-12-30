# syntax=docker/dockerfile:1
# The base images are pinned, so the same source gives the same server. docs/DEVELOPING.md says
# how to move them on.
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /suite-sync ./cmd/suite-sync
RUN mkdir /empty

# Certificate authorities and time zones, and no shell or package manager.
FROM gcr.io/distroless/static-debian13@sha256:4c2cd1dee442c9a99924a378c7c126fac8fef14771579ef567c3f2bdd7a5122a
LABEL org.opencontainers.image.title="Church Show Sync" \
      org.opencontainers.image.source="https://github.com/rfischer1984/church-show-sync" \
      org.opencontainers.image.licenses="AGPL-3.0"
COPY --from=build /suite-sync /usr/local/bin/suite-sync
# Runs as its own user; everything it stores is in /data. Existing volumes belong to 10001.
COPY --from=build --chown=10001:10001 /empty /data
USER 10001:10001
ENV HOME=/data SYNC_DATA=/data SYNC_ADDR=0.0.0.0:8099
VOLUME /data
EXPOSE 8099 47811
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["suite-sync", "health"]
ENTRYPOINT ["suite-sync"]
CMD ["serve"]
