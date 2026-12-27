"""Music Assistant entry point for NetEase Listen Sync."""


async def setup(mass, manifest, config):
    from .plugin import ListenSync

    return ListenSync(mass, manifest, config)
