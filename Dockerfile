# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS builder

ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src

COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal

# Resolve go.sum cleanly inside CI/Docker builder (no local Go toolchain required)
RUN go mod tidy && go mod download

ARG VERSION=dev

# 1. Build Management Server binary for target Docker platform (amd64 / arm64)
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w -X openwrt-speedhub/internal/server.ServerVersion=${VERSION}" -o /out/speedhub ./cmd/server

# 2. Cross-compile universal Linux / OpenWrt Agents bundled inside the image so nodes download directly from VPS
RUN mkdir -p /out/agents && \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
      go build -trimpath -ldflags="-s -w -X openwrt-speedhub/internal/agent.AgentVersion=${VERSION}" \
      -o /out/agents/speedhub-agent-linux-amd64 ./cmd/agent && \
    CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
      go build -trimpath -ldflags="-s -w -X openwrt-speedhub/internal/agent.AgentVersion=${VERSION}" \
      -o /out/agents/speedhub-agent-linux-arm64 ./cmd/agent && \
    CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 \
      go build -trimpath -ldflags="-s -w -X openwrt-speedhub/internal/agent.AgentVersion=${VERSION}" \
      -o /out/agents/speedhub-agent-linux-armv7 ./cmd/agent

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata && \
    mkdir -p /app/agents /data

WORKDIR /app

COPY --from=builder /out/speedhub /app/speedhub
COPY --from=builder /out/agents/ /app/agents/

ENV TZ=Asia/Shanghai \
    LISTEN_ADDR=:8080 \
    DB_PATH=/data/speedhub.db \
    DATA_DIR=/data \
    AGENTS_DIR=/app/agents \
    ADMIN_USER=admin \
    DATA_RETENTION_DAYS=90

VOLUME ["/data"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/app/speedhub"]
