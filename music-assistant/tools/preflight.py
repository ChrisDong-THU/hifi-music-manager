"""Run a packaged plugin's checks in the target Music Assistant image."""

import asyncio
import json
import re
from pathlib import Path

import music_assistant.providers as providers
from music_assistant_models.provider import ProviderManifest

from checks import check


def main():
    if not __debug__:
        raise SystemExit("Preflight requires Python assertions")
    path = Path(__file__).parent / "provider" / "manifest.json"
    manifest = ProviderManifest.from_dict(json.loads(path.read_text(encoding="utf-8")))
    if not re.fullmatch(r"[a-z][a-z0-9_]*", manifest.domain):
        raise SystemExit("Invalid provider domain")
    target = Path(next(iter(providers.__path__))) / manifest.domain
    if target.exists() or target.is_symlink():
        raise SystemExit(f"Provider path already in use: {target}")
    asyncio.run(check(manifest))
    print(target)


if __name__ == "__main__":
    main()
