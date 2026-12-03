#!/bin/sh
set -eu

: "${CHECKOUT_API_BASE_URL:?CHECKOUT_API_BASE_URL is required}"
: "${CHECKOUT_ASSET_ORIGIN:=https://assets.billme.sh}"
: "${CHECKOUT_RELEASE_ID:?CHECKOUT_RELEASE_ID is required}"

case "$CHECKOUT_RELEASE_ID" in
  *[!A-Za-z0-9._-]*|'')
    echo 'CHECKOUT_RELEASE_ID contains unsupported characters' >&2
    exit 1
    ;;
esac
[ "${#CHECKOUT_RELEASE_ID}" -le 128 ] || {
  echo 'CHECKOUT_RELEASE_ID is longer than 128 characters' >&2
  exit 1
}

export CHECKOUT_API_BASE_URL CHECKOUT_ASSET_ORIGIN CHECKOUT_RELEASE_ID

envsubst '$CHECKOUT_API_BASE_URL $CHECKOUT_ASSET_ORIGIN $CHECKOUT_RELEASE_ID' \
  </usr/share/nginx/html/config/config.tpl.json \
  >/usr/share/nginx/html/config/config.json
