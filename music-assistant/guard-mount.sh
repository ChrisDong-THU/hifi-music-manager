#!/bin/sh
# Print a Docker --mount value only after the target MA image passes preflight.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
image=${1:?pass the target Music Assistant image or image ID}
test -x "$root/tidal_guard/tidal-guard" || { echo "Missing executable tidal_guard/tidal-guard" >&2; exit 1; }
target=$(docker run --rm -i --network none --entrypoint /app/venv/bin/python \
  --mount "type=bind,source=$root/tidal_guard,target=/guard/tidal_guard,readonly" \
  "$image" -B - <<'PY'
import asyncio, json, sys, urllib.request
from types import SimpleNamespace
from music_assistant_models.config_entries import ProviderConfig
from music_assistant_models.provider import ProviderManifest
from pathlib import Path
import music_assistant.providers as providers
from music_assistant.providers.tidal.streaming import TidalStreamingManager
sys.path.insert(0, "/guard")
from tidal_guard import setup
from tidal_guard.provider import compatible
if not all(compatible(TidalStreamingManager)):
    raise SystemExit("Unsupported Music Assistant Tidal interface")
target = Path(next(iter(providers.__path__))) / "tidal_guard"
if target.exists():
    raise SystemExit("Provider name already in use")
async def preflight():
    manifest = ProviderManifest.from_dict(json.loads(Path("/guard/tidal_guard/manifest.json").read_text()))
    mass = SimpleNamespace(storage_path="/tmp", cache=None)
    raw = {"domain": manifest.domain, "instance_id": manifest.domain, "type": "plugin"}
    provider = await setup(mass, manifest, ProviderConfig.parse((), raw))
    entries = await provider.get_config_entries()
    if not all(entry.to_dict().get("label") for entry in entries):
        raise SystemExit("Missing option labels")
    config = ProviderConfig.parse(entries, raw)
    config.update({"required_successes": 4, "timeout_ms": 3000, "listen": "127.0.0.1:8098"})
    config.validate()
    provider.config = config
    try:
        await provider.handle_async_init()
        with urllib.request.urlopen("http://127.0.0.1:8098/api/status", timeout=5) as res:
            state = json.load(res)
        if not state["ready"] or state["requiredSuccesses"] != 4 or provider.session.timeout.total != 10.5:
            raise SystemExit("Worker failed options check")
    finally:
        await provider.unload()
    if provider.process.returncode or not all(compatible(TidalStreamingManager)):
        raise SystemExit("Worker failed shutdown or hook restoration")

asyncio.run(preflight())
print(target)
PY
)
case "$target" in /*/music_assistant/providers/tidal_guard) ;; *) exit 1 ;; esac
printf 'type=bind,source=%s/tidal_guard,target=%s,readonly\n' "$root" "$target"
