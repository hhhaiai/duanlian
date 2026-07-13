# The bootstrap image is available on all target architectures. go.mod requires
# Go 1.26.5, so GOTOOLCHAIN=auto downloads and uses that patched toolchain.
ARG BASE_REGISTRY=docker.io/library
FROM ${BASE_REGISTRY}/golang:1.26.3-alpine3.22 AS builder

ENV GOTOOLCHAIN=go1.26.5+auto
WORKDIR /src
COPY go.mod go.sum ./
RUN go version | grep 'go1.26.5' && go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/shortlink ./cmd/shortlink

FROM ${BASE_REGISTRY}/alpine:3.22

RUN apk add --no-cache ca-certificates wget tzdata \
    && adduser -D -H -u 10001 shortlink \
    && mkdir -p /data /backups \
    && chown -R shortlink:shortlink /data /backups

COPY --from=builder /out/shortlink /usr/local/bin/shortlink

USER shortlink
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/readyz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/shortlink"]
