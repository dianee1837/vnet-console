# controlnet —— 自己写的 P2P 电脑控制网 + TRAE 中枢

一套**你自己掌控**的虚拟网：一台电脑当"主人"，其他电脑装上 agent 后自动加入。
两台电脑之间走 **P2P 直连（打洞成功就不经过服务器、不损失网速）**；只有打洞失败时才退回服务器中继。
最后通过 **MCP** 接进 TRAE，让 AI 直接列出网内电脑、远程执行命令、读写文件。

---

## 一、它和你之前那个 AI 方案的差别

| | 你那个 AI 的方案 | 这个 |
|---|---|---|
| 层级 | 声称 L2，实际是 L3 按 IP 转发 | P2P DataChannel（点到点直连） |
| 数据走哪 | 所有流量都过 HF 服务器 | **直连不过服务器**，打洞失败才中继 |
| 网速 | 受 HF 带宽和休眠限制 | 直连时就是两台电脑间的真实网速 |
| 代码 | import 写错、并发写会崩、无鉴权 | 已编译测试、token 鉴权、并发安全 |
| TRAE 接入 | 没有 | **原生 MCP，TRAE 直接调用** |

---

## 二、先说清楚成本与限制（必读）

1. **Hugging Face 建 Docker Space 必须 PRO（$9/月）**。免费个人账号只能建静态网页，跑不了这个信令服务端。你说的"非学生方法"就是这个付费方案。
2. **HF 免费硬件约 48 小时无人访问会休眠**。所以文档第五节给了 UptimeRobot 定时唤醒（免费），保证信令一直在。
   - 但注意：**已经建立的 P2P 直连不怕休眠**——两台电脑直连后，信令服务器睡了也不影响它们通信。休眠只影响"新电脑加入"。
3. **手机做不了被控端**：要真 L2/TAP 需 root/越狱。这个方案的被控端是**电脑**（macOS / Windows / Linux）。主人机也是电脑。
4. **打洞能否成功取决于网络**：
   - 家用宽带 / 手机热点：大多能打洞成功 → 走 P2P 直连，不损失网速。
   - 校园网 / 对称 NAT：打洞常失败 → 自动走 HF 中继，能用但速度受 HF 限制。
   - 想要中继也快：自己填一个 TURN（见第七节）。

---

## 三、部署信令服务器到 Hugging Face（约 10 分钟）

1. 注册 / 登录 huggingface.co，右上角头像 → **Settings → Billing** 开通 **PRO**（$9/月，非学生就是这个）。
2. 头像 → **New Space**：
   - Owner：你自己
   - Space name：如 `my-controlnet`（会生成 `你的用户名-my-controlnet.hf.space`）
   - **SDK：选 Docker**
   - Hardware：默认 CPU basic（2核16G，免费额度内）即可
   - 勾选 **Public** 或 **Private**（Private 更安全但 PRO 才能建）
   - Create Space
3. 把本目录这几个文件上传到 Space（Files → Add file → Upload）：
   - `Dockerfile`
   - `go.mod`、`go.sum`
   - `signal.go`、`peer.go`、`rpc.go`、`main.go`、`mcp.go`
   - **不要传** `*_test.go` 和 `README.md`（`.dockerignore` 也会排除，但传了也无妨）
4. Space → **Settings → Variables and secrets → New secret**：
   - Key：`VNET_TOKEN`
   - Value：你自己设的一串随机密码（如 `A9kLm2#controlnet2026`），**所有客户端要用同一个**。
5. 等构建完成（Build 变绿），顶部状态 **Running**。
6. 你的信令地址就是：`wss://你的用户名-my-controlnet.hf.space/ws`

> 保活见第五节。

---

## 四、在有网的地方启动（主人机 + 被控电脑）

`bin/` 目录已编译好四个平台的可执行文件，拷过去直接用（无需装 Go）：

| 文件 | 平台 |
|---|---|
| `controlnet-mac-arm64` | Mac（M1/M2/M3/M4） |
| `controlnet-mac-intel` | Mac（Intel） |
| `controlnet-linux-amd64` | Linux x86_64 |
| `controlnet-windows-amd64.exe` | Windows x86_64 |

把 `<TOKEN>` 换成第三节设的 VNET_TOKEN，`<信令地址>` 换成 `wss://.../ws`。

### 1）每台被控电脑（想被 TRAE 控制的那些机器）

