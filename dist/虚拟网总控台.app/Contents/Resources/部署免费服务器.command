#!/bin/bash
# 虚拟网总控台 · 免费云服务器一键部署（Cloudflare Workers）
# 第一次会打开浏览器让你登录/注册 Cloudflare（免费，不用信用卡）。

cd "$(dirname "$0")/free-server" || exit 1

echo "============================================"
echo " 虚拟网免费服务器部署"
echo "============================================"
echo ""
echo "说明：Cloudflare Workers 免费层，10 万请求/天。"
echo "登录后会自动部署一次，输出 https://xxx.workers.dev 地址。"
echo ""

# ---------- 自动查找 node/npx ----------
NPX=""
for CAND in \
  "$(command -v npx 2>/dev/null)" \
  /opt/homebrew/bin/npx \
  /usr/local/bin/npx \
  "$HOME/.workbuddy/binaries/node/versions/"*/bin/npx \
  "$HOME"/.nvm/versions/node/*/bin/npx \
  "$HOME/.volta/bin/npx" \
  "$HOME/.npm-global/bin/npx"; do
  if [ -n "$CAND" ] && [ -x "$CAND" ]; then NPX="$CAND"; break; fi
done
if [ -z "$NPX" ]; then
  echo "找不到 npx，请先安装 Node.js：https://nodejs.org"
  exit 1
fi
export PATH="$(dirname "$NPX"):$PATH"
echo "使用 Node: $NPX"

echo "如果提示登录，请在浏览器里登录/注册 Cloudflare（免费）。"
echo ""
"$NPX" --yes wrangler@latest login

echo ""
echo "开始部署…"
"$NPX" --yes wrangler@latest deploy

echo ""
echo "============================================"
echo "部署完成。把上面输出的 https://xxx.workers.dev 加上 /ws 填到控制台:"
echo "  controlnet 信令: https://xxx.workers.dev/ws"
echo "  vnet 中继:       https://xxx.workers.dev/vnet/ws"
echo "注意：浏览器里填 wss://，不是 https://："
echo "  wss://xxx.workers.dev/ws"
echo "  wss://xxx.workers.dev/vnet/ws"
echo "============================================"
