"""Local Music Assistant plugin entry point."""


async def setup(mass, manifest, config):
    from .provider import NetworkGuard
    return NetworkGuard(mass, manifest, config)
