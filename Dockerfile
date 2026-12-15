FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS builder

ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags='-s -w' -o /out/relaypanel ./cmd/relaypanel && \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o /out/relay-linux-amd64 ./cmd/xboardrelayplus && \
    CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o /out/relay-linux-arm64 ./cmd/xboardrelayplus

FROM alpine:3.21

RUN apk --no-cache add ca-certificates su-exec tzdata && \
    addgroup -S -g 1000 relaypanel && \
    adduser -S -G relaypanel -u 1000 -H -h /app relaypanel

WORKDIR /app

COPY --from=builder /out/relaypanel /out/relay-linux-amd64 /out/relay-linux-arm64 /app/bin/
COPY .docker/entrypoint.sh /app/entrypoint.sh

RUN chmod +x /app/entrypoint.sh /app/bin/relaypanel /app/bin/relay-linux-amd64 /app/bin/relay-linux-arm64 && \
    mkdir -p /app/relay-data && \
    chown -R relaypanel:relaypanel /app/relay-data && \
    chmod 700 /app/relay-data

VOLUME ["/app/relay-data"]
EXPOSE 8787

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8787/healthz || exit 1

ENTRYPOINT ["/app/entrypoint.sh"]
CMD ["-listen", "0.0.0.0:8787", "-allow-non-loopback", "-data", "/app/relay-data", "-bin", "/app/bin"]
