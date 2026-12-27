#!/bin/bash
set -euo pipefail
cd -- "$(dirname -- "$0")"
tmp=$(mktemp -d)
cleanup() {
    rm -f -- "$tmp"/{bin,original}/{ffmpeg,ffprobe} "$tmp/out"
    rmdir -- "$tmp/bin" "$tmp/original" "$tmp"
}
trap cleanup EXIT
mkdir "$tmp/bin" "$tmp/original"
check_output() {
    local code=0
    # The pipe stays open until the stderr filter has written its last line.
    diagnostic=$(PATH="$tmp/bin:$tmp/original:$PATH" "$tool" "$@" 2>&1 > "$tmp/out") || code=$?
    [[ $code == 23 && $(cat "$tmp/out") == 'media data' ]]
}

for tool in ffmpeg ffprobe; do
    install -m 755 media-tool "$tmp/bin/$tool"
    cat > "$tmp/original/$tool" <<'EOF'
#!/bin/bash
printf 'media data\n'
printf 'input %s\n' "$1" >&2
printf '%s\n' "$2" >&2
exit 23
EOF
    chmod +x "$tmp/original/$tool"
    check_output 'https://user:p%40ss@example.invalid/song' 'request failed'
    [[ $diagnostic == $'input https://[redacted]@example.invalid/song\nrequest failed' ]]
    check_output 'local.flac' 'Authorization: Basic placeholder'
    [[ $diagnostic == $'input local.flac\nAuthorization: [redacted]' ]]
    check_output 'local.flac' 'ordinary diagnostic'
    [[ $diagnostic == $'input local.flac\nordinary diagnostic' ]]
done
