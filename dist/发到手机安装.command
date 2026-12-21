#!/bin/bash
# 把 APK 发到手机：在本机起一个下载页，手机同一 WiFi 打开即可下载安装
cd "$(dirname "$0")" || exit 1
PORT=8000

LAN_IP=$(ipconfig getifaddr en0 2>/dev/null || ipconfig getifaddr en1 2>/dev/null)
[ -z "$LAN_IP" ] && LAN_IP="127.0.0.1"

echo "============================================"
echo " 手机安装 APK"
echo "============================================"
echo ""
echo " 1. 手机连上同一个 WiFi"
echo " 2. 手机浏览器打开："
echo ""
echo "      http://${LAN_IP}:${PORT}/"
echo ""
echo " 3. 点页面里的 apk 下载，装的时候允许“未知来源”"
echo ""
echo " 传完按 Ctrl+C 关掉这个服务。"
echo "============================================"
echo ""

python3 -m http.server "$PORT" --bind 0.0.0.0
