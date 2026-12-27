# Music Assistant 插件

各插件可以分别构建、安装和卸载。目录名、Go 模块末段、可执行文件和主机安装目录统一使用小写连字符名称。Music Assistant 通过清单中的 `domain` 关联原有插件配置。

| 插件 | 主机目录 | Music Assistant 标识 |
| --- | --- | --- |
| [Network Guard](plugins/network-guard/README.md) | `/opt/network-guard` | `tidal_guard` |
| [NetEase Listen Sync](plugins/netease-listen-sync/README.md) | `/opt/netease-listen-sync` | `netease_listens` |
| [Source Selector](plugins/source-selector/README.md) | `/opt/source-selector` | `source_selector` |

## 开发目录

```text
music-assistant/
├── plugins/
│   ├── network-guard/
│   ├── netease-listen-sync/
│   └── source-selector/
├── tools/                         构建、镜像预检入口和只读挂载脚本
└── nano/                          主机容器、WebDAV 信任和日志过滤
```

每个插件包含以下内容。

- `provider/` 放置清单、图标、Python 入口和 Music Assistant 适配层。入口在 `__init__.py`，主实现位于 `plugin.py`。Source Selector 的优先级设置与排序逻辑位于 `priority.py`。包内的默认、深色和单色图标分别为 `icon.svg`、`icon_dark.svg` 和 `icon_monochrome.svg`，统一使用 24 × 24 画布。Network Guard 的默认和深色图标在打包时直接取自看板的 `worker/web/favicon.svg`。
- 可选的 `worker/` 是独立的 Go 模块，包含业务逻辑与测试。Network Guard 的看板资源位于 `worker/web/`，预览程序位于 `worker/cmd/preview/`。
- `checks.py` 提供异步函数 `check(manifest)`，用于在目标镜像里验证插件。共享入口负责加载清单、检查目录冲突和输出挂载目标。
- `README.md` 说明插件的设置、行为和限制。第三方许可文件放在插件目录下，随包分发。

## 构建与验证

在仓库根目录执行以下命令。默认构建 Linux ARM64，也可以使用 `--arch amd64`。如需指定工具链，传入 `--go` 和 Go 编译器路径。

```sh
python -B scripts/check.py --race
python -B music-assistant/tools/build.py
python -B music-assistant/tools/build.py network-guard
python -B music-assistant/tools/build.py netease-listen-sync
python -B music-assistant/tools/build.py source-selector
```

不传插件名时构建全部插件。产物为 `downloads/music-assistant/<插件名>-linux-<架构>.tar.gz`，纯 Python 插件使用跨架构的 `<插件名>.tar.gz`。每个包自带 `mount.sh` 和预检代码，只有包内的 `provider/` 挂入运行容器。构建过程不会向源码目录写入程序或依赖。

## Docker 安装

将所选安装包解压到独立的空目录，保留执行权限。下面以首次安装 Network Guard 为例。更新插件时先在临时目录执行预检，确保旧容器可回退。

```sh
IMAGE=$(sudo docker inspect --format '{{.Image}}' music-assistant)
PLUGIN_MOUNT=$(sudo sh /opt/network-guard/mount.sh "$IMAGE") || exit 1
printf '%s\n' "$PLUGIN_MOUNT"
```

预检使用无网络的临时容器，不挂载生产数据。预检通过后，通用 Docker 部署为每个插件增加一个 `--mount "$PLUGIN_MOUNT"` 参数。更换镜像时重新预检，避免依赖特定的 Python 安装路径。

nano 请使用[容器部署脚本](nano/README.md)，保留现有数据卷、外接缓存和证书。首次采用此目录结构时，新的容器创建脚本与新的 Network Guard 安装包需要配套使用。插件的持久化标识及已有代理计时、流量统计文件保持不变。
