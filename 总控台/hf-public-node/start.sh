#!/bin/sh
set -e

# 在 HF Space: Settings -> Variables and secrets -> Secrets 里新建 VNET_TOKEN
# 不设置时沿用当前控制台内置 token，方便立刻连通；公开使用前建议改成自己的。
TOKEN="${VNET_TOKEN:-d3616102c1f16d357048ae01}"

echo "HF 公共节点启动，token 已加载"
/app/signal signal -addr ":8780" -token "$TOKEN" -relay &
/app/vnet-relay -addr ":8781" -token "$TOKEN" &
exec /app/proxy -addr ":7860"
