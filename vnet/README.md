# 自建 L2+L3 混合虚拟网（vnet）

自己写服务端和客户端，不依赖任何现成组网工具。架构：

- **服务端**（Go，单文件）：跑在一台有公网 IP 的机器上，只做 WebSocket 数据帧中转，碰任何系统底层权限。
- **电脑端**（Go）：Linux/Windows 建 TAP 网卡（L2，以太网帧）；macOS 建 utun 网卡（L3，IP 包）。
- **手机端**：走 L3，用 Termux（Android）或同类方式跑客户端（IP 包）。
- 服务端做 **L2↔L3 桥接**：电脑（L2）和手机（L3）能互通。

> 为什么 macOS 用 L3 而不是 L2：macOS 的真 TAP 要靠 `feth` + pcap + sudo，非常折腾且苹果在弃用传统 TAP 驱动；而服务端已做桥接，macOS 用 utun（L3）一样能和所有人互通。如果你坚持 macOS 也要真 L2，见文末"进阶"。

---

## 一、它的能力边界（先看清楚）

✅ 能做到：
- 所有设备分到 `10.66.0.x` 固定 IP，不管在哪个网络
- 电脑之间是**真二层**：ARP、广播、局域网游戏房间发现都能用
- 电脑和手机互通（服务端桥接）
- WireGuard/WS 流量走 TLS 加密（配好证书后）

❌ 做不到：
- **手机之间**的二层广播（手机是 L3，看不到以太网帧）
- 不提供 DHCP，IP 要手工分配（下面有分配表）
- 不提供公网出口（不会让手机流量从电脑出去）

---

## 二、IP 分配表（自己维护，别冲突）

| 设备 | IP | MAC（L2 电脑必填） |
|---|---|---|
| 网关（服务端代答，不用配） | 10.66.0.1 | 02:00:00:00:00:01 |
| 电脑 A | 10.66.0.2 | 02:00:00:00:00:02 |
| 电脑 B | 10.66.0.3 | 02:00:00:00:00:03 |
| 手机（Android/Termux） | 10.66.0.11 | 不用 |
| Mac（utun/L3） | 10.66.0.12 | 不用 |

规则：每人一个唯一 IP；L2 电脑还要一个唯一 MAC（用 `02:` 开头表示本地管理地址，别和真实网卡重复）。

---

## 三、部署服务端（免费方案）

### 方案 A：Oracle Cloud 永久免费 ARM（推荐，4核24G）

官方文档明确列出 CPU Basic 免费，且 Oracle Always Free 是 4 核 24G ARM 永久免费。

1. 注册 Oracle Cloud（需信用卡验证，但 Always Free 资源不扣费；**选"始终免费"账户，不要绑信用卡试用**）。
2. 创建实例：区域选 Phoenix / Frankfurt（日韩新经常没库存），镜像 Ubuntu 24.04 ARM，Shape 选 `VM.Standard.A1.Flex`，4 OCPU / 24GB。
3. 安全组（Ingress 规则）放行 **TCP 443**（和 7860，如果你先用端口测试）。
4. SSH 登录后装 Go 和 Caddy（自动申请 HTTPS 证书）：

```bash
# 装 Go（ARM）
curl -sL https://go.dev/dl/go1.23.4.linux-arm64.tar.gz | sudo tar -xz -C /usr/local
echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.bashrc && source ~/.bashrc

# 装 Caddy（自动 HTTPS）
sudo apt install -y debian-keyring debian-archive-keyring apt-transport-https
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | sudo gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' | sudo tee /etc/apt/sources.list.d/caddy-stable.list
sudo apt update && sudo apt install -y caddy

# 上传 server 目录到服务器，编译
cd ~/vnet/server && go build -o /opt/vnet-relay .

# 生成 token
export VNET_TOKEN=$(openssl rand -hex 16)
echo "你的 token: $VNET_TOKEN"   # 记下来发给所有客户端

# 用 systemd 常驻
sudo tee /etc/systemd/system/vnet.service >/dev/null <<EOF
[Unit]
Description=vnet relay
After=network.target
[Service]
ExecStart=/opt/vnet-relay -addr 127.0.0.1:7860
Environment=VNET_TOKEN=$VNET_TOKEN
Restart=always
[Install]
WantedBy=multi-user.target
EOF
sudo systemctl enable --now vnet

# Caddy 反代（自动 HTTPS，把 vnet.你的域名 换成你的）
sudo tee /etc/caddy/Caddyfile >/dev/null <<'EOF'
vnet.你的域名:443 {
    reverse_proxy 127.0.0.1:7860
}
EOF
sudo systemctl restart caddy
```

5. 把域名 A 记录指到服务器公网 IP，等 Caddy 自动签发证书（几分钟）。
6. 客户端地址就是 `wss://vnet.你的域名/ws`。

