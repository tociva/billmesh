ARG GO_IMAGE=golang:1.26.11-alpine3.23@sha256:23f198931d4bd83b4f5a613bd75656257ae8bf832dcbc2db80e1050b5219ca2a
ARG NODE_IMAGE=node:22.22.2-alpine@sha256:8ea2348b068a9544dae7317b4f3aafcdc032df1647bb7d768a05a5cad1a7683f
ARG RUNTIME_IMAGE=alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f

FROM ${NODE_IMAGE} AS web-builder
WORKDIR /src/web
RUN npm install --global pnpm@11.10.0
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml web/nx.json web/tsconfig.base.json ./
RUN pnpm install --frozen-lockfile
COPY web/apps ./apps
COPY web/libs ./libs
RUN pnpm exec nx build checkout --configuration production --skip-nx-cache

FROM ${GO_IMAGE} AS builder
WORKDIR /src
RUN apk add --no-cache ca-certificates git
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/billmesh ./cmd/billmesh

FROM builder AS tester
RUN apk add --no-cache build-base
ENV CGO_ENABLED=1

FROM ${RUNTIME_IMAGE} AS runtime
ARG APP_VERSION=unknown
ARG APP_REVISION=unknown
ARG APP_CREATED=unknown
ARG APP_SOURCE=unknown
LABEL org.opencontainers.image.title="Billmesh Runtime" \
      org.opencontainers.image.version="${APP_VERSION}" \
      org.opencontainers.image.revision="${APP_REVISION}" \
      org.opencontainers.image.created="${APP_CREATED}" \
      org.opencontainers.image.source="${APP_SOURCE}"
RUN apk add --no-cache \
      'busybox>=1.37.0-r21' \
      'busybox-binsh>=1.37.0-r21' \
      ca-certificates \
      'libcrypto3>=3.5.10-r0' \
      'libssl3>=3.5.10-r0' \
      'ssl_client>=1.37.0-r21' \
      'zlib>=1.4-r0' \
    && addgroup -S -g 10001 billmesh \
    && adduser -S -D -H -u 10001 -G billmesh billmesh
WORKDIR /app
COPY --from=builder /out/billmesh /app/billmesh
COPY --from=web-builder /src/web/dist/apps/checkout/browser /app/checkout
ENV CHECKOUT_STATIC_DIR=/app/checkout \
    CHECKOUT_ASSET_ORIGIN=https://assets.billme.sh \
    CHECKOUT_RELEASE_ID=${APP_REVISION}
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/app/billmesh"]
