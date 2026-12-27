"""Bridge only the actual NetEase stream callback to the Go process."""

import asyncio
import inspect
import json
import time
from functools import wraps
from pathlib import Path

import aiohttp
from music_assistant.models.plugin import PluginProvider
from music_assistant.providers.neteasecloudmusic import NeteaseCloudMusicProvider
from music_assistant_models.config_entries import ConfigEntry, ConfigValueOption
from music_assistant_models.enums import ConfigEntryType, MediaType
from music_assistant_models.errors import ResourceTemporarilyUnavailable, SetupFailedError

OTHER_PLUGIN = "neteasecloudmusic_scrobble"
CONFLICT = "请先停用 NetEase Cloud Music Scrobbler，避免重复上报。"
RETRY_DELAYS = (3, 10)
POST_TIMEOUT = aiohttp.ClientTimeout(total=20)


async def post_listen(source, track_id, album_id, seconds) -> str | None:
    """Return a safe failure reason, or None when the API confirms the play."""
    # GET can be transparently replayed by aiohttp after a disconnect. The NCM
    # API accepts the same fields in a POST body and caches responses by URL.
    async with source.mass.http_session.post(
        source._client._base_url + "/scrobble",
        params={"timestamp": str(time.time_ns())},
        headers={"Cookie": source._cookie},
        json={"id": track_id, "sourceid": album_id, "time": str(seconds), "cookie": source._cookie},
        timeout=POST_TIMEOUT,
        allow_redirects=False,
    ) as response:
        if response.status != 200:
            return f"HTTP {response.status}"
        data = await response.json(content_type=None)
        code = data.get("code") if isinstance(data, dict) else None
        if code not in (200, "200"):
            return f"API {code}" if type(code) is int else "无有效确认"
    return None


def options():
    return (
        ConfigEntry(
            key="mode", type=ConfigEntryType.STRING, label="播放完成条件",
            default_value="percent",
            options=[
                ConfigValueOption("percent", title="按播放比例"),
                ConfigValueOption("seconds", title="按收听时长"),
                ConfigValueOption("either", title="满足任一条件"),
                ConfigValueOption("both", title="同时满足两项"),
            ],
            description="仅同步网易云实际提供音频的歌曲。收到满足条件的进度报告时上报一次。",
        ),
        ConfigEntry(
            key="percent", type=ConfigEntryType.INTEGER, label="播放比例（%）",
            default_value=90, range=(1, 100),
            description="按累计收听时长占歌曲总时长的比例判断。仅按时长判断时忽略。",
        ),
        ConfigEntry(
            key="seconds", type=ConfigEntryType.INTEGER, label="收听时长（秒）",
            default_value=180, range=(1, 3600),
            description="仅按比例判断时忽略。暂停和快进跳过的时间不计入收听时长。",
        ),
    )


