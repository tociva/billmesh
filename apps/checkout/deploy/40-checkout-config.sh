#!/bin/sh
set -eu

: "${CHECKOUT_API_BASE_URL:?CHECKOUT_API_BASE_URL is required}"
: "${CHECKOUT_ASSET_ORIGIN:=https://assets.billme.sh}"
export CHECKOUT_API_BASE_URL CHECKOUT_ASSET_ORIGIN

envsubst '$CHECKOUT_API_BASE_URL $CHECKOUT_ASSET_ORIGIN' \
  </usr/share/nginx/html/config/config.tpl.json \
  >/usr/share/nginx/html/config/config.json
