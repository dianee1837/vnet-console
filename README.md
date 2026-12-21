# 虚拟网总控台 — 云空间仓库

这是你的云空间，存放虚拟网总控台的全部源码与产物。AI 助手通过 GitHub 连接器读写这里的文件。

## 目录结构

- `dist/` — 可直接安装的三端产物（Windows exe / macOS app / Android apk / 使用说明）
- `总控台/` — 主界面 index.html、Cloudflare Worker 服务器、各部署脚本
- `controlnet/` — 远程控制核心（信令、RPC、MCP、屏幕控制、局域网发现）
- `vnet/` — 虚拟网（二层 TAP / 三层 utun、P2P 打洞）
- `shells/` — Windows / Android 外壳源码
- `code-sync-app/` — 代码同步网页

## 安全提示

- `总控台/free-server/src/index.js` 里的 `DEFAULT_TOKEN` 已改成占位符 `REPLACE_ME_BEFORE_DEPLOY`。重新部署前请改成你自己的 token，或设环境变量 `VNET_TOKEN`。**不要提交真实 token。**
- Android 签名密钥 `keystore.jks` 未上传（避免他人伪造你的 App）。需要重新打包 APK 时用你本地那份。
- 这是云端**代码与产物**仓库，不是实时数据库；AI 通过连接器读写文件即可。

## AI 怎么调用（给助手看）

助手接入本仓库后，可直接用自然语言操作：

- 「读一下云空间里 controlnet/mcp.go 讲了什么」
- 「把 dist/使用说明.txt 更新一下」
- 「在云空间新建一个 xxx.md 记录这个方案」

对应的连接器工具：列出仓库、读文件、写/新建文件、建目录、提交。
