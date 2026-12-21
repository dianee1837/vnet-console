package main

// ============================================================
// discovery.go —— 局域网「主任主动扫 IP」发现服务
// 成员端 agent 启动后，在 TCP :discover-port（默认 7862）监听。
// 主任在同一 WiFi 扫描网段，连上这个端口发一行 PING，
// agent 回一行 JSON：名字/系统/角色/signal/token/版本。
// 主任拿到 signal+token 后自动填进控制台并连接，
// 于是成员出现在节点列表，主任点「控制」即可 P2P 直连。
// 只绑定端口、不主动发包，不依赖组播/广播（虚拟机/AP 隔离更稳）。
// ============================================================

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const discoverMagic = "VNET-lan-discover-1"
const discoverDefaultPort = 7862

type DiscoveryInfo struct {
	V      int    `json:"v"`
	Name   string `json:"name"`
	OS     string `json:"os"`
	Role   string `json:"role"`
	Signal string `json:"signal"`
	Token  string `json:"token"`
	ID     string `json:"id,omitempty"`
	// 主任可把自己的 signal 通过 PING 带上，让成员改连（用于主任本机当服务器）
	// 见 handleDiscoverConn 的 join 逻辑
}

// DiscoveryServer 持有可被热更新的信息与「被认领」回调
type DiscoveryServer struct {
	mu   sync.RWMutex
	info DiscoveryInfo
	// onClaim(signal,token): 主任扫到后把主任的 signal 推给成员，成员可切过去
	onClaim func(signal, token string)
}

func NewDiscoveryServer(info DiscoveryInfo) *DiscoveryServer {
	info.V = 1
	if info.Role == "" {
		info.Role = "agent"
	}
	return &DiscoveryServer{info: info}
}

func (d *DiscoveryServer) SetInfo(info DiscoveryInfo) {
	info.V = 1
	d.mu.Lock()
	d.info = info
	d.mu.Unlock()
}

func (d *DiscoveryServer) snapshot() DiscoveryInfo {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.info
}

// Start 在 :port 起监听，非阻塞；返回 *net.TCPListener 供关闭
func (d *DiscoveryServer) Start(port int) (*net.TCPListener, error) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: nil, Port: port})
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := ln.AcceptTCP()
			if err != nil {
				return
			}
			go d.handle(c)
		}
	}()
	return ln, nil
}

// 协议：一行请求，一行 JSON 响应。
//
//	"PING"                    -> 仅查询
//	"JOIN ws://... token"     -> 查询 + 请成员改连到主任的 signal（空格分隔，signal 不含空格）
func (d *DiscoveryServer) handle(c *net.TCPConn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil && line == "" {
		return
	}
	line = strings.TrimSpace(line)
	parts := strings.Fields(line)
	if len(parts) == 0 || parts[0] != discoverMagic {
		return
	}
	// JOIN：请成员改连到主任提供的信令地址
	if len(parts) >= 4 && parts[1] == "JOIN" && d.onClaim != nil && strings.HasPrefix(parts[2], "ws") {
		d.onClaim(parts[2], parts[3])
	}
	info := d.snapshot()
	b, _ := json.Marshal(info)
	c.Write(append(b, '\n'))
}

// ProbeLAN 主任端用：扫描本机所在 /24 网段的 discoverPort，
// 收集所有回应的成员。返回 []DiscoveryInfo（带 IP 字段）。
// 并发 64，单 IP 超时 220ms，整个 /24 约 1~2 秒。
func ProbeLAN(port int, timeout time.Duration) []DiscoveredPeer {
	localIP := lanIPv4()
	if localIP == "" || localIP == "127.0.0.1" {
		return nil
	}
	ip := net.ParseIP(localIP).To4()
	if ip == nil {
		return nil
	}
	// 注意：localIP 已是 4 字节（To4），直接用 ip[0:3] 作网段前三位。
	// 不能用 net.IPv4(...) 再取下标——那返回 16 字节，前 12 位是 0/ff，会扫错网段。
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		out  []DiscoveredPeer
		sema = make(chan struct{}, 64)
	)
	if timeout <= 0 {
		timeout = 220 * time.Millisecond
	}
	for i := 1; i <= 254; i++ {
		target := fmt.Sprintf("%d.%d.%d.%d", ip[0], ip[1], ip[2], i)
		// 不跳过本机：主任和成员同一台机器时（自测/单机演示）也能扫到自己
		wg.Add(1)
		go func(host string) {
			defer wg.Done()
			sema <- struct{}{}
			defer func() { <-sema }()
			if p, ok := probeOne(host, port, timeout); ok {
				mu.Lock()
				out = append(out, p)
				mu.Unlock()
			}
		}(target)
	}
	wg.Wait()
	return out
}

type DiscoveredPeer struct {
	DiscoveryInfo
	IP string `json:"ip"`
}

func probeOne(host string, port int, timeout time.Duration) (DiscoveredPeer, bool) {
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	c, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return DiscoveredPeer{}, false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(timeout + 200*time.Millisecond))
	fmt.Fprintf(c, "%s\n", discoverMagic)
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return DiscoveredPeer{}, false
	}
	var info DiscoveryInfo
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &info); err != nil {
		return DiscoveredPeer{}, false
	}
	if info.Name == "" {
		info.Name = host
	}
	if info.OS == "" {
		info.OS = "?"
	}
	return DiscoveredPeer{DiscoveryInfo: info, IP: host}, true
}

// lanIPv4 取本机局域网 IPv4（优先 192.168，其次 10./172.16-31）
func lanIPv4() string {
	ifs, err := net.Interfaces()
	if err != nil {
		return ""
	}
	best := ""
	for _, it := range ifs {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := it.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if ip[0] == 192 && ip[1] == 168 {
				return ip.String()
			}
			if best == "" && (ip[0] == 10 || (ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31)) {
				best = ip.String()
			}
		}
	}
	return best
}
