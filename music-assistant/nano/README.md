# nano 上的 Music Assistant 容器

WebDAV 的内嵌封面由 FFmpeg 读取。即使 WebDAV 来源关闭了 SSL 校验，FFmpeg 仍可能因缺少本地 CA 而报错。此部署保留证书校验，同时过滤 FFmpeg 和 FFprobe 诊断输出中的认证信息。

## 更新镜像

容器创建脚本使用[统一插件安装包](../README.md)。首次切换目录结构时，请同时准备新的 Network Guard 安装包和创建脚本，先验证各插件的 `mount.sh`。保持旧容器的源目录可用，直到替代容器验收完成。

使用主机上的 `/opt/ma-webdav/create-container.sh` 创建替代容器。普通重启不需要重建。脚本从目标镜像取得 PATH，运行 Network Guard 预检，核对挂载、TLS 和日志过滤，再创建一个未启动的容器。无需修改镜像或容器内的文件。

```sh
# IMAGE 是已经下载、核对过的目标镜像，使用明确的标签或镜像 ID
sudo /opt/ma-webdav/create-container.sh "$IMAGE" music-assistant-next
```

创建前核对当前容器参数和外接盘身份。脚本按 nano 的既有部署复用 `music-assistant-data`、`music-assistant-cache` 和 `/opt/network-guard`，有新增参数时应先同步到脚本。只有预检通过后才安排停机。按照升级流程备份数据、停止并临时改名旧容器，再把新容器改名为 `music-assistant` 并启动。不要同时运行共享数据卷的两个实例。核对服务器身份和服务状态后再清理旧容器，保留数据卷。涉及数据库迁移时按备份恢复，不直接运行旧镜像。

脚本会检测可选插件 [NetEase Listen Sync](../plugins/netease-listen-sync/README.md) 和 [Source Selector](../plugins/source-selector/README.md) 的安装目录 `/opt/netease-listen-sync` 和 `/opt/source-selector`，分别执行断网预检并追加只读挂载。首次安装新插件需要用更新后的创建脚本重建容器。预检失败时停止创建容器。升级时若 Source Selector 不兼容，保留原容器，移开该插件目录后可使用原生选源。

## 主机文件

首次安装时，在 nano 上进入本目录。先核对本地 CA 指纹，将可信的 **公开 CA 证书** 路径赋给 `CA_FILE`，再执行以下命令。日常更新镜像时直接使用上面的创建脚本。

```sh
set -eu
root=/opt/ma-webdav
sudo install -d -m 755 "$root/bin"
sudo install -m 755 create-container.sh "$root/create-container.sh"
for tool in ffmpeg ffprobe; do
    sudo install -m 755 media-tool "$root/bin/$tool"
done
openssl x509 -in "$CA_FILE" -noout -sha256 -fingerprint
sudo openssl x509 -in "$CA_FILE" -out "$root/lan-ca.crt"
sudo chmod 644 "$root/lan-ca.crt"
```

- `/opt/ma-webdav/lan-ca.crt` 仅含核实过的本地公开 CA，按 OpenSSL 主题哈希只读挂入目标镜像的证书目录。保留镜像自带的公共信任库。CA 轮换时核对新指纹，更新公开证书并重新创建容器。不要复制任何私钥。
- `/opt/ma-webdav/bin/ffmpeg` 和 `ffprobe` 均来自本目录的 `media-tool`。工具在原程序将含认证信息的诊断写入 Docker 日志前过滤 URL 用户信息和 Authorization 头，保留媒体标准输出。它不修改 WebDAV 密码或进程参数。
- 以上文件及创建脚本由 root 管理，脚本和工具权限为 755，公开证书为 644。仅将工具子目录和证书挂入容器。若更新改动了证书路径、媒体工具调用或插件接口，预检失败时保留原服务并排查。

## 验证

在本目录运行 `bash test-media-tool.sh` 可使用模拟程序检查日志脱敏、标准输出和退出码，无需 Docker 或真实账号。镜像预检还会用未登录的请求访问 `https://nano.local:8787/webdav/`，预期返回 HTTP 401。切换后在 Music Assistant 打开一张未缓存的 WebDAV 专辑，确认封面加载成功。日志过滤只对新请求生效，历史 Docker 日志随旧容器删除。不要分享带凭据的原始日志。
