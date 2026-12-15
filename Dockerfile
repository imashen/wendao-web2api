# syntax=docker/dockerfile:1.7

ARG GO_VERSION=1.24

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-bookworm AS build

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev

WORKDIR /src

COPY go.mod ./
COPY *.go ./

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build \
      -trimpath \
      -buildvcs=false \
      -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/wendao-web2api .

FROM debian:bookworm-slim AS runtime

ARG VERSION=dev

LABEL org.opencontainers.image.title="WenDao Web2API" \
      org.opencontainers.image.description="Unofficial local OpenAI-compatible gateway for WenDao" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.licenses="MIT"

RUN apt-get update \
    && apt-get install --yes --no-install-recommends ca-certificates curl \
    && groupadd --system --gid 10001 wendao \
    && useradd --system --uid 10001 --gid wendao \
       --home-dir /app --create-home --shell /usr/sbin/nologin wendao \
    && install -d --owner wendao --group wendao --mode 0700 /app/config \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /app

COPY --from=build --chown=wendao:wendao /out/wendao-web2api /app/wendao-web2api

ENV WENDAO_CONFIG_DIR=/app/config \
    WENDAO_HOST=0.0.0.0 \
    WENDAO_PORT=8787 \
    WENDAO_AUTO_OPEN_BROWSER=false

VOLUME ["/app/config"]
EXPOSE 8787

USER 10001:10001

HEALTHCHECK --interval=30s --timeout=3s --start-period=15s --retries=3 \
    CMD ["curl", "--fail", "--silent", "--show-error", "http://127.0.0.1:8787/healthz"]

ENTRYPOINT ["/app/wendao-web2api"]
