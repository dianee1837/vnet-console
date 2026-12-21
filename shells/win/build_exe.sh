#!/bin/bash
# 构建 Windows 桌面版（单文件 exe，内嵌界面 + 内置服务器）
set -e
cd "$(dirname "$0")"
ROOT="$(cd ../.. && pwd)"

GO=$(command -v go || true)
for c in /Users/brucehe/Downloads/go/bin/go /usr/local/go/bin/go /opt/homebrew/bin/go "$HOME/go/bin/go"; do
  [ -z "$GO" ] && [ -x "$c" ] && GO="$c"
done
[ -n "$GO" ] || { echo "找不到 go"; exit 1; }

echo "==> 同步界面与内置程序"
cp "$ROOT/总控台/index.html" web/index.html
cp "$ROOT/总控台/bin/controlnet-windows-amd64.exe" payload/controlnet.exe
cp "$ROOT/总控台/bin/vnet-relay-windows-amd64.exe" payload/vnet-relay.exe

echo "==> 编译 exe"
mkdir -p "$ROOT/dist"
OUT="$ROOT/dist/虚拟网总控台-windows.exe"
cd "$ROOT/shells/win"
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 "$GO" build -trimpath \
  -ldflags "-s -w -H windowsgui" -o "$OUT" .
ls -lh "$OUT"
echo "完成：$OUT"
