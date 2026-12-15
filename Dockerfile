# syntax=docker/dockerfile:1

# 1. Build the embedded TypeScript UI and TipTap/Yjs editor bundle.
FROM node:22-alpine AS ui
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY ui ./ui
COPY editor ./editor
COPY scripts/build-ui.mjs ./scripts/build-ui.mjs
RUN node scripts/build-ui.mjs

# 2. Build the CGO-free Go binary with the UI embedded.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=ui /src/internal/ui/dist ./internal/ui/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/stache ./cmd/stache

# 3. Minimal runtime: git for history, ripgrep for fast search.
FROM alpine:3.22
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
ENTRYPOINT ["stache"]
CMD ["serve"]
