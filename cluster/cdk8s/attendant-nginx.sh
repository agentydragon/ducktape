#!/bin/sh
set -eu
umask 077
# ESO generates alphanumeric tokens. Fail closed on empty or unsafe substitutions.
for token in "$BILLING_TOKEN" "$FETCH_TOKEN"; do
  case "$token" in *[!A-Za-z0-9]*) exit 1 ;; esac
  test "${#token}" -ge 32
done
test "$BILLING_TOKEN" != "$FETCH_TOKEN"
envsubst '${BILLING_TOKEN} ${FETCH_TOKEN}' </config/nginx.conf.template >/tmp/nginx.conf
unset BILLING_TOKEN FETCH_TOKEN token
exec nginx -c /tmp/nginx.conf -g 'daemon off;'
