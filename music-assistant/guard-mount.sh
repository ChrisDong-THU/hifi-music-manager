#!/bin/sh
# Print a Docker --mount value only after the target MA image passes preflight.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
image=${1:?pass the target Music Assistant image or image ID}
test -x "$root/tidal_guard/network-guard" || { echo "Missing executable tidal_guard/network-guard" >&2; exit 1; }
target=$(docker run --rm --network none --entrypoint /app/venv/bin/python \
  --mount "type=bind,source=$root/tidal_guard,target=/guard/tidal_guard,readonly" \
  --mount "type=bind,source=$root/preflight.py,target=/guard/preflight.py,readonly" \
  "$image" -B /guard/preflight.py)
case "$target" in /*/music_assistant/providers/tidal_guard) ;; *) exit 1 ;; esac
printf 'type=bind,source=%s/tidal_guard,target=%s,readonly\n' "$root" "$target"
