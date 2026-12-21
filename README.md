# GitHub MCP（云空间连接器）

让 AI 通过 MCP 直接读写你的 GitHub 云空间。token 由 `gh` 管理，不写明文进配置。

## 一次性准备：登录 GitHub

双击 `~/WorkBuddy/云空间交付/①登录GitHub.command`：
1. 出现 "How would you like to proceed" → 直接回车（选第一项）
2. 屏幕出现验证码 → 浏览器里登录 GitHub、粘贴验证码、授权
3. 显示"登录成功"即可

## 已注册到 WorkBuddy

`~/.workbuddy/mcp.json` 里已加入 `github-cloud`。重启 WorkBuddy 后在连接器里启用它（若提示"信任"新 server，点信任）。

## 给 TRAE / Cursor / Claude 用

在它们的 MCP 配置里加：
```json
"github-cloud": {
  "type": "stdio",
  "command": "/Users/brucehe/.workbuddy/binaries/python/versions/3.13.12/bin/python3",
  "args": ["/Users/brucehe/WorkBuddy/2026-11-24-17-24-07/cloud-mcp/github_mcp.py"],
  "env": {"GH_BIN": "/Users/brucehe/.local/bin/gh"}
}
```

## 8 个工具

| 工具 | 作用 |
|---|---|
| `gh_status` | 查看登录状态 |
| `gh_list_repos` | 列出你的仓库 |
| `gh_list_dir` | 列仓库目录 |
| `gh_read_file` | 读文件（自动解码） |
| `gh_write_file` | 新建/更新文件（自动编码+sha） |
| `gh_create_repo` | 建仓库 |
| `gh_enable_pages` | 开 GitHub Pages |
| `gh_api` | 原始 API 直通（兜底） |

## 调用示例（对 AI 说）

- 「用 GitHub 列出我的仓库」
- 「读一下云空间里 controlnet/mcp.go」
- 「在 xxx 仓库新建 方案.md，内容是……」
- 「给我的 xxx 仓库开启 Pages」

## 安全

- token 存于 `gh`，不落明文到 mcp.json。
- 上传仓库时 `free-server/src/index.js` 的 token 已换成占位符，重新部署前记得改回。
