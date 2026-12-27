# Network Guard

Music Assistant 的本地插件，适合使用 host 网络的 Linux Docker 部署。Go 进程负责元数据代理、Tidal 取流、重试、计时、流量统计和网页。Python 适配层接入 Music Assistant 的共享 HTTP 会话和 Tidal 接口。插件不修改镜像、播放器配置或音乐库。

插件在 Music Assistant 中的内部标识为 `tidal_guard`，每台服务器只安装一个实例。

## 在 Music Assistant 中设置

打开 **设置 → 提供者 → Network Guard → 选项**。保存会重载插件并使已发出的本地播放链接失效，建议先暂停播放。高级选项中可调整代理故障等待、取流超时和监控网络。已保存的代理截止时间会沿用，新时长从下一次对应的切换或检测开始生效。

| 选项 | 默认值 | 可选范围 |
| --- | --- | --- |
| 代理地址 | `http://127.0.0.1:7890` | 所有代理功能共用，支持 HTTP、HTTPS、SOCKS5，按密码字段保存 |
| 代理 Tidal 音频 | 开启 | 直连失败时切换到代理，关闭时使用原生播放 |
| 代理元数据 | 开启 | Wikipedia、Wikidata |
| 代理封面档案馆 | 开启 | 仅在「代理元数据」开启时生效 |
| 代理保持时间 | 30 分钟 | 1 至 1440 分钟 |
| 检测失败后等待 | 5 分钟 | 1 至 60 分钟 |
| 恢复直连所需的连续成功次数 | 3 次 | 1 至 10 次 |
| 代理故障后等待 | 30 秒 | 1 至 300 秒 |
| 单次取流超时 | 5500 毫秒 | 1000 至 15000 毫秒 |
| 监控地址和端口 | 自动选择地址，端口 8098 | 本机私网或回环 IPv4 和端口 |
| 允许访问监控页的网段 | 同一 `/24` | 包含监控地址的私网或回环 IPv4 网段 |

所有设置由 Music Assistant 管理。代理地址、监控地址和网段留空时使用默认值。选项通过子进程的标准输入传递。代理地址或监听配置无效、端口被占用时，插件保留原生播放，在选项页显示提示。修正后重新保存即可。

## 元数据分流

只对共享 HTTP 会话中匹配目标的 HTTPS GET 和 HEAD 请求指定代理。每次重定向重新判断，已显式使用其他代理的请求保持原样。除 Wikipedia 和 Wikidata 外，可选代理 Cover Art Archive 以及 archive.org 下路径含 `/mbid-` 的封面资源。网易云、WebDAV、其他音乐源和无关请求不受影响。代理软件的出口仍由其规则决定。

适配层使用 aiohttp 客户端中间件，沿用 MA 原有的请求、证书策略和重试逻辑。Go 只在回环端口接受带临时凭据、目标属于允许域且端口为 443 的 CONNECT 请求。元数据代理不可用时由 MA 按原有规则处理请求失败。

监控看板仅展示 Tidal 音频的带宽、流量和线路状态。元数据请求独立计数，状态接口的 `metadata` 字段报告开关、协议、活动连接、累计连接和失败数。关闭音频时 `tidalDisabled` 为 true。

## 默认设置下的播放行为

- 默认直连。连接失败、超时、响应截断、HTTP 408 或 5xx 时，切到代理并重试当前分段或文件块。用户取消、证书校验失败以及 401、403、404、429 等响应不会开启代理。只处理已交给插件的 Tidal 音频请求，登录、曲库、其他来源和设备连接不变。
- DASH 按完整分段读取，上限 16 MiB。普通文件按 512 KiB 请求 Range，校验完整后交给播放器。HEAD 请求仅向上游读取一个字节以获得文件大小。单次尝试最多 5.5 秒，每个请求最多尝试三次，两条线路交替使用。两条线路都不可用、播放器缓冲耗尽或上游拒绝请求时，仍可能中断或跳歌。
- 代理优先维持 30 分钟。到期后继续使用代理供流。每次代理成功返回至少 64 KiB 的音频块后，后台最多并发一个直连请求，重复读取同一块。检测限时为代理取块耗时的 1.25 倍，最短 0.5 秒，最长 2 秒。连续三次按时收到相同长度的数据才切回直连，失败则保持代理，五分钟后再检测。空闲时不主动取流。检测流量计入直连统计。代理网络异常时临时改用直连 30 秒，期间直连若也失败，立即重试代理。
- 恢复直连后插件停止向代理发送新的音频请求，进行中的请求可以完成。元数据代理继续按独立设置运行。共享的 Clash 或 Mihomo 进程继续运行。
- 代理计时截止时间保存在 `/data/tidal_guard_state.json`。直连和代理的当日字节数保存在 `/data/tidal_guard_usage.json`，有变化时每 30 秒写入一次，正常退出时再保存。异常断电可能丢失最近一个保存周期的统计。链接只存于内存，六小时后失效，每 30 秒清理过期项。状态页不展示歌曲地址、代理凭据或鉴权信息。

