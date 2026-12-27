#!/bin/sh
# Print a Docker --mount value only after the target MA image passes preflight.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
image=${1:?pass the target Music Assistant image or image ID}
target=$(docker run --rm --network none --entrypoint /app/venv/bin/python \
  --mount "type=bind,source=$root/provider,target=/check/provider,readonly" \
  --mount "type=bind,source=$root/checks.py,target=/check/checks.py,readonly" \
  --mount "type=bind,source=$root/preflight.py,target=/check/preflight.py,readonly" \
  "$image" -B /check/preflight.py)
case "$target" in
  *[!a-zA-Z0-9_./-]*) exit 1 ;;
  /*/music_assistant/providers/*) ;;
  *) exit 1 ;;
esac
printf 'type=bind,source=%s/provider,target=%s,readonly\n' "$root" "$target"
