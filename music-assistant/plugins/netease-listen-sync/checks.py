"""Exercise the target MA image's actual source dispatch with a fake NCM API."""

import asyncio
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

import aiohttp
from aiohttp import web
from aiohttp.test_utils import TestServer
import music_assistant.providers as providers
from music_assistant.controllers.player_queues.playback_tracker import PlaybackTrackerMixin
from music_assistant.models.music_provider import MusicProvider
from music_assistant.providers.neteasecloudmusic import NcmApiClient, NeteaseCloudMusicProvider
from music_assistant_models.config_entries import ProviderConfig
from music_assistant_models.enums import MediaType, PlaybackState
from music_assistant_models.errors import ResourceTemporarilyUnavailable, SetupFailedError
from music_assistant_models.playback_progress_report import MediaItemPlaybackProgressReport
from music_assistant_models.provider import ProviderManifest

from provider import plugin as adapter, setup
from provider.plugin import OTHER_PLUGIN


class TestMass:
    cache = None
    closing = False

    def __init__(self):
        self.sources = {}
        self.tasks = []

    def get_provider(self, key, return_unavailable=False):
        return self.sources.get(key)

    def create_task(self, coro):
        self.tasks.append(asyncio.create_task(coro))

    async def play(self, source, position, state, media_type=MediaType.TRACK):
        # Exactly the same library item regardless of the source MA actually used.
        item = SimpleNamespace(streamdetails=SimpleNamespace(provider=source, item_id="54321"))
        report = MediaItemPlaybackProgressReport(
            uri="library://track/42", media_type=media_type, name="Synthetic",
            player_id="speaker", seconds_played=position, duration=200,
            fully_played=False, is_playing=state == PlaybackState.PLAYING,
        )
        PlaybackTrackerMixin._report_to_streaming_provider(self, item, report, state)

    @property
    def mass(self):
        return self

    async def drain(self):
        await asyncio.gather(*self.tasks)
        self.tasks.clear()


def source(mass, cls, domain):
    path = Path(next(iter(providers.__path__))) / domain / "manifest.json"
    manifest = ProviderManifest.from_dict(json.loads(path.read_text()))
    raw = {"domain": domain, "instance_id": domain + "_test", "type": "music"}
    instance = cls(mass, manifest, ProviderConfig.parse((), raw))
    instance.available = True
    mass.sources[instance.instance_id] = instance
    return instance


async def check(manifest):
    assert manifest.builtin and manifest.allow_disable
    assert manifest.depends_on == "neteasecloudmusic"
    raw = {"domain": manifest.domain, "instance_id": manifest.domain, "type": "plugin"}
    mass = TestMass()
    ncm = source(mass, NeteaseCloudMusicProvider, "neteasecloudmusic")
    tidal = source(mass, MusicProvider, "tidal")
    webdav = source(mass, MusicProvider, "webdav")
    ncm._cookie = "synthetic"
    # Replace the cached album lookup, since this image has no MA data volume.
    ncm._get_track_album_id = AsyncMock(return_value="777")
    original = NeteaseCloudMusicProvider.on_playback_progress
    plugin = await setup(mass, manifest, ProviderConfig.parse((), raw))
    entries = await plugin.get_config_entries()
    for entry in entries:
        assert entry.to_dict()["label"]
    plugin.config = ProviderConfig.parse(entries, raw)
    assert plugin.config.get_value("mode") == "percent"
    assert plugin.config.get_value("percent") == 90
    plugin.config.update({"mode": "seconds", "seconds": 1})
    plugin.config.validate()
    mass.sources[OTHER_PLUGIN] = object()
    try:
        await plugin.handle_async_init()
    except SetupFailedError:
        pass
    else:
        raise AssertionError("duplicate reporter allowed")
    del mass.sources[OTHER_PLUGIN]
    await plugin.handle_async_init()
    try:
        await check_dispatch(mass, plugin, ncm, tidal, webdav)
        await check_retries(plugin, ncm)
    finally:
        await plugin.unload()
    assert NeteaseCloudMusicProvider.on_playback_progress is original
    assert plugin.process.returncode == 0


async def check_dispatch(mass, plugin, ncm, tidal, webdav):
    calls = []

    async def receive(request):
        body = await request.json()
        calls.append((request.method, request.query, request.headers.get("Cookie"), body))
        if body["id"] == "disconnect":
            request.transport.close()
        if body["id"] == "redirect":
            raise web.HTTPTemporaryRedirect(location="/scrobble")
        return web.json_response({"code": 200})

    app = web.Application()
    app.router.add_route("*", "/scrobble", receive)
    async with TestServer(app, host="127.0.0.1") as server, aiohttp.ClientSession() as session:
        mass.http_session = session
        ncm._client = NcmApiClient(session, str(server.make_url("/")))
        for provider in (webdav, tidal, ncm):
            await mass.play(provider.instance_id, 0, PlaybackState.PLAYING)
        await mass.drain()
        await asyncio.sleep(1.05)
        for provider in (webdav, tidal):
            await mass.play(provider.instance_id, 1, PlaybackState.IDLE)
        await mass.play(ncm.instance_id, 1, PlaybackState.IDLE, MediaType.RADIO)
        await mass.drain()
        assert not calls
        for state in (PlaybackState.PLAYING, PlaybackState.PLAYING, PlaybackState.IDLE):
            await mass.play(ncm.instance_id, 1, state)
        await mass.drain()
        ncm._get_track_album_id.assert_awaited_once_with("54321")
        assert len(calls) == 1
        method, query, cookie, body = calls[0]
        assert method == "POST" and set(query) == {"timestamp"} and cookie == "synthetic"
        assert body == {"id": "54321", "sourceid": "777", "time": "1", "cookie": cookie}
        with patch.object(plugin.logger, "warning") as warning:
            for track in ("disconnect", "redirect"):
                await plugin.report_listen(ncm, track, 1)
            assert warning.call_count == 2
        assert [call[3]["id"] for call in calls] == ["54321", "disconnect", "redirect"]


async def check_retries(plugin, ncm):
    assert adapter.RETRY_DELAYS == (3, 10)
    connect = aiohttp.ClientConnectorError(None, OSError("synthetic secret"))
    with (patch.object(adapter, "post_listen") as post,
          patch.object(adapter.asyncio, "sleep", new_callable=AsyncMock) as sleep,
          patch.object(plugin.logger, "warning") as warning):
        ncm._get_track_album_id = AsyncMock(side_effect=[ResourceTemporarilyUnavailable("busy"), "777"])
        post.side_effect = [connect, None]
        await plugin.report_listen(ncm, "54321", 100)
        assert ncm._get_track_album_id.await_count == post.await_count == 2
        assert [call.args[0] for call in sleep.await_args_list] == [3, 10]
        assert "synthetic secret" not in str(warning.call_args_list)
        ncm._get_track_album_id = AsyncMock(return_value="777")
        for error, count in ((connect, 3), (TimeoutError(), 1), (aiohttp.ServerDisconnectedError(), 1)):
            post.reset_mock()
            post.side_effect = error
            await plugin.report_listen(ncm, "54321", 100)
            assert post.await_count == count
        post.reset_mock()
        sleep.side_effect = lambda _: plugin.mass.sources.update({OTHER_PLUGIN: object()})
        post.side_effect = connect
        await plugin.report_listen(ncm, "54321", 100)
        assert post.await_count == 1
        del plugin.mass.sources[OTHER_PLUGIN]
