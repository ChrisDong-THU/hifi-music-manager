"""Exercise the image's real album handlers and queue resolver with synthetic sources."""

import logging
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock, patch

from music_assistant.controllers.music.media import base
from music_assistant.controllers.music.media import albums as album_module
from music_assistant.controllers.music.media.albums import AlbumsController
from music_assistant.controllers.player_queues.media_resolver import MediaResolver
from music_assistant.helpers.api import APICommandHandler
from music_assistant.helpers.uri import parse_uri
from music_assistant_models.config_entries import ProviderConfig
from music_assistant_models.enums import CoreState, EventType, MediaType, ProviderType
from music_assistant_models.errors import ActionUnavailable, MediaNotFoundError, SetupFailedError
from music_assistant_models.media_items import Album, ProviderMapping, Track

from provider import setup
from provider.priority import PRIORITY, RESET, UP


class TestMass:
    cache = None
    state = CoreState.RUNNING

    def __init__(self):
        self.command_handlers = {}
        self.sources = {}
        self.configured = {}
        self.saved = {}
        self.subscribe = Mock(return_value=Mock())
        self.config = SimpleNamespace(
            get_raw_core_config_value=lambda *args: args[-1],
            get={"providers": self.configured}.get,
            set_raw_provider_config_value=lambda instance, key, value, **kw: self.saved.update(
                {key: value}
            ),
            get_raw_provider_config_value=lambda instance, key: self.saved.get(key),
        )
        self.streams = SimpleNamespace(get_config_value=lambda *args, **kwargs: "best_quality")
        self.music = SimpleNamespace(
            albums=AlbumsController(self),
            providers=self.sources.values(),
            get_visible_provider=self.get_provider,
            resolve_visible_provider=self.get_provider,
        )

    def register_api_command(self, name, func, **kwargs):
        self.command_handlers[name] = APICommandHandler.parse(name, func, **kwargs)

    def get_provider(self, key, strict=False, **kwargs):
        return self.sources.get(key)

    @property
    def providers(self):
        return list(self.sources.values())

    def add(self, domain, instance=None):
        key = instance or domain + "--test"
        self.configured[key] = {"domain": domain}
        source = SimpleNamespace(
            type=ProviderType.MUSIC,
            domain=domain,
            name=domain,
            instance_id=key,
            available=True,
            is_streaming_provider=domain != "webdav",
            supported_media_types={MediaType.ALBUM},
        )
        self.sources[key] = source
        return source


def mapping(provider, item_id):
    return ProviderMapping(
        provider_domain=provider.domain,
        provider_instance=provider.instance_id,
        item_id=item_id,
        available=True,
    )


async def uncached(mass, listing, uri, assemble, **kwargs):
    return (await assemble()).items


async def make_plugin(mass, manifest, saved=""):
    raw = {
        "domain": manifest.domain,
        "instance_id": manifest.domain,
        "type": "plugin",
        "values": {PRIORITY: saved},
    }
    plugin = await setup(mass, manifest, ProviderConfig.parse((), raw))
    plugin.config = ProviderConfig.parse(await plugin.get_config_entries(), raw)
    plugin.config.validate()
    return plugin


async def check_priority(manifest):
    mass = TestMass()
    mass.state = CoreState.STARTING
    mass.add("webdav")
    plugin = await make_plugin(mass, manifest)
    await plugin.handle_async_init()
    sync, events = mass.subscribe.call_args.args
    assert EventType.PROVIDERS_UPDATED in events and EventType.CORE_STATE_UPDATED in events
    try:
        mass.add("tidal").name = "TIDAL"
        mass.add("radio").supported_media_types.clear()
        await sync(None)
        assert not mass.saved
        mass.state = CoreState.RUNNING
        await sync(None)
        assert list(plugin.ranks) == ["tidal--test", "webdav--test"]
        mass.add("apple").name = "Apple"
        await sync(None)
        assert list(plugin.ranks)[-1] == "apple--test"
        rows = await plugin.handle_config_action(UP + "webdav--test")
        assert list(plugin.ranks) == ["webdav--test", "tidal--test", "apple--test"]
        assert any("webdav" in row.label and "首选" in row.label for row in rows if row.label)
        assert rows[0].hidden and rows[0].value == mass.saved[PRIORITY]
        offline = mass.sources.pop("tidal--test")
        await sync(None)
        assert list(plugin.ranks)[1] == "tidal--test"
        try:
            await plugin.handle_config_action(UP + "tidal--test")
        except ActionUnavailable:
            pass
        else:
            raise AssertionError("Stale action changed the order")
        mass.sources[offline.instance_id] = offline
        mass.add("tidal", "tidal--second").name = "TIDAL"
        await sync(None)
        assert list(plugin.ranks)[-1] == "tidal--second"
        rows = await plugin.handle_config_action(RESET)
        assert list(plugin.ranks) == ["apple--test", "tidal--second", "tidal--test", "webdav--test"]
        assert any("tidal--second" in row.label for row in rows if row.label)
        del mass.configured["apple--test"], mass.sources["apple--test"]
        await sync(None)
        assert "apple--test" not in plugin.ranks
    finally:
        await plugin.unload()
    mass.subscribe.return_value.assert_called_once_with()
    restored = await make_plugin(mass, manifest, mass.saved[PRIORITY])
    await restored.handle_async_init()
    try:
        assert restored.ranks == plugin.ranks
    finally:
        await restored.unload()


