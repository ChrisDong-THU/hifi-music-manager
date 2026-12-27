"""Album-only source selection. Keep provider IDs real and library rows untouched."""

import inspect
from dataclasses import replace
from functools import wraps

from music_assistant.controllers.music.listing import apply_listing
from music_assistant.controllers.music.media.album_tracks import mapped_album_listing
from music_assistant.models.plugin import PluginProvider
from music_assistant_models.enums import CoreState, EventType, ListingType
from music_assistant_models.errors import MediaNotFoundError, MusicAssistantError, SetupFailedError

from . import priority

MISSING = object()


def card(album, mapping, provider):
    # Rebuild the URI too. Keeping library://album/... here loses the selection on play.
    return replace(
        album,
        provider=mapping.provider_instance,
        item_id=mapping.item_id,
        uri=None,
        provider_mappings={mapping},
        version=" · ".join(filter(None, (album.version, provider.name))),
    )


class SourceSelector(PluginProvider):
    unsubscribe = None

    @property
    def values_path(self):
        return f"providers/{self.instance_id}/values"

    async def get_config_entries(self):
        # MA also requests entries before handle_async_init, while sources are still loading.
        names = priority.source_names(self.mass.music.providers, display=True)
        return priority.entries(getattr(self, "ranks", ()), names)

    async def update_config(self, config, changed_keys):
        # MA persists the edited field first. Use the previous order to find its swap
        # partner and restore cleared or stale selections before the form refreshes.
        edits = {
            f"values/{key}": (index, key)
            for index, key in enumerate(priority.slots(self.ranks))
            if f"values/{key}" in changed_keys
        }
        await super().update_config(config, changed_keys - edits.keys())
        if not edits:
            return
        order = list(self.ranks)
        visible = priority.source_names(self.mass.music.providers)
        for index, key in edits.values():
            chosen = config.get_value(key)
            if order[index] in visible and chosen in visible and chosen in self.ranks:
                other = order.index(chosen)
                order[index], order[other] = order[other], order[index]
        self.set_order(order, immediate=True)

    async def handle_config_action(self, action):
        if action != priority.RESET:
            return await super().handle_config_action(action)
        names = priority.source_names(self.mass.music.providers)
        self.set_order(priority.reset_visible(self.ranks, names), immediate=True)
        return await self.get_config_entries()

    def set_order(self, order, *, immediate=False):
        # Write the entire permutation together. Keep unrelated MA settings intact.
        saved = self.mass.config.get(self.values_path, {})
        values = {
            k: v for k, v in saved.items() if k != priority.LEGACY_ORDER and not priority.is_slot(k)
        }
        fields = priority.slots(order)
        values.update(fields)
        if values != saved:
            self.mass.config.set(self.values_path, values, immediate=immediate)
        for key, source in fields.items():
            if key in self.config.values:
                self.config.values[key].value = source
        self.ranks = {key: index for index, key in enumerate(order)}

    async def sync_sources(self, event=None):
        # The initial sort must wait for all providers, regardless of their startup order.
        if self.unsubscribe and self.mass.state == CoreState.RUNNING:
            saved = self.mass.config.get(self.values_path, {})
            names = priority.source_names(self.mass.providers)
            order = priority.reconcile(saved, names, self.mass.config.get("providers", {}))
            if order != list(self.ranks) or priority.LEGACY_ORDER in saved:
                self.set_order(order)

    async def handle_async_init(self):
        self.ranks = {}
        self.albums = self.mass.music.albums
        self.changes = []
        try:
            self.install()
            self.unsubscribe = self.mass.subscribe(
                self.sync_sources, (EventType.CORE_STATE_UPDATED, EventType.PROVIDERS_UPDATED)
            )
            await self.sync_sources()
        except Exception as exc:
            self.restore()
            raise SetupFailedError("专辑接口不兼容或已被接管，已保留原生选源。") from exc

    def install(self):
        # API handlers retain the bound methods captured at controller startup.
        # Replace only their targets, preserving authentication, scopes and signatures.
        albums = self.albums
        commands = self.mass.command_handlers
        for name, args in {
            "get": "item_id provider_instance_id_or_domain allow_update_metadata recursive",
            "tracks": "item_id provider_instance_id_or_domain in_library_only search sort_field "
            "sort_direction limit offset favorite random_seed",
            "playback_listing": "item_id provider_instance_id_or_domain in_library_only "
            "sort_field sort_direction",
            "_cached_item_listing": "listing item_id provider_instance_id_or_domain assemble "
            "item_type narrowed_to",
        }.items():
            method = getattr(albums, name)
            if (
                not inspect.iscoroutinefunction(method)
                or name in vars(albums)
                or list(inspect.signature(method).parameters) != args.split()
            ):
                raise TypeError(name)
        for method, options in (
            (albums.get_visible_library_item_by_prov_id, {}),
            (albums.get_provider_item, {"allow_fallback": False, "strict_provider_instance": True}),
            (albums._cached_provider_album, {}),
        ):
            if not inspect.iscoroutinefunction(method):
                raise TypeError("album lookup")
            inspect.signature(method).bind("id", "instance", **options)
        inspect.signature(self.mass.music.get_visible_provider).bind("instance", strict=True)
        for key, method in (
            ("get", albums.get),
            ("album_tracks", albums.tracks),
            ("album_versions", albums.versions),
        ):
            if commands["music/albums/" + key].target != method:
                raise TypeError(key)
        for name, handler in (
            ("get", self.details),
            ("tracks", self.tracks),
            ("playback_listing", self.playback),
            ("_cached_item_listing", self.versions),
        ):
            original = getattr(albums, name)
            wrapper = self.wrap(original, handler)
            # Only the UI/API needs a preferred track list. Internal enumerations
            # (e.g. adding an artist) should continue to see the merged list.
            if name != "tracks":
                self.change(albums, name, wrapper)
            if name in ("get", "tracks"):
                for command in commands.values():
                    if command.target == original:
                        self.change(command, "target", wrapper)

    @staticmethod
    def wrap(original, handler):
        signature = inspect.signature(original)

        @wraps(original)
        async def dispatch(*args, **kwargs):
            bound = signature.bind(*args, **kwargs)
            bound.apply_defaults()
            return await handler(original, **bound.arguments)

        return dispatch

    def change(self, obj, name, value):
        previous = vars(obj).get(name, MISSING)
        setattr(obj, name, value)
        self.changes.append((obj, name, previous, value))

    def restore(self):
        if self.unsubscribe:
            self.unsubscribe()
            self.unsubscribe = None
        for obj, name, previous, installed in reversed(getattr(self, "changes", ())):
            if getattr(obj, name, MISSING) is installed:
                if previous is MISSING:
                    delattr(obj, name)
                else:
                    setattr(obj, name, previous)
        self.changes = []

    async def unload(self, is_removed=False):
        self.restore()
        await super().unload(is_removed)

    async def linked(self, item_id, source, *, exact=False):
        """Resolve visible copies, optionally restricting the result to a chosen account."""
        album = await self.albums.get_visible_library_item_by_prov_id(item_id, source)
        if not album or len(album.provider_mappings) < 2:
            return None, []
        choices = []
        for mapping in album.provider_mappings:
            requested = (mapping.provider_instance, mapping.item_id) == (source, item_id)
            if exact and not requested:
                continue
            provider = self.mass.music.get_visible_provider(mapping.provider_instance, strict=True)
            if mapping.available and provider and provider.available:
                choices.append((mapping, provider))
            elif requested:
                raise MediaNotFoundError("所选专辑来源不可用。")
        choices.sort(
            key=lambda pair: (
                self.ranks.get(pair[0].provider_instance, len(self.ranks)),
                pair[0].provider_instance,
                pair[0].item_id,
            )
        )
        return album, choices

    async def versions(self, original, listing, item_id, provider_instance_id_or_domain, **kwargs):
        # Add cards after the per-user cache and before MA searches, sorts and pages the list.
        source = provider_instance_id_or_domain
        native = await original(listing, item_id, source, **kwargs)
        if listing != ListingType.VERSIONS:
            return native
        album, choices = await self.linked(item_id, source)
        if not choices:
            return native
        cards = [
            card(album, m, p)
            for m, p in choices
            if (m.provider_instance, m.item_id) != (source, item_id)
        ]
        mapped = {m for m, _ in choices}
        return cards + [a for a in native if mapped.isdisjoint(a.provider_mappings)]

    async def details(self, original, item_id, provider_instance_id_or_domain, **kwargs):
        source = provider_instance_id_or_domain
        if source != "library":
            _, choices = await self.linked(item_id, source, exact=True)
            if choices:
                full = await self.albums.get_provider_item(
                    item_id, source, allow_fallback=False, strict_provider_instance=True
                )
                return card(full, *choices[0])
        return await original(item_id, source, **kwargs)

    async def selected(self, item_id, source):
        auto = source == "library"
        if auto and not self.ranks:
            return None
        _, choices = await self.linked(item_id, source, exact=not auto)
        for mapping, provider in choices:
            try:
                tracks = await self.albums._cached_provider_album(mapping.item_id, provider.instance_id)
            except (MusicAssistantError, OSError):
                if not auto:
                    raise
                continue
            # A selection applies to one album only. Never mutate cached tracks or
            # let a library track with extra mappings silently change the chosen source.
            selected = []
            for track in tracks:
                copies = {
                    m
                    for m in track.provider_mappings
                    if m.available and m.provider_instance == provider.instance_id
                }
                if copies:
                    selected.append(replace(track, provider_mappings=copies))
            if selected and (not auto or len(selected) == len(tracks)):
                return selected
            if not auto:
                raise MediaNotFoundError("所选来源没有可播放的专辑曲目。")
        return None

    async def tracks(self, original, item_id, provider_instance_id_or_domain, **kwargs):
        source = provider_instance_id_or_domain
        if not kwargs["in_library_only"] and kwargs["favorite"] is None:
            if tracks := await self.selected(item_id, source):
                options = {k: v for k, v in kwargs.items() if k not in ("favorite", "in_library_only")}
                return apply_listing(tracks, ListingType.ALBUM_TRACKS, **options)
        return await original(item_id, source, **kwargs)

    async def playback(self, original, item_id, provider_instance_id_or_domain, **kwargs):
        source = provider_instance_id_or_domain
        if not kwargs["in_library_only"] or source != "library":
            if tracks := await self.selected(item_id, source):
                ordered = apply_listing(
                    tracks,
                    ListingType.ALBUM_TRACKS,
                    sort_field=kwargs["sort_field"],
                    sort_direction=kwargs["sort_direction"],
                )
                return mapped_album_listing(ordered)
        return await original(item_id, source, **kwargs)
