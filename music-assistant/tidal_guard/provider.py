"""Music Assistant ABI adapter. The supervised Go worker owns all network policy."""
import asyncio
import inspect
import json
from functools import wraps
from pathlib import Path

import aiohttp
from music_assistant.models.plugin import PluginProvider
from music_assistant_models.config_entries import ConfigEntry
from music_assistant_models.enums import ConfigEntryType


def number(key, label, default, low, high, description, *, advanced=False):
    return ConfigEntry(
        key=key, type=ConfigEntryType.INTEGER, label=label, description=description,
        default_value=default, range=(low, high), advanced=advanced,
        validate=lambda value: str(value).isdecimal() and low <= int(value) <= high,
    )


def options():
    # MA annotates entries with their current values. Return fresh objects on each call.
    return (
        ConfigEntry(
            key="proxy", type=ConfigEntryType.SECURE_STRING, label="代理地址", required=False,
            description="支持 HTTP、HTTPS 和 SOCKS5。留空继承配置文件，默认 http://127.0.0.1:7890。"
                        "保存后会重新加载插件，建议先暂停播放。",
        ),
        number("hold_minutes", "代理保持时间（分钟）", 30, 1, 1440,
               "直连出错后使用代理的时长。到期后在播放时后台检测直连。"),
        number("recheck_minutes", "检测失败后等待（分钟）", 5, 1, 60,
               "直连检测失败后继续使用代理，等待指定时间再试。"),
        number("required_successes", "恢复直连所需的连续成功次数", 3, 1, 10,
               "后台检测连续成功达到此次数才恢复直连。"),
        number("fallback_seconds", "代理故障后等待（秒）", 30, 1, 300,
               "代理故障时暂用直连。期间直连也失败则立即重试代理。", advanced=True),
        number("timeout_ms", "单次取流超时（毫秒）", 5500, 1000, 15000,
               "单次请求的最长等待时间。过短可能导致频繁切换。", advanced=True),
        ConfigEntry(
            key="listen", type=ConfigEntryType.STRING, label="监控地址和端口",
            required=False, advanced=True,
            description="例如 192.168.1.2:8098。留空继承配置文件，默认自动选择私网 IPv4 和 8098 端口。",
        ),
        ConfigEntry(
            key="allow", type=ConfigEntryType.STRING, label="允许访问监控页的网段",
            required=False, advanced=True,
            description="例如 192.168.1.0/24，须包含监控地址。留空继承配置文件，默认同一 /24 网段。",
        ),
    )


def worker_options(config):
    values = {}
    for entry in options():
        value = config.get_value(entry.key)
        if isinstance(value, str):
            value = value.strip()
        if value is not None and value != "":
            values[entry.key] = value
    return json.dumps(values).encode() + b"\n"


def compatible(manager):
    def matches(name, args):
        method = getattr(manager, name, None)
        if not inspect.iscoroutinefunction(method) or getattr(method, "_guarded", False):
            return False
        try:
            return tuple(inspect.signature(method).parameters) == args
        except (TypeError, ValueError):
            return False

    return (matches("_fetch_dash_segment", ("self", "url", "name")),
            matches("get_stream_details", ("self", "item_id")))


class TidalGuard(PluginProvider):
    process = session = None

    async def get_config_entries(self):
        if self.process and self.process.returncode is not None:
            warning = ConfigEntry(
                key="worker_error", type=ConfigEntryType.LABEL,
                label="取流进程已停止，当前使用原生播放。请核对代理、监控地址、端口和网段后保存。",
            )
            return (warning, *options())
        return options()

    async def handle_async_init(self):
        self.hooks = {}
        try:
            from music_assistant.providers.tidal.streaming import TidalStreamingManager as manager
        except ImportError:
            manager = None
        dash, file = compatible(manager)
        flags = [flag for flag, ok in (("-dash", dash), ("-file", file)) if ok]
        payload = worker_options(self.config)
        self.process = await asyncio.create_subprocess_exec(
            str(Path(__file__).with_name("tidal-guard")), "-data", self.mass.storage_path,
            "-options", *flags, stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE,
        )
        try:
            self.process.stdin.write(payload)
            await self.process.stdin.drain()
            line = await asyncio.wait_for(self.process.stdout.readline(), 8)
            if not line:
                # MA only offers editable options on a loaded provider.
                await self.stop_worker()
                self.logger.error("Tidal Guard worker failed to start. Check the provider options.")
                return
            hello = json.loads(line)
            self.endpoint = hello["url"]
            self.session = aiohttp.ClientSession(
                headers={"Authorization": "Bearer " + hello["token"]}, trust_env=False,
                timeout=aiohttp.ClientTimeout(total=hello["timeout_ms"] / 1000))
            if dash:
                self.patch(manager, "_fetch_dash_segment", self.segment)
            if file:
                self.patch(manager, "get_stream_details", self.details)
            self.logger.info("Tidal Guard monitor on %s", hello["monitor"])
        except BaseException:
            await self.stop_worker()
            raise

    def patch(self, manager, name, callback):
        original = getattr(manager, name)

        @wraps(original)
        async def wrapped(instance, *args, **kwargs):
            if self.process.returncode is not None or self.session.closed:
                return await original(instance, *args, **kwargs)
            return await callback(original, instance, *args, **kwargs)

        wrapped._guarded = True
        self.hooks[name] = (manager, original, wrapped)
        setattr(manager, name, wrapped)

    async def send(self, operation, url):
        try:
            async with self.session.post(self.endpoint + "/" + operation, data=url.encode(),
                                         allow_redirects=False) as response:
                if response.status == 409:
                    return None
                response.raise_for_status()
                return await response.read()
        except aiohttp.ClientConnectorError:
            return None

    async def segment(self, original, instance, url, name):
        body = await self.send("init" if name == "init.mp4" else "segment", url)
        return await original(instance, url, name) if body is None else body

    async def details(self, original, instance, item_id):
        result = await original(instance, item_id)
        path = getattr(result, "path", None)
        if (isinstance(path, str) and path.startswith("https://") and "/tidal-dash/" not in path
                and not path.split("?")[0].endswith((".mpd", ".m3u8"))):
            if local := await self.send("register", path):
                result.path = local.decode()
        return result

    async def stop_worker(self):
        for name, (manager, original, wrapped) in getattr(self, "hooks", {}).items():
            if getattr(manager, name, None) is wrapped:
                setattr(manager, name, original)
        if self.session:
            await self.session.close()
        if self.process and self.process.returncode is None:
            self.process.stdin.close()
            try:
                await asyncio.wait_for(self.process.wait(), 3)
            except TimeoutError:
                self.process.kill()
                await self.process.wait()

    async def unload(self, is_removed=False):
        await self.stop_worker()
        await super().unload(is_removed)