class ListenSync(PluginProvider):
    process = None
    hook = None
    blocked = False

    async def get_config_entries(self):
        return options()

    async def handle_async_init(self):
        if self.mass.get_provider(OTHER_PLUGIN):
            raise SetupFailedError(CONFLICT)
        cls = NeteaseCloudMusicProvider
        original = getattr(cls, "on_playback_progress", None)
        if (not inspect.iscoroutinefunction(original)
                or tuple(inspect.signature(original).parameters) != ("self", "report", "prov_item_id", "state")
                or not inspect.iscoroutinefunction(getattr(cls, "_get_track_album_id", None))
                or getattr(original, "_listen_sync", False)):
            raise SetupFailedError("网易云播放回调不兼容或已被接管。")
        settings = {e.key: self.config.get_value(e.key, e.default_value) for e in options()}
        self.lock = asyncio.Lock()
        self.process = await asyncio.create_subprocess_exec(
            str(Path(__file__).with_name("netease-listen-sync")),
            stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE,
        )
        try:
            if await self.exchange(settings) != "ready":
                raise SetupFailedError("同步进程无法启动，请检查播放完成条件。")
            self.install(cls, original)
        except BaseException:
            await self.stop()
            raise

    def install(self, cls, original):
        # A generic playback event only has the library URI. MA sends this
        # callback to the exact instance named in the served StreamDetails.
        @wraps(original)
        async def progress(source, report, prov_item_id, state):
            await original(source, report, prov_item_id, state)
            if (self.hook is None or source.mass is not self.mass or source.unloading
                    or report.media_type != MediaType.TRACK or not report.player_id):
                return
            if self.mass.get_provider(OTHER_PLUGIN):
                if not self.blocked:
                    self.logger.warning(CONFLICT)
                    self.blocked = True
                return
            self.blocked = False
            await self.submit(source, report, prov_item_id, state)

        progress._listen_sync = True
        self.hook = (cls, vars(cls).get("on_playback_progress"), progress)
        cls.on_playback_progress = progress

    async def exchange(self, payload):
        # One pending request per pipe. Discard the worker if a reply could
        # belong to a cancelled request rather than to the next track.
        async with self.lock:
            if self.process.returncode is not None:
                raise RuntimeError("worker stopped")
            try:
                async with asyncio.timeout(3):
                    self.process.stdin.write(json.dumps(payload, allow_nan=False).encode() + b"\n")
                    await self.process.stdin.drain()
                    return json.loads(await self.process.stdout.readline())
            except BaseException:
                self.process.stdin.close()
                raise

    async def submit(self, source, report, track_id, state):
        try:
            seconds = await self.exchange({
                "source": source.domain, "instance": source.instance_id,
                "player": report.player_id, "track": track_id, "state": state.value,
                "position": report.seconds_played, "duration": report.duration,
            })
        except Exception:
            if self.hook is not None:
                self.unload_with_error("听歌同步进程异常，请重新加载插件。")
            return
        if type(seconds) is not int or seconds <= 0 or self.hook is None:
            return
        await self.report_listen(source, track_id, seconds)

    def can_report(self, source):
        return (self.hook is not None and not self.mass.closing and not source.unloading
                and not self.mass.get_provider(OTHER_PLUGIN))

    async def report_listen(self, source, track_id, seconds):
        # Go grants one claim per play. Only this coroutine owns its retries.
        album_id = None
        for attempt, delay in enumerate((*RETRY_DELAYS, None), 1):
            if not self.can_report(source):
                return
            start = time.monotonic()
            retry = False
            ready = None
            try:
                if album_id is None:
                    album_id = await source._get_track_album_id(track_id)
                    if not self.can_report(source):
                        return
                if not album_id:
                    reason = "缺少专辑 ID"
                else:
                    ready = time.monotonic()
                    reason = await post_listen(source, track_id, album_id, seconds)
            except Exception as err:
                reason = type(err).__name__
                if isinstance(err, ResourceTemporarilyUnavailable) and err.__cause__:
                    reason = type(err.__cause__).__name__
                if ready is None:
                    retry = isinstance(err, (ResourceTemporarilyUnavailable, TimeoutError,
                                             aiohttp.ClientConnectionError))
                else:
                    # Only connection establishment errors prove nothing was sent.
                    retry = (isinstance(err, aiohttp.ClientConnectorError)
                             and not isinstance(err, aiohttp.ClientSSLError))
            # Never log exception text, response bodies, URLs or credentials.
            end = time.monotonic()
            split = ready if ready is not None else end
            detail = (f"歌曲={track_id} 收听={seconds}s 尝试={attempt} "
                      f"专辑={split - start:.3f}s 提交={end - split:.3f}s")
            if reason is None:
                self.logger.info("网易云听歌记录接口已确认 %s", detail)
                return
            if not retry or delay is None:
                result = "结果未知" if ready is not None and not retry else "未提交"
                self.logger.warning("网易云听歌记录%s %s 原因=%s", result, detail, reason)
                return
            self.logger.warning("网易云听歌记录将在 %ds 后重试 %s 原因=%s", delay, detail, reason)
            await asyncio.sleep(delay)

    async def stop(self):
        if self.hook is not None:
            cls, previous, installed = self.hook
            self.hook = None
            if cls.on_playback_progress is installed:
                if previous is None:
                    del cls.on_playback_progress
                else:
                    cls.on_playback_progress = previous
        if self.process and self.process.returncode is None:
            self.process.stdin.close()
            try:
                await asyncio.wait_for(self.process.wait(), 3)
            except TimeoutError:
                self.process.kill()
                await self.process.wait()

    async def unload(self, is_removed=False):
        await self.stop()
        await super().unload(is_removed)
