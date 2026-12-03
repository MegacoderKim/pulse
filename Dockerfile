# syntax=docker/dockerfile:1

# Stage 1: Build a static, single-binary Pulse executable (zero CGO, zero external Go deps)
FROM golang:1.25-alpine AS builder

WORKDIR /src

# Build argument selects which Pulse app to compile (defaults to the flagship example)
ARG APP=./examples/population

COPY go.mod ./
COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/pulse-app "${APP}"

# Stage 2: Minimal non-root runtime image (~20MB total)
FROM alpine:3.21

RUN apk add --no-cache ca-certificates wget \
    && addgroup -S pulse && adduser -S -G pulse pulse \
    && mkdir -p /data/sessions && chown -R pulse:pulse /data

COPY --from=builder /out/pulse-app /usr/local/bin/pulse-app

USER pulse
WORKDIR /home/pulse

ENV PULSE_ADDR=:8080
EXPOSE 8080

HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -qO- "http://127.0.0.1:8080/healthz" > /dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/pulse-app"]
CMD ["--addr", ":8080"]
