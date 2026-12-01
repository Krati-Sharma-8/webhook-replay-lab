#!/bin/sh
set -eu
: "${SIGNING_SECRET:?load the local .env created by make init}"
base=${BASE_URL:-http://127.0.0.1:8080}
jar=$(mktemp)
trap 'rm -f "$jar"' EXIT
curl -fsS -X POST -c "$jar" "$base/api/session" >/dev/null
body='{"id":"store-event-101","type":"order.created","order":"ORD-101"}'
# Read the secret from the environment and sign exactly the bytes sent by curl.
sig=$(printf %s "$body" | python3 -c 'import os,hmac,sys;print(hmac.digest(os.environ["SIGNING_SECRET"].encode(),sys.stdin.buffer.read(),"sha256").hex())')
curl -isS -b "$jar" -H "X-Store-Signature: sha256=$sig" -H 'Content-Type: application/json' --data-binary "$body" "$base/api/ingest"
