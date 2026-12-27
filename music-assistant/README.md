# Tidal Guard

Music Assistant 的本地插件，适合使用 host 网络的 Linux Docker 部署。Go 进程负责取流、重试、计时、流量统计和网页。Music Assistant 加载 Python 入口，由它启动 Go 进程并转交 Tidal 请求。插件不修改镜像、播放器配置或音乐库。

## 在 Music Assistant 中设置

打开 **设置 → 提供者 → Tidal Guard → 选项**。保存会重载插件并使已发出的本地播放链接失效，建议先暂停播放。高级选项中可调整代理故障等待、取流超时和监控网络。已保存的代理截止时间会沿用，新时长从下一次对应的切换或检测开始生效。

| 选项 | 默认值 | 可选范围 |
| --- | --- | --- |
| 代理地址 | `http://127.0.0.1:7890` | HTTP、HTTPS、SOCKS5，按密码字段保存 |
| 代理保持时间 | 30 分钟 | 1 至 1440 分钟 |
| 检测失败后等待 | 5 分钟 | 1 至 60 分钟 |
| 恢复直连所需的连续成功次数 | 3 次 | 1 至 10 次 |
| 代理故障后等待 | 30 秒 | 1 至 300 秒 |
| 单次取流超时 | 5500 毫秒 | 1000 至 15000 毫秒 |
| 监控地址和端口 | 自动选择地址，端口 8098 | 本机私网或回环 IPv4 和端口 |
| 允许访问监控页的网段 | 同一 `/24` | 包含监控地址的私网或回环 IPv4 网段 |

代理、监控地址和网段留空时沿用 `/data/tidal_guard.json` 中对应的值，文件中也未设置时使用默认值。选项通过子进程的标准输入传递。代理地址或监听配置无效、端口被占用时，插件保留原生播放，在选项页显示提示。修正后重新保存即可。

## 默认设置下的播放行为

- 默认直连。连接失败、超时、响应截断、HTTP 408 或 5xx 时，切到代理并重试当前分段或文件块。用户取消、证书校验失败以及 401、403、404、429 等响应不会开启代理。只处理已交给插件的 Tidal 音频请求，登录、曲库、其他来源和设备连接不变。
- DASH 按完整分段读取，上限 16 MiB。普通文件按 512 KiB 请求 Range，校验完整后交给播放器。HEAD 请求仅向上游读取一个字节以获得文件大小。单次尝试最多 5.5 秒，每个请求最多尝试三次，两条线路交替使用。两条线路都不可用、播放器缓冲耗尽或上游拒绝请求时，仍可能中断或跳歌。
- 代理优先维持 30 分钟。到期后继续使用代理供流。每次代理成功返回至少 64 KiB 的音频块后，后台最多并发一个直连请求，重复读取同一块。检测限时为代理取块耗时的 1.25 倍，最短 0.5 秒，最长 2 秒。连续三次按时收到相同长度的数据才切回直连，失败则保持代理，五分钟后再检测。空闲时不主动取流。检测流量计入直连统计。代理网络异常时临时改用直连 30 秒，期间直连若也失败，立即重试代理。
- 恢复直连后插件停止向代理发送新请求，进行中的请求可以完成。共享的 Clash 或 Mihomo 进程继续运行。代理软件如何选择出口由其自身的分流规则决定。
- 代理计时截止时间保存在 `/data/tidal_guard_state.json`。直连和代理的当日字节数保存在 `/data/tidal_guard_usage.json`，有变化时每 30 秒写入一次，正常退出时再保存。异常断电可能丢失最近一个保存周期的统计。链接只存于内存，六小时后失效，每 30 秒清理过期项。状态页不展示歌曲地址、代理凭据或鉴权信息。

## 构建和验证

在此目录使用 Go 工具链，最低要求见 go.mod，运行时无需 Go 环境。以下命令适用于 Linux 开发机。

```sh
go test ./...
go vet ./...
# 支持竞态检测的开发环境还可运行 go test -race ./...
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags '-s -w' -o tidal_guard/tidal-guard .
tar -czf tidal-guard-linux-arm64.tar.gz README.md guard-mount.sh tidal_guard/manifest.json tidal_guard/__init__.py tidal_guard/provider.py tidal_guard/tidal-guard
```

单元测试使用本地合成数据和模拟时钟。其他架构应调整 GOARCH。开发时可用 `go run ./cmd/preview` 在 `127.0.0.1:18098` 预览页面。模拟服务独立编译，生产安装包不包含模拟数据。

## nano 上安装和更新

**已配置本地 WebDAV 证书的 nano** 请使用 [持久化容器创建脚本](nano/README.md)。它会执行下文的插件预检，同时挂载本地 CA 和日志过滤工具。下方通用创建示例不包含这两项，直接套用会丢失修复。

