"""Local Music Assistant plugin entry point."""


async def setup(mass, manifest, config):
    from .provider import TidalGuard
    return TidalGuard(mass, manifest, config)