> 没有域名？可以用 Oracle 给的公网 IP + 自签证书，但手机/电脑会报证书警告，客户端要跳过校验——不推荐。买个便宜域名最省事。

### 方案 B：Cloudflare Durable Objects（无服务器，但有限制）

Cloudflare 免费额度：Durable Objects 每天 10 万请求、13000 GB-s。WebSocket 消息计入请求数。转发以太网帧比较吃 CPU 和请求数，只适合极轻量使用，且要把 Go 服务端改写成 JS。**本仓库的 Go 服务端不直接支持这个方案**，需要重写。

### ⚠️ 不推荐 Hugging Face Spaces

HF 官方文档明确：免费个人账号**不能创建 Docker Space**（需要 PRO $9/月）。网上那些"HF 免费跑 Docker"的教程是旧的。

---

## 四、客户端使用

### Linux（真 L2 TAP）

```bash
# 需要 root
sudo ./vnet-client-linux \
  -server wss://vnet.你的域名/ws \
  -token 你的token \
  -ip 10.66.0.2 \
  -mac 02:00:00:00:00:02
```

前提：内核有 TUN/TAP 模块（一般都有）。检查：`ls /dev/net/tun`。

### Windows（真 L2 TAP）

1. 先装 **TAP-Windows 驱动**（用 OpenVPN 安装包里带的，或单独下 `tap-windows`）。装完会在"网络连接"里出现一个 `Ethernet 2` 之类的适配器。
2. 管理员身份运行 CMD：

```cmd
vnet-client.exe -server wss://vnet.你的域名/ws -token 你的token -ip 10.66.0.3 -mac 02:00:00:00:00:03
```

> Windows 的 netsh 配置可能需要按实际适配器名调整（代码里默认用 `ifce.Name()`）。

### macOS（utun，L3）

```bash
# 需要 sudo（建 utun 要权限）
sudo ./vnet-client-darwin \
  -server wss://vnet.你的域名/ws \
  -token 你的token \
  -ip 10.66.0.12
```

### Android 手机（Termux，L3）

1. 装 **Termux**（F-Droid 版，不要 Play 商店版）。
2. Termux 里：

```bash
pkg install go git
git clone <你的仓库地址> vnet && cd vnet/client
go build -o vnet-client .
# Termux 非 root 用不了 TUN；有 root 用:
su
./vnet-client -server wss://vnet.你的域名/ws -token 你的token -ip 10.66.0.11
```

> Android 免 root 的 `VpnService` 需要写 Java/Kotlin App，Go 客户端用不了。所以手机端要么 root（Termux+su），要么我另外给你写一个 Android App 骨架（见文末）。

### iPhone / iPad

iOS 没有 Termux，L3 客户端要用 **Network Extension** 写原生 App，或装支持自定义 WireGuard 服务器的 App。**本仓库的 Go 客户端在 iOS 上跑不了**。这是 iOS 平台的硬限制（沙箱不允许建虚拟网卡，除非用 Network Extension 且要苹果审核）。

---

## 五、验证是否连通

全部连上后：

```bash
# 电脑 A (10.66.0.2) ping 电脑 B (10.66.0.3)
ping 10.66.0.3

# 电脑 ping 手机
ping 10.66.0.11

# 局域网游戏：因为电脑是真 L2，房间发现（广播）应该能直接看到对方
```

服务端日志会显示"节点上线/下线"。

---

## 六、/进阶：macOS 也要真 L2

macOS 真 TAP 的方案是用系统自带的 `feth`（假以太网口）+ pcap 抓包，无需第三方内核扩展，但要 sudo：

```bash
# 创建一对 feth
sudo ifconfig feth0 create
sudo ifconfig feth1 create
sudo ifconfig feth0 peer feth1
sudo ifconfig feth0 inet 10.66.0.2 10.66.0.1 netmask 255.255.255.0 up
```

然后用 `gopacket/pcap` 打开 `feth1` 读写以太网帧。这部分代码本仓库没写（需要 libpcap 依赖，且 feth 的行为各版本 macOS 略有差异）。如果你确实需要，我可以单独写一个 macOS TAP 版客户端。

---

## 七、代码结构

```
vnet/
├── server/
│   ├── main.go        # 服务端：L2/L3 混合中继 + ARP 代答 + 桥接 + 鉴权
│   ├── e2e_test.go    # 端到端测试（桥接、ARP、鉴权）
│   └── go.mod
├── client/
│   ├── main.go        # 客户端：TAP(Linux/Win) / utun(macOS)
│   └── go.mod
└── README.md          # 本文档
```

## 八、安全提醒

- **token 一定要设**，否则任何人都能连进你的虚拟网。
- 服务端用 Caddy 配正式 HTTPS 证书，别用明文 ws（密码和流量会被看到）。
- Caddy 自动续期证书，不用管。
- 服务端防火墙只开 443，别开 7860 到公网（那个是本地给 Caddy 反代用的）。
