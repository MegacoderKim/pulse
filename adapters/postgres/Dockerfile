# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY . .
WORKDIR /src/adapters/postgres
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/incident-console-pg ./cmd/incident-console

FROM alpine:3.24
RUN apk add --no-cache ca-certificates wget \
    && addgroup -S pulse && adduser -S -G pulse pulse \
    && mkdir -p /data/sessions && chown -R pulse:pulse /data
COPY --from=builder /out/incident-console-pg /usr/local/bin/incident-console-pg
USER pulse
WORKDIR /home/pulse
EXPOSE 8083
HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -qO- "http://127.0.0.1:8083/healthz" > /dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/incident-console-pg"]
CMD ["--addr", ":8083"]
