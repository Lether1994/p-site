# syntax=docker/dockerfile:1

# --- build stage (runs on the builder's native arch, cross-compiles Go) ---
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Limit Go's parallel compile jobs: a full stdlib rebuild at -p NumCPU can OOM
# small Docker VMs / WSL, while -p 2 still finishes in seconds.
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    GOMAXPROCS=2 go build -p 2 -trimpath -ldflags="-s -w" -o /out/site ./cmd/site

# --- runtime stage ---
FROM alpine:3.20
LABEL org.opencontainers.image.title="P-site" \
      org.opencontainers.image.description="Go single-container personal site and admin console" \
      org.opencontainers.image.authors="Lether1994" \
      org.opencontainers.image.source="https://github.com/Lether1994/p-site" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="0.10.0"
RUN apk add --no-cache ca-certificates tzdata su-exec \
 && adduser -D -H -u 10001 site \
 && mkdir -p /data && chown site:site /data
COPY --from=build /out/site /usr/local/bin/site
COPY --chmod=755 docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
ENV SITE_ADDR=:8080 \
    SITE_DATA=/data \
    TZ=Asia/Shanghai
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
