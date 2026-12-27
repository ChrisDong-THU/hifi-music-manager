"""Music Assistant entry point for Source Selector."""


async def setup(mass, manifest, config):
    from .plugin import SourceSelector

    return SourceSelector(mass, manifest, config)
