"""Build the native options page and keep stable ranks across provider reloads."""

import re
from collections import Counter

from music_assistant_models.config_entries import ConfigEntry
from music_assistant_models.enums import ConfigEntryType, MediaType, ProviderType
from music_assistant_models.errors import ActionUnavailable

PRIORITY = "album_priority"
RESET = "alphabetical"
UP = "up:"


def album_sources(providers):
    """Key by account, not service name. Source names can change or repeat."""
    return {
        p.instance_id: p.name
        for p in providers
        if p.type == ProviderType.MUSIC and MediaType.ALBUM in p.supported_media_types
    }


def alphabetical(names: dict[str, str]) -> list[str]:
    return sorted(names, key=lambda key: (names[key].casefold(), key))


def reconcile(saved: str, names: dict[str, str], configured: dict) -> list[str]:
    """Keep offline accounts in place and append newly discovered album sources."""
    ordered = {}
    # Existing settings may contain service domains. Expand them into stable instance IDs.
    for token in re.split(r"[,，\s]+", saved):
        if not token:
            continue
        if token in configured:
            ordered[token] = None
        else:
            for key, config in configured.items():
                if config["domain"] == token.casefold():
                    ordered[key] = None
    ordered.update(dict.fromkeys(alphabetical(names)))
    return list(ordered)


def reorder(order: list[str], names: dict[str, str], action: str) -> list[str]:
    """Move visible accounts only, leaving temporarily offline slots untouched."""
    visible = [key for key in order if key in names]
    if action == RESET:
        visible = alphabetical(names)
    elif action.startswith(UP) and (key := action.removeprefix(UP)) in visible:
        index = visible.index(key)
        if index:
            visible[index - 1], visible[index] = visible[index], visible[index - 1]
    else:
        raise ActionUnavailable("音乐源已变化，请重新打开设置。")
    updated = iter(visible)
    return [next(updated) if key in names else key for key in order]


def entries(order: list[str], names: dict[str, str]) -> tuple[ConfigEntry, ...]:
    rows = [
        ConfigEntry(
            key=PRIORITY,
            type=ConfigEntryType.STRING,
            hidden=True,
            required=False,
            default_value="",
            value=",".join(order),
        ),
        ConfigEntry(
            key="priority_heading",
            type=ConfigEntryType.DIVIDER,
            label="专辑音乐源优先级",
            required=False,
        ),
    ]
    counts = Counter(names.values())
    visible = [key for key in order if key in names]
    if not visible:
        rows.append(
            ConfigEntry(
                key="no_sources",
                type=ConfigEntryType.LABEL,
                required=False,
                label="暂无可用的专辑音乐源，添加后会自动显示。",
            )
        )
    for position, key in enumerate(visible, 1):
        name = names[key]
        if counts[name] > 1:
            name = f"{name} ({key})"
        label = f"{position}.  {name}"
        if position == 1:
            rows.append(
                ConfigEntry(
                    key="first", type=ConfigEntryType.LABEL, required=False, label=f"{label}  ·  首选"
                )
            )
        else:
            rows.append(
                ConfigEntry(
                    key=f"rank_{position}",
                    type=ConfigEntryType.ACTION,
                    label=f"{label}    ↑ 上移",
                    action=UP + key,
                    required=False,
                )
            )
    if len(visible) > 1:
        rows.append(
            ConfigEntry(
                key=RESET,
                type=ConfigEntryType.ACTION,
                action=RESET,
                label="按名称重新排序",
                required=False,
                description="调整立即生效。新增音乐源自动排在末尾。",
            )
        )
    return tuple(rows)
