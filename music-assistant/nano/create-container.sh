#!/bin/bash
# Create but never start a replacement. The caller controls cutover and rollback.
set -euo pipefail
image=${1:?supply a locally installed Music Assistant image}
name=${2:-music-assistant}
root=$(cd -- "$(dirname -- "$0")" && pwd -P)
ca="$root/lan-ca.crt"
hash=$(openssl x509 -in "$ca" -noout -hash)
dest="/etc/ssl/certs/$hash.0"
cache=$(docker volume inspect -f '{{.Options.device}}' music-assistant-cache)
docker volume inspect music-assistant-data >/dev/null
[[ -d "$cache" && $(findmnt -T "$cache" -no TARGET) = /media/* ]] || {
    echo "External cache is not mounted" >&2
    exit 1
}
# Network Guard is required on nano. Other plugins are opt-in.
plugins=()
for plugin in network-guard netease-listen-sync source-selector; do
    dir="/opt/$plugin"
    if [[ $plugin != network-guard && ! -d $dir ]]; then
        continue
    fi
    mount_spec=$(sh "$dir/mount.sh" "$image")
    plugins+=(--mount "$mount_spec")
done
path=$(docker run --rm --network none --entrypoint /bin/sh "$image" -ec '
    test ! -e "$1" && test ! -L "$1" || exit 1
    command -v ffmpeg ffprobe bash sed >/dev/null
    printf "%s" "$PATH"
' sh "$dest")
[[ -n "$path" ]]
opts=(
    --network host
    --mount "type=bind,source=$ca,target=$dest,readonly"
    --mount "type=bind,source=$root/bin,target=/opt/ma-tools,readonly"
    --env "PATH=/opt/ma-tools:$path"
)
# Test the target image with a synthetic URL and no production volumes.
docker run --rm "${opts[@]}" --entrypoint /bin/bash "$image" -ec '
    set -o pipefail
    for tool in ffmpeg ffprobe; do
        [[ $(command -v "$tool") = /opt/ma-tools/"$tool" ]]
        "$tool" -version >/dev/null
        msg=$("$tool" -v error -i "https://test:synthetic@127.0.0.1:1/test" 2>&1 || :)
        [[ "$msg" != *synthetic* && "$msg" == *"[redacted]"* ]] || {
            echo "Media URL filter check failed" >&2
            exit 1
        }
    done
    msg=$(ffmpeg -nostdin -v error -i https://nano.local:8787/webdav/ -f null - 2>&1 || :)
    [[ "$msg" == *401* ]] || {
        echo "WebDAV TLS or authentication challenge check failed" >&2
        exit 1
    }
    /app/venv/bin/python -B -c "import socket,ssl
with socket.create_connection((\"nano.local\", 8787), timeout=5) as s:
    ssl.create_default_context().wrap_socket(s,server_hostname=\"nano.local\").close()"
'
docker create --name "$name" "${opts[@]}" --restart unless-stopped \
    --mount type=volume,source=music-assistant-data,target=/data \
    --mount type=volume,source=music-assistant-cache,target=/data/.cache,volume-nocopy \
    "${plugins[@]}" \
    --log-driver json-file --log-opt max-size=10m --log-opt max-file=3 "$image"
