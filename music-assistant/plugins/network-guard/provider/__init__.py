"""Local Music Assistant plugin entry point."""


async def setup(mass, manifest, config):
    from .plugin import NetworkGuard

    return NetworkGuard(mass, manifest, config)
