# syntax=docker/dockerfile:1
ARG VERSION=dev

# 1. Build the embedded TypeScript UI and TipTap/Yjs editor bundle natively on the build host.
FROM --platform=$BUILDPLATFORM node:22-alpine AS ui
WORKDIR /src
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY ui ./ui
COPY editor ./editor
COPY scripts/build-ui.mjs ./scripts/build-ui.mjs
RUN npm run build:ui

# 2. Cross-compile the CGO-free Go binary natively on the build host (no QEMU needed).
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG VERSION
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=ui /src/internal/ui/dist ./internal/ui/dist
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
      -ldflags="-s -w -X github.com/1984vc/1984-stache/internal/version.Version=${VERSION}" \
      -o /out/stache ./cmd/stache

# 3. Minimal runtime: git for history, ripgrep for fast search.
FROM alpine:3.22
ARG VERSION
LABEL org.opencontainers.image.title="stache" \
      org.opencontainers.image.description="Self-hosted artifact and agent workspace in a single CGO-free Go binary" \
      org.opencontainers.image.source="https://github.com/1984vc/stache" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}"
RUN apk add --no-cache ca-certificates git ripgrep tzdata \
 && addgroup -S stache \
 && adduser -S -G stache -u 10001 -h /data stache \
 && mkdir -p /data \
 && chown stache:stache /data
COPY --from=build /out/stache /usr/local/bin/stache
USER stache
WORKDIR /data
ENV STACHE_LISTEN=0.0.0.0:8080 \
    STACHE_DATA_DIR=/data
VOLUME ["/data"]
EXPOSE 8080 8081
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/health | grep -q '"ok":true' || exit 1
ENTRYPOINT ["stache"]
CMD ["serve"]
