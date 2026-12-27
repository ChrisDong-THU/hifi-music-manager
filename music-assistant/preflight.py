"""Exercise the installed adapter and worker in an isolated Music Assistant image."""

import asyncio
import json
from pathlib import Path
from types import SimpleNamespace

import aiohttp
import music_assistant.providers as providers
from music_assistant.providers.tidal.streaming import TidalStreamingManager
from music_assistant_models.config_entries import ProviderConfig
from music_assistant_models.provider import ProviderManifest
from yarl import URL

from tidal_guard import setup
from tidal_guard.provider import compatible


async def check_routes(provider, archive):
    async def inspect_proxy(request):
        return request.proxy

    for target, expected in (
        ("zh.wikipedia.org", True),
        ("www.wikidata.org", True),
        ("p3.music.126.net", False),
        ("nano.local", False),
        ("audio.tidal.com", False),
        ("wikipedia.org.example.com", False),
        ("archive.org/download/other", False),
        ("archive.org/download/mbid-test/a.jpg", archive),
        ("coverartarchive.org", archive),
    ):
        request = aiohttp.ClientRequest("GET", URL("https://" + target))
        result = await provider.metadata_middleware(request, inspect_proxy)
        if bool(result) != expected:
            raise SystemExit(f"Unexpected metadata route for {target}")
    explicit = URL("http://127.0.0.1:3128")
    request = aiohttp.ClientRequest("GET", URL("https://zh.wikipedia.org/"), proxy=explicit)
    if await provider.metadata_middleware(request, inspect_proxy) != explicit:
        raise SystemExit("Existing proxy was overwritten")


async def check_worker(mass, manifest, config, audio, metadata, archive):
    config.update({
        "tidal_enabled": audio,
        "metadata_enabled": metadata,
        "archive_enabled": archive,
    })
    config.validate()
    provider = await setup(mass, manifest, config)
    sessions = (mass.http_session, mass.http_session_no_ssl)
    try:
        await provider.handle_async_init()
        async with mass.http_session.get("http://127.0.0.1:8098/api/status") as response:
            response.raise_for_status()
            state = await response.json()
        if not state["ready"] or state["requiredSuccesses"] != 4 or provider.session.timeout.total != 10.5:
            raise SystemExit("Worker failed options check")
        if (state["metadata"]["enabled"] != metadata or state["tidalDisabled"] == audio
                or bool(provider.hooks) != audio
                or any(len(session._middlewares) != int(metadata) for session in sessions)):
            raise SystemExit("Proxy switches are not independent")
        if metadata:
            await check_routes(provider, archive)
    finally:
        await provider.unload()
    if (provider.process.returncode or any(session._middlewares for session in sessions)
            or not all(compatible(TidalStreamingManager))):
        raise SystemExit("Worker failed shutdown or hook restoration")


async def preflight():
    if not all(compatible(TidalStreamingManager)):
        raise SystemExit("Unsupported Music Assistant Tidal interface")
    target = Path(next(iter(providers.__path__))) / "tidal_guard"
    if target.exists():
        raise SystemExit("Provider name already in use")
    path = Path(__file__).parent / "tidal_guard" / "manifest.json"
    manifest = ProviderManifest.from_dict(json.loads(path.read_text()))
    raw = {"domain": manifest.domain, "instance_id": manifest.domain, "type": "plugin"}
    async with aiohttp.ClientSession() as session, aiohttp.ClientSession() as no_ssl:
        mass = SimpleNamespace(storage_path="/tmp", cache=None, http_session=session, http_session_no_ssl=no_ssl)
        provider = await setup(mass, manifest, ProviderConfig.parse((), raw))
        entries = await provider.get_config_entries()
        if not all(entry.to_dict().get("label") for entry in entries):
            raise SystemExit("Missing option labels")
        if [e.key for e in entries if e.type.value == "secure_string"] != ["proxy"]:
            raise SystemExit("Expected one shared proxy address")
        if any(not e.label.startswith("代理") for e in entries if e.type.value == "boolean"):
            raise SystemExit("Inconsistent proxy switch labels")
        config = ProviderConfig.parse(entries, raw)
        config.update({"required_successes": 4, "timeout_ms": 3000, "listen": "127.0.0.1:8098"})
        for audio, metadata, archive in (
            (True, True, True),
            (True, False, True),
            (False, True, False),
            (False, False, False),
        ):
            await check_worker(mass, manifest, config, audio, metadata, archive)
    return target


if __name__ == "__main__":
    print(asyncio.run(preflight()))
