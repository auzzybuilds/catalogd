# syntax=docker/dockerfile:1

# ---- build stage -----------------------------------------------------------
FROM golang:1.27-alpine AS build

WORKDIR /src

# Cache module downloads separately from the source tree.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# The SQLite driver (modernc.org/sqlite) and pgx are pure Go, so a static
# binary without CGO is possible.
ARG VERSION=0.1.0
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X github.com/auzzybuilds/catalogd/internal/catalog.Version=${VERSION}" \
    -o /out/catalogd ./cmd/catalogd \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/loadtest ./cmd/loadtest

# ---- runtime stage ---------------------------------------------------------
FROM alpine:3.22

# ca-certificates lets the CLI and clients reach HTTPS servers.
RUN apk add --no-cache ca-certificates wget \
 && addgroup -S catalogd \
 && adduser -S -G catalogd -h /var/lib/catalogd catalogd \
 && mkdir -p /data \
 && chown catalogd:catalogd /data

COPY --from=build /out/catalogd /usr/local/bin/catalogd
COPY --from=build /out/loadtest /usr/local/bin/catalogd-loadtest

USER catalogd
WORKDIR /data

ENV CATALOGD_ADDR=:8080 \
    CATALOGD_DB=/data/catalogd.db

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/usr/local/bin/catalogd"]
CMD ["serve", "--addr", ":8080", "--db", "/data/catalogd.db"]
