#!/bin/bash
# 打开 Hugging Face 新建 Space 页面，并定位到要上传的公共节点文件夹
ROOT="$(cd "$(dirname "$0")" && pwd)"

echo "============================================"
echo " Hugging Face 公共连接节点"
echo "============================================"
echo ""
echo "前提：HF 免费个人账号不能建常驻 Docker Space，需要 PRO（\$9/月）。"
echo "如果不想付费，请用“部署免费服务器.command”（Cloudflare 免费层）。"
echo ""
echo "接下来浏览器会打开 HF 新建 Space 页面，Finder 会打开要上传的文件夹。"
echo "步骤："
echo "  1. New Space → SDK 选 Docker"
echo "  2. 把打开的文件夹里【全部内容】上传到 Space"
echo "  3. Settings → Variables and secrets → New secret: VNET_TOKEN"
echo "  4. 构建好后在软件“服务器设置 → 方案 D”填入 用户名-空间名.hf.space"
echo ""

open "https://huggingface.co/new-space"
open "$ROOT/hf-public-node"
