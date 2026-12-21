# Hugging Face 公共连接节点

这个目录可以**整个**上传成一个 Hugging Face Docker Space。部署后得到一个公网 WSS 地址：

- 信令 / 远程控制：`wss://你的用户名-空间名.hf.space/ws`
- vnet 二层 / 三层中继：`wss://你的用户名-空间名.hf.space/vnet/ws`

所有电脑都连这个节点，**不需要打洞**：P2P 能直连就直连，打洞失败自动走这个节点的中继。

## 前提

Hugging Face 免费个人账号现在不能建可常驻的 Docker Space（官方要求 PRO，$9/月）。
所以这个方案适合你已经有 HF PRO / 付费资源的情况。
如果不想付费，继续用界面里已部署的 Cloudflare 免费服务器即可。

## 部署步骤

1. 打开 https://huggingface.co/new-space
2. Owner 选你自己，Space name 随便，例如 `vnet-public-node`
3. SDK 选 **Docker**
4. Visibility 选 **Public**（朋友要连；不想公开就 Private 并只分享给成员）
5. 创建后，在 Space → Files 里上传本目录的**全部文件和文件夹**：
   - `Dockerfile`
   - `go.mod`
   - `proxy.go`
   - `start.sh`
   - `controlnet/`（整个文件夹）
   - `vnet-server/`（整个文件夹）
6. Space → Settings → Variables and secrets → New secret：
   - Name：`VNET_TOKEN`
   - Value：一串随机密码，例如 `d3616102c1f16d357048ae01`（所有设备必须一致）
7. 等 Build 日志变绿，打开空间主页，复制地址里的 `用户名-空间名.hf.space`。

## 在软件里使用

打开「虚拟网总控台」→「服务器设置」→ 方案 D：

1. 填入 `用户名-空间名.hf.space`
2. 点「填入为 HF 公共节点」
3. 回「总览」点连接

成员电脑上跑 agent 时把 `-signal` 换成同一个地址即可：

```bash
./controlnet-mac-arm64 agent \
  -signal "wss://用户名-空间名.hf.space/ws" \
  -token "你的VNET_TOKEN" \
  -name "我的电脑"
```

vnet 客户端：

```bash
./vnet-client-mac-arm64 \
  -signal "wss://用户名-空间名.hf.space/vnet/ws" \
  -token "你的VNET_TOKEN" \
  ...
```

## 为什么还需要中继

HF Space 本身在公网，相当于一个所有人都能连到的公共节点。
两个电脑之间的 WebRTC 若因为对称 NAT / 校园网打洞失败，控制流量会自动从这个节点转发。
vnet 的二层帧 / 三层包也直接经这个节点转发，因此完全不依赖打洞。

## 二层怎么做到不减网速

vnet 客户端加 `-p2p` 后，数据面走 WebRTC DataChannel：

- 相同模式的节点（Mac↔Mac 都是 l3/utun，或 Linux/Windows↔Linux/Windows 都是 l2/TAP）之间直接点对点发送二层帧 / 三层包，**不经过 HF**，因此不损失网速。
- HF 节点此时只做信令；打洞失败时自动降级为经 HF 中继。
- Mac(L3) 与 Linux/Windows(L2) 混合时仍走服务端桥接，保证互通；这部分会经过 HF。

命令示例：

```bash
sudo ./vnet-client-mac-arm64 \
  -server "wss://用户名-空间名.hf.space/ws" \
  -token "你的VNET_TOKEN" \
  -ip "10.66.0.2" \
  -p2p
```

注意 `-p2p` 时 `-server` 填 `/ws`，不是 `/vnet/ws`。

## 注意

- token 就是密码，别用默认值给陌生人用。
- 如果 Space 免费休眠（PRO 一般不休眠），可用 UptimeRobot 每 30 分钟访问一次空间主页保活。
- 中继流量经过 HF，速度和延迟取决于你的 HF 区域和付费规格；P2P 直连时仍然不经过服务器。