## 构建和验证

在此目录使用 Go 工具链，最低要求见 go.mod，运行时无需 Go 环境。以下命令适用于 Linux 开发机。

```sh
go test ./...
go vet ./...
# 支持竞态检测的开发环境还可运行 go test -race ./...
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags '-s -w' -o tidal_guard/network-guard .
tar -czf network-guard-linux-arm64.tar.gz README.md LICENSE.x-net guard-mount.sh preflight.py tidal_guard/manifest.json tidal_guard/__init__.py tidal_guard/provider.py tidal_guard/network-guard
```

单元测试使用本地合成数据和模拟时钟。其他架构应调整 GOARCH。开发时可用 `go run ./cmd/preview` 在 `127.0.0.1:18098` 预览页面。模拟服务独立编译，生产安装包不包含模拟数据。

## nano 上安装和更新

1. 将安装包解压到 `/opt/network-guard`，确认 `tidal_guard/network-guard` 可执行，代理服务可从 MA 容器访问。
2. 按 [nano 容器部署说明](nano/README.md) 使用 `/opt/ma-webdav/create-container.sh` 创建替代容器。脚本保留外接缓存、WebDAV 证书和日志过滤。切换前核对原容器参数及数据卷，避免两个实例同时读写生产数据。
3. 每次更换镜像或插件时，创建脚本都会调用 `guard-mount.sh`。预检在禁用外网的临时容器中核对 Tidal 接口、代理选项、路由、进程启动和卸载，无需生产数据。也可以单独验证当前镜像并打印只读挂载参数。

   ```sh
   IMAGE=$(sudo docker inspect --format '{{.Image}}' music-assistant)
   sudo sh /opt/network-guard/guard-mount.sh "$IMAGE"
   ```

4. 确认 `/info` 返回 running，核对原服务器 ID、来源和播放器。访问 [监测页](http://nano.local:8098/) 和 [状态接口](http://nano.local:8098/api/status)，核对 ready 为 true。页面每秒刷新，带宽图显示最近五分钟的逐秒速率，横轴使用浏览器本地时间。今日流量按北京时间每天 00:00 清零，含重试和部分响应。异常次数按本次进程统计。跨日时曲线和代理计时不受影响。预缓冲会产生流量尖峰，空闲时速率可以为零。

## 局域网监控

在 nano 上，监控页使用 [http://nano.local:8098/](http://nano.local:8098/)，与 [Music Assistant](http://nano.local:8095/) 共用主机名。由局域网解析 nano.local，插件使用对应的私网 IPv4 地址监听。客户端若配置了网络代理，请确保 nano.local 走局域网直连。

- 支持 HTTP CONNECT、HTTPS 代理和 SOCKS5，例如 `socks5://127.0.0.1:7891`。代理地址必须能从 MA 容器访问。插件不依赖 Clash 控制 API。
- 监听默认使用系统路由选出的私网 IPv4 地址，允许同一 /24 的客户端只读访问。多网卡、VPN 或子网不同的环境请显式指定地址和网段。监控页无登录认证，限可信局域网使用，不对公网转发。取流接口只监听回环地址并校验随机凭据或临时链接。

## 兼容边界

Python 适配层依赖 TidalStreamingManager 的内部异步方法。预检可以发现路径、签名和启动异常，不能保证未来实现语义不变。运行时遇到不匹配的方法会保留对应的原生逻辑。仅接管 tidal.com 和 tidalhifi.com 子域下的 HTTPS 音频，未知地址、重定向或不支持 Range 的上游可能回到原生路径，不计入监测。已发给播放器的本地文件链接随 Go 进程退出而失效，播放中请避免重载插件。

若没有流量，先看状态接口的 `hooks.dash` 和 `hooks.file`，再检查 MA 日志中的 Network Guard 加载信息、端口占用和代理地址。若系统已有透明代理，插件的直连计数仅表示 Go 未指定显式代理。
