#!/bin/sh
# Zephyr HiFi Kit — CI-only apt-get wrapper that retries whole transactions.
#
# Acquire::Retries only refetches individual files, so it does not cover the two
# ways the audio jobs actually lose a runner: a mirror that answers the index or
# a .deb request with a 502, and unattended-upgrades still holding the dpkg lock
# when the job starts. Both make apt-get exit 100 on the install step alone, with
# every compile/test gate in the same run green. Re-running the whole call is what
# clears that window.
#
#   sh scripts/ci-apt.sh apt-get update
#   sh scripts/ci-apt.sh apt-get -o Acquire::Retries=5 install -y libflac-dev
set -eu

if [ "${1:-}" != "apt-get" ]; then
  echo "usage: sh scripts/ci-apt.sh apt-get <options...>" >&2
  exit 2
fi

ATTEMPTS="${APT_RETRY_ATTEMPTS:-3}"
WAIT="${APT_RETRY_WAIT:-15}"

i=1
while :; do
  if sudo "$@"; then
    exit 0
  fi
  if [ "$i" -ge "$ATTEMPTS" ]; then
    echo "apt-get failed $i times in a row; giving up" >&2
    exit 1
  fi
  echo "apt-get attempt $i/$ATTEMPTS failed; retrying in $((i * WAIT))s" >&2
  sleep $((i * WAIT))
  i=$((i + 1))
done