Mac / Linux：
```bash
chmod +x controlnet-mac-arm64
./controlnet-mac-arm64 agent \
  -signal wss://你的用户名-my-controlnet.hf.space/ws \
  -token <TOKEN> \
  -name 我的游戏电脑
```
Windows（PowerShell）：
```powershell
.\controlnet-windows-amd64.exe agent `
  -signal wss://你的用户名-my-controlnet.hf.space/ws `
  -token <TOKEN> `
  -name 我的游戏电脑
```
`-name` 是给这台电脑起的名字，TRAE 里靠它区分。保持窗口开着（关掉就离线）。

### 2）主人机（装 TRAE 的那台）

主人机不用手动跑 agent——MCP server 启动后会自动作为 `mcp` 节点接入。
但 TRAE 是通过 MCP 配置来启动它的，见下一节。

---

## 五、让 TRAE 连上（关键）

### 1）配置 MCP

在 TRAE 里：**设置 → MCP → 手动添加**，填入（stdio 类型）：

```json
{
  "mcpServers": {
    "controlnet": {
      "command": "/完整路径/controlnet-mac-arm64",
      "args": [
        "mcp",
        "-signal", "wss://你的用户名-my-controlnet.hf.space/ws",
        "-token", "<TOKEN>",
        "-name", "主人机"
      ]
    }
  }
}
```

Windows 示例：
```json
{
  "mcpServers": {
    "controlnet": {
      "command": "C:\\path\\to\\controlnet-windows-amd64.exe",
      "args": ["mcp", "-signal", "wss://.../ws", "-token", "<TOKEN>", "-name", "主人机"]
    }
  }
}
```

也可以直接粘到项目 `.trae/mcp.json`（需在设置里开启"项目级 MCP"）。

### 2）在 TRAE 里用

配置好后在智能体（Builder with MCP）里直接说话：

- "列出我网里在线的电脑" → 调用 `net_list_peers`
- "在「我的游戏电脑」上执行 `ls -la`" → `net_exec`
- "读一下「我的游戏电脑」上的 ~/test.txt" → `net_read_file`
- "在「我的游戏电脑」新建文件 /tmp/a.txt，内容是 hello" → `net_write_file`
- "测一下「我的游戏电脑」是直连还是中继" → `net_ping`

工具会自动调用；第一次可能要在对话框里点"信任此工具"。

---

## 六、信令服务器保活（防 HF 休眠）

HF 免费硬件约 48 小时无访问会休眠。用免费的 UptimeRobot 每 30 分钟访问一次：

1. 注册 uptimerobot.com（免费）。
2. **My Monitors → Add New Monitor**：
   - Monitor Type：HTTP(s)
   - URL：`https://你的用户名-my-controlnet.hf.space/`（根路径，会返回 alive）
   - Monitoring Interval：30 分钟
3. 保存。这样信令一直醒着，新电脑随时能加入。

> 再次强调：**已建立的 P2P 直连不受休眠影响**，这个保活只是为了让"新设备能随时加入"。

---

## 七、让中继也快 / 跨严格网络（可选）

如果朋友在校园网等对称 NAT 后面，P2P 打洞失败，会走 HF 中继（速度受 HF 限制）。想让中继也快，自己搭一个 TURN：

- 一台有公网 IP 的服务器装 coturn，得到形如 `turn:你的域名:3478` 的地址。
- 在**所有**节点（agent 和 MCP 的 command 环境里）设置环境变量：
  ```
  VNET_TURN_URL=turn:你的域名:3478
  VNET_TURN_USER=用户名
  VNET_TURN_PASS=密码
  ```
- 这样打洞时会多试 TURN，成功则点对点加密直连（即使双方都在对称 NAT 后）。

（TRAE MCP 配置里加环境变量用 `"env": {"VNET_TURN_URL": "...", ...}`。）

---

## 八、安全说明

- **token 鉴权**：没有 token 连不上信令，别人扫到域名也进不来。
- **建议 Space 设为 Private**（PRO 可以），进一步隐藏。
- 能连进网内的节点都可以执行命令/读写文件——**只把 token 发给你信任的人**。
- MCP 工具以你主人机的权限运行，只添加来源可信的配置。

---

## 九、验证（开发者）

```bash
go test -v ./...        # 信令注册 / RPC 执行 / 分片重组 / P2P+中继全链路
```
四个测试覆盖：节点注册、远程命令执行、160KB 大文件分片重组、P2P 直连与中继两条数据路径。

---

## 十、已知限制

- iPhone / iPad 无法做被控端（系统 VPN API 不给 L2，需越狱）。
- Android 免 root 被控端需另写 VpnService App（还没做）。
- 大文件传输靠分片，单条逻辑消息上限约 60KB 自动分片，实际超大文件建议压缩后传。
