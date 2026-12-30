# syntax=docker/dockerfile:1
#
# grafana-gateway on top of the official Grafana image.
#
# Stage 1 builds a static gateway binary (no cgo); stage 2 copies it into
# grafana/grafana so a single container runs the gateway as PID 1 and Grafana as
# its child process. Nothing in Grafana is patched.

ARG GO_VERSION=1.27
ARG GRAFANA_VERSION=13.4.1

# ---- build the gateway ----
FROM golang:${GO_VERSION} AS build

WORKDIR /src

# Dependencies first: this layer only changes when go.mod/go.sum change.
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

ARG TARGETARCH=amd64
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown

RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath \
      -ldflags "-s -w \
        -X bfe/grafana-gateway/internal/buildinfo.Version=${VERSION} \
        -X bfe/grafana-gateway/internal/buildinfo.Commit=${COMMIT} \
        -X bfe/grafana-gateway/internal/buildinfo.Date=${DATE}" \
      -o /out/grafana-gateway ./cmd/grafana-gateway

# ---- runtime: official Grafana image ----
FROM grafana/grafana:${GRAFANA_VERSION}

USER root

COPY --from=build /out/grafana-gateway /usr/local/bin/grafana-gateway
RUN chmod 0755 /usr/local/bin/grafana-gateway

USER grafana

# Single-container mode: the gateway listens on 3333, proxies to 127.0.0.1:3000
# and supervises the official /run.sh entrypoint.
ENV BFE_GATEWAY_LISTEN=:3333 \
    BFE_GATEWAY_UPSTREAM=http://127.0.0.1:3000 \
    BFE_GATEWAY_START_GRAFANA=true \
    BFE_GATEWAY_GRAFANA_CMD=/run.sh \
    BFE_INVITE_DB=/var/lib/grafana/grafana.db \
    BFE_INVITE_ORG_ID=1

EXPOSE 3333

ENTRYPOINT ["/usr/local/bin/grafana-gateway"]
CMD []