FROM node:22.14-alpine AS builder

WORKDIR /src
RUN npm install --global pnpm@11.10.0

COPY package.json pnpm-lock.yaml pnpm-workspace.yaml nx.json tsconfig.base.json ./
COPY apps/checkout ./apps/checkout

RUN pnpm install --frozen-lockfile
RUN pnpm exec nx build checkout --configuration production --skip-nx-cache

FROM nginx:1.27-alpine

ENV CHECKOUT_API_BASE_URL=https://api.billme.sh \
    CHECKOUT_ASSET_ORIGIN=https://assets.billme.sh \
    CHECKOUT_RELEASE_ID=local \
    NGINX_ENVSUBST_FILTER=CHECKOUT_

COPY apps/checkout/deploy/default.conf.template /etc/nginx/templates/default.conf.template
COPY apps/checkout/deploy/40-checkout-config.sh /docker-entrypoint.d/40-checkout-config.sh
COPY --from=builder /src/dist/apps/checkout/browser /usr/share/nginx/html

RUN chmod 0555 /docker-entrypoint.d/40-checkout-config.sh

EXPOSE 8080

HEALTHCHECK --interval=5s --timeout=3s --retries=12 \
  CMD wget -qO- http://127.0.0.1:8080/health.json >/dev/null || exit 1