1. 将安装包解压到固定目录，例如 `/opt/tidal-guard`，确保可执行文件有执行权限。启动 Clash 或兼容的代理服务。默认端口可用时无需配置文件。
2. 先检查目标镜像。当前容器可按下列命令获取镜像 ID。升级时把 IMAGE 替换为准备部署的目标镜像。预检在断网的临时容器中定位 Python 路径、核对 Tidal 方法签名、加载插件选项、启动 Go 进程并验证状态页和卸载行为，不挂载生产数据。

   ```sh
   IMAGE=$(sudo docker inspect --format '{{.Image}}' music-assistant)
   GUARD_MOUNT=$(sudo sh /opt/tidal-guard/guard-mount.sh "$IMAGE") || exit 1
   printf '%s\n' "$GUARD_MOUNT"
   ```

3. 安排短暂停播。核对原容器参数，停止并临时改名原容器，在原创建命令中增加 `--mount "$GUARD_MOUNT"`。下面以已启用外接缓存卷 `music-assistant-cache` 的 nano 为例。先用 `docker inspect music-assistant` 和 `docker volume inspect music-assistant-cache` 确认原挂载，并用 `findmnt -T` 检查缓存目录位于预期外接盘。原先使用外接缓存但盘未就绪时应暂停操作。原先没有单独挂载缓存卷的实例省略 `/data/.cache` 这一行。不要让两个实例同时读写原数据卷。

   ```sh
   sudo docker create --name music-assistant --network host --restart unless-stopped \
     --mount type=volume,source=music-assistant-data,target=/data \
     --mount type=volume,source=music-assistant-cache,target=/data/.cache,volume-nocopy \
     --mount "$GUARD_MOUNT" \
     --log-driver json-file --log-opt max-size=10m --log-opt max-file=3 "$IMAGE"
   sudo docker start music-assistant
   ```

4. 确认 `/info` 返回 running，核对原服务器 ID、来源和播放器。访问 [监测页](http://nano.local:8098/) 和 [状态接口](http://nano.local:8098/api/status)，核对 ready 为 true。页面每秒刷新，带宽图显示最近五分钟的逐秒速率，横轴使用浏览器本地时间。今日流量按北京时间每天 00:00 清零，含重试和部分响应。异常次数按本次进程统计。跨日时曲线和代理计时不受影响。预缓冲会产生流量尖峰，空闲时速率可以为零。
5. 每次更换 MA 镜像重新执行预检并附加挂载。预检失败时可省略插件挂载运行原生 MA。仅安装插件、镜像未变时，如需回退，可停止新容器并恢复原容器。涉及 MA 数据库升级时须按升级备份流程处理，避免旧镜像直接打开迁移后的数据库。

## 网络配置与原有配置文件

在 nano 上，监控页使用 [http://nano.local:8098/](http://nano.local:8098/)，与 [Music Assistant](http://nano.local:8095/) 共用主机名。由局域网解析 nano.local，插件使用对应的私网 IPv4 地址监听。客户端若配置了网络代理，请确保 nano.local 走局域网直连。

可选文件 `/data/tidal_guard.json` 位于原持久卷中。以下地址仅为示例。修改后重新加载插件或重启 MA。

```json
{
  "listen": "192.168.1.2:8098",
  "allow": "192.168.1.0/24",
  "proxy": "http://127.0.0.1:7890"
}
```

- 支持 HTTP CONNECT、HTTPS 代理和 SOCKS5，例如 `socks5://127.0.0.1:7891`。代理地址必须能从 MA 容器访问。插件不依赖 Clash 控制 API。代理含凭据时限制配置文件权限。
- 监听默认使用系统路由选出的私网 IPv4 地址，允许同一 /24 的客户端只读访问。多网卡、VPN 或子网不同的环境请显式指定地址和网段。监控页无登录认证，限可信局域网使用，不对公网转发。取流接口只监听回环地址并校验随机凭据或临时链接。

## 兼容边界

Python 适配层依赖 TidalStreamingManager 的内部异步方法。预检可以发现路径、签名和启动异常，不能保证未来实现语义不变。运行时遇到不匹配的方法会保留对应的原生逻辑。仅接管 tidal.com 和 tidalhifi.com 子域下的 HTTPS 音频，未知地址、重定向或不支持 Range 的上游可能回到原生路径，不计入监测。已发给播放器的本地文件链接随 Go 进程退出而失效，播放中请避免重载插件。

若没有流量，先看状态接口的 `hooks.dash` 和 `hooks.file`，再检查 MA 日志中的 Tidal Guard 加载信息、端口占用和代理地址。若系统已有透明代理，插件的直连计数仅表示 Go 未指定显式代理。
