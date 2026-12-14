# syntax=docker/dockerfile:1
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web ./
RUN npm run build

FROM golang:1.26-alpine AS build
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/server/dist ./internal/server/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/rssd ./cmd/rssd

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -S -g 10001 rss \
    && adduser -S -D -H -u 10001 -G rss rss
WORKDIR /app
COPY --from=build /out/rssd /usr/local/bin/rssd
RUN mkdir -p /data && chown -R rss:rss /data
USER 10001:10001
ENV RSS_ADDR=:8080 \
    RSS_DB=/data/rss.db \
    RSS_DATA_DIR=/data
EXPOSE 8080
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/api/v1/meta >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/rssd"]