@patch.object(album_module, "cached_listing", uncached)
async def check(manifest):
    await check_priority(manifest)
    mass = TestMass()
    albums = mass.music.albums
    tracks = {}
    copies = set()
    for name in ("tidal", "neteasecloudmusic", "webdav"):
        p = mass.add(name)
        copies.add(mapping(p, name + "-album"))
        tracks[p.instance_id] = [
            Track(
                name=f"Song {i}",
                item_id=str(i),
                provider=p.instance_id,
                track_number=i,
                provider_mappings={mapping(p, str(i))},
            )
            for i in range(1, 18)
        ]
        p.get_album_tracks = AsyncMock(return_value=tracks[p.instance_id])
    library = Album(item_id="18", name="Synthetic", provider="library", provider_mappings=copies)
    native = Album(
        item_id="other",
        name="Other edition",
        provider="tidal--test",
        provider_mappings={mapping(mass.sources["tidal--test"], "other")},
    )
    albums.get_visible_library_item_by_prov_id = AsyncMock(return_value=library)
    albums.get_provider_item = AsyncMock(return_value=library)

    plugin = await make_plugin(mass, manifest, "TIDAL，webdav, tidal, neteasecloudmusic")
    handlers = mass.command_handlers
    before = {key: h.target for key, h in handlers.items()}
    await plugin.handle_async_init()
    try:
        assert list(plugin.ranks) == ["tidal--test", "webdav--test", "neteasecloudmusic--test"]
        assert albums.tracks == before["music/albums/album_tracks"]
        versions = handlers["music/albums/album_versions"].target
        with patch.object(base, "cached_listing", AsyncMock(return_value=[native])):
            items = await versions("18", "library")
            assert [a.item_id for a in items] == [
                "tidal-album",
                "webdav-album",
                "neteasecloudmusic-album",
                "other",
            ]
            assert (await versions("18", "library", limit=1, offset=1))[0].uri == items[1].uri
            assert library.uri == "library://album/18" and len(library.provider_mappings) == 3
            mass.sources["tidal--test"].available = False
            assert (await versions("18", "library"))[0].provider == "webdav--test"
            mass.sources["tidal--test"].available = True
            hidden = mass.sources.pop("webdav--test")
            assert len(await versions("18", "library")) == 3
            mass.sources[hidden.instance_id] = hidden
            assert all(
                a.uri != items[0].uri for a in await versions(items[0].item_id, items[0].provider)
            )
        selected = items[2]
        album = await handlers["music/albums/get"].target(
            item_id=selected.item_id,
            provider_instance_id_or_domain=selected.provider,
        )
        assert album.uri == "neteasecloudmusic--test://album/neteasecloudmusic-album"
        assert await parse_uri(album.uri) == (MediaType.ALBUM, album.provider, album.item_id)
        listing = handlers["music/albums/album_tracks"].target
        assert (await listing("18", "library", limit=1))[0].provider == "tidal--test"
        assert (await listing(album.item_id, album.provider, offset=1))[0].track_number == 2
        queues = SimpleNamespace(mass=mass, domain="player_queues", logger=logging.getLogger("check"))
        resolver = MediaResolver(queues)
        for item, source in ((library, "tidal--test"), (album, "neteasecloudmusic--test")):
            resolved = await resolver._resolve_album(item, None, None, None, None, None, False)
            assert len(resolved) == 17
            assert all(r.origin.provider_instance == source for r in resolved)
            assert [r.origin.item_id for r in resolved] == [str(i) for i in range(1, 18)]
        tracks["tidal--test"].clear()
        assert (await listing("18", "library"))[0].provider == "webdav--test"
        try:
            await listing(items[0].item_id, items[0].provider)
        except MediaNotFoundError:
            pass
        else:
            raise AssertionError("An explicit source was silently replaced")
        tracks["webdav--test"].clear()
        assert (await listing("18", "library"))[0].provider == "neteasecloudmusic--test"
        assert await plugin.selected(album.item_id, album.provider)
    finally:
        await plugin.unload()
    assert all(handlers[key].target is target for key, target in before.items())
    assert "playback_listing" not in vars(albums)
    with patch.object(albums, "playback_listing", AsyncMock()):
        try:
            await plugin.handle_async_init()
        except SetupFailedError:
            pass
        else:
            raise AssertionError("A conflicting hook was accepted")
