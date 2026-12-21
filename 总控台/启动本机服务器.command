#!/bin/bash
# 虚拟网总控台 · 本机一键服务器
# 双击运行。会在本机启动 controlnet 信令(:7860) 和 vnet 中继(:7861)。
# 关掉窗口 = 服务器下线。

cd "$(dirname "$0")" || exit 1
echo "============================================"
echo " 虚拟网总控台 · 本机服务器"
echo "============================================"

# ---------- 平台判断 ----------
ARCH=$(uname -m)
if [ "$ARCH" = "arm64" ]; then
  CN_BIN="./bin/controlnet-mac-arm64"
  VN_BIN="./bin/vnet-relay-mac-arm64"
else
  CN_BIN="./bin/controlnet-mac-intel"
  VN_BIN="./bin/vnet-relay-mac-intel"
fi
chmod +x "$CN_BIN" 2>/dev/null
chmod +x "$VN_BIN" 2>/dev/null

# ---------- token：固定存本机，重启不变 ----------
TOKEN_FILE="./signal-token.txt"
if [ -f "$TOKEN_FILE" ]; then
  TOKEN=$(cat "$TOKEN_FILE")
else
  TOKEN=$(openssl rand -hex 12 2>/dev/null || date +%s | shasum | cut -c1-24)
  printf '%s' "$TOKEN" > "$TOKEN_FILE"
fi

# ---------- IP ----------
LAN_IP=$(ipconfig getifaddr en0 2>/dev/null || ipconfig getifaddr en1 2>/dev/null || echo "127.0.0.1")
TS_IP=""
if command -v tailscale >/dev/null 2>&1; then
  TS_IP=$(tailscale ip -4 2>/dev/null | head -n 1)
fi

echo ""
echo "  token（所有设备填同一个，别发给外人）:"
echo "  ${TOKEN}"
echo ""
echo "  信令地址（controlnet / 远程控制 / TRAE）:"
echo "  本机:       ws://127.0.0.1:7860/ws"
echo "  同一 WiFi:  ws://${LAN_IP}:7860/ws"
if [ -n "$TS_IP" ]; then
  echo "  跨网(Tailscale): ws://${TS_IP}:7860/ws"
fi
echo ""
echo "  vnet 中继地址（L2/L3 虚拟网）:"
echo "  本机:       ws://127.0.0.1:7861/ws"
echo "  同一 WiFi:  ws://${LAN_IP}:7861/ws"
if [ -n "$TS_IP" ]; then
  echo "  跨网(Tailscale): ws://${TS_IP}:7861/ws"
fi
echo ""
echo "  打开浏览器控制台 index.html，把上面的信令地址填进去点连接。"
echo "  按 Ctrl+C 停止（两个服务一起停）。"
echo "============================================"
echo ""

CN_PID=""
VN_PID=""
cleanup() {
  echo ""
  echo "正在停止服务器…"
  [ -n "$CN_PID" ] && kill "$CN_PID" 2>/dev/null
  [ -n "$VN_PID" ] && kill "$VN_PID" 2>/dev/null
  exit 0
}
trap cleanup INT TERM

"$CN_BIN" signal -addr ":7860" -token "$TOKEN" -relay &
CN_PID=$!
"$VN_BIN" -addr ":7861" -token "$TOKEN" &
VN_PID=$!

wait
