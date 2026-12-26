#!/bin/sh
# Sample only the private fixture's guest. The caller owns this directory.
set -eu
case "$PWD" in /tmp/wf-preview-*) ;; *) exit 1 ;; esac
[ -S read.sock ] && [ "$(cat /proc/"$(cat pid)"/comm)" = preview ] || exit 1
# Bound both runtime and log growth if the host disappears.
i=0
while [ ! -e stop-watch ] && [ "$i" -lt 180 ]; do
  while read -r name value rest; do
    if [ "$name" = MemAvailable: ]; then
      echo "$value"
      break
    fi
  done </proc/meminfo
  i=$((i+1))
  sleep 1
done
