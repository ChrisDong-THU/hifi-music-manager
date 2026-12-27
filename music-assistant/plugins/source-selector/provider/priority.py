"""Native Music Assistant controls for ordering album sources."""

from collections import Counter
from collections.abc import Iterable, Mapping

from music_assistant_models.config_entries import ConfigEntry, ConfigValueOption
from music_assistant_models.enums import ConfigEntryType, MediaType, ProviderType

LEGACY_ORDER = "album_priority"
RANK_PREFIX = "rank_"
RESET = "alphabetical"
DEFAULT_NAMES = {
    ("tidal", "Tidal"): "TIDAL",
    ("neteasecloudmusic", "NetEase Cloud Music"): "网易云音乐",
    ("webdav", "WebDav Provider"): "WebDAV",
}


def source_names(providers, *, display=False) -> dict[str, str]:
    """Sort by MA's original names. Shorten standard labels only in the dropdowns."""
    names = {
        p.instance_id: DEFAULT_NAMES.get((p.domain, p.name), p.name) if display else p.name
        for p in providers
        if p.type == ProviderType.MUSIC and MediaType.ALBUM in p.supported_media_types
    }
    if not display:
        return names
    counts = Counter(names.values())
    return {key: name if counts[name] == 1 else f"{name} ({key})" for key, name in names.items()}


def alphabetical(names: dict[str, str]) -> list[str]:
    return sorted(names, key=lambda key: (names[key].casefold(), key))


def reset_visible(order: Iterable[str], names: dict[str, str]) -> list[str]:
    """Reorder only the slots this user can see."""
    result = list(order)
    visible = iter(alphabetical({key: names[key] for key in result if key in names}))
    return [next(visible) if key in names else key for key in result]


def slots(order: Iterable[str]) -> dict[str, str]:
    return {f"{RANK_PREFIX}{i}": source for i, source in enumerate(order, 1)}


def is_slot(key: str) -> bool:
    return key.startswith(RANK_PREFIX) and key.removeprefix(RANK_PREFIX).isdecimal()


def reconcile(values: Mapping, names: dict[str, str], configured: Mapping) -> list[str]:
    """Keep offline accounts in place and append newly discovered album sources."""
    keys = sorted(filter(is_slot, values), key=lambda k: int(k.removeprefix(RANK_PREFIX)))
    saved = [values[key] for key in keys]
    if not keys and isinstance(previous := values.get(LEGACY_ORDER), str):
        saved = [key.strip() for key in previous.split(",")]
    retained = (key for key in saved if isinstance(key, str) and key in configured)
    return list(dict.fromkeys([*retained, *alphabetical(names)]))


def entries(order: Iterable[str], names: dict[str, str]) -> tuple[ConfigEntry, ...]:
    # Preserve slot numbers when an account is temporarily unavailable.
    visible = [(slot, key) for slot, key in slots(order).items() if key in names]
    if not visible:
        return (
            ConfigEntry(
                key="no_sources",
                type=ConfigEntryType.LABEL,
                required=False,
                label="添加支持专辑的音乐源后，即可设置优先级。",
            ),
        )
    options = [ConfigValueOption(value=key, title=names[key]) for _, key in visible]
    multiple = len(visible) > 1
    rows = [
        ConfigEntry(
            key="priority_heading", type=ConfigEntryType.DIVIDER, label="专辑音源优先级", required=False
        )
    ]
    for index, (slot, key) in enumerate(visible):
        rows.append(
            ConfigEntry(
                key=slot,
                type=ConfigEntryType.STRING,
                label="首选音源" if index == 0 else f"备选音源 {index}",
                value=key,
                options=options,
                # The native clear button submits None. Let update_config restore the slot.
                required=False,
                immediate_apply=True,
                read_only=not multiple,
                description=(
                    "选择其他音源会交换两者的顺位，调整立即生效。" if index == 0 and multiple else None
                ),
            )
        )
    if multiple:
        rows.append(
            ConfigEntry(
                key=RESET, type=ConfigEntryType.ACTION, action=RESET, label="按名称排序", required=False
            )
        )
    return tuple(rows)
