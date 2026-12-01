#!/bin/sh
set -eu
umask 077
if [ -e .env ]; then exit 0; fi
( set -C
  printf 'POSTGRES_PASSWORD=%s\nSIGNING_SECRET=%s\nCOOKIE_SECURE=false\n' "$(openssl rand -hex 24)" "$(openssl rand -hex 32)" > .env
)
