package main

// ============================================================
// scan.go —— 局域网成员扫描（跨平台，Windows/Mac 外壳共用）
// 主任软件调用 /api/lan/scan 扫同网段 7862 端口的成员 agent；
// /api/lan/join 把主任的 signal+token 推给某成员，让它切过来。
// 协议与 controlnet/discovery.go 完全一致。
// ============================================================

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const scanMagic = "VNET-lan-discover-1"
const scanPort = 7862

type scanPeer struct {
	V      int    `json:"v"`
	Name   string `json:"name"`
	OS     string `json:"os"`
	Role   string `json:"role"`
	Signal string `json:"signal"`
	Token  string `json:"token"`
	ID     string `json:"id,omitempty"`
	IP     string `json:"ip"`
}

func registerLanScan(mux *http.ServeMux) {
	mux.HandleFunc("/api/lan/scan", func(w http.ResponseWriter, r *http.Request) {
		peers := probeLAN(scanPort, 220*time.Millisecond)
		if peers == nil {
			peers = []scanPeer{}
		}
		writeJSON(w, map[string]any{"ok": true, "peers": peers, "lan": lanIPv4()}, nil)
	})
	mux.HandleFunc("/api/lan/join", func(w http.ResponseWriter, r *http.Request) {
		ip := r.FormValue("ip")
		sig := r.FormValue("signal")
		tok := r.FormValue("token")
		if ip == "" || sig == "" {
			writeJSON(w, nil, fmt.Errorf("缺少 ip 或 signal"))
			return
		}
		ok := joinPeer(ip, scanPort, sig, tok)
		if !ok {
			writeJSON(w, nil, fmt.Errorf("无法连接成员 %s 的发现端口（确认它已运行被控端）", ip))
			return
		}
		writeJSON(w, map[string]any{"ok": true}, nil)
	})
}

func probeLAN(port int, timeout time.Duration) []scanPeer {
	localIP := lanIPv4()
	if localIP == "" || localIP == "127.0.0.1" {
		return nil
	}
	ip := net.ParseIP(localIP).To4()
	if ip == nil {
		return nil
	}
	// localIP 经 To4() 是 4 字节，直接用 ip[0:3]；不能用 net.IPv4() 再取下标（那是 16 字节）
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		out  []scanPeer
		sema = make(chan struct{}, 64)
	)
	for i := 1; i <= 254; i++ {
		target := fmt.Sprintf("%d.%d.%d.%d", ip[0], ip[1], ip[2], i)
		// 不跳过本机：单机自测/演示时也能扫到自己
		wg.Add(1)
		go func(host string) {
			defer wg.Done()
			sema <- struct{}{}
			defer func() { <-sema }()
			if p, ok := probePeer(host, port, timeout); ok {
				mu.Lock()
				out = append(out, p)
				mu.Unlock()
			}
		}(target)
	}
	wg.Wait()
	return out
}

func probePeer(host string, port int, timeout time.Duration) (scanPeer, bool) {
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	c, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return scanPeer{}, false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(timeout + 200*time.Millisecond))
	fmt.Fprintf(c, "%s\n", scanMagic)
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return scanPeer{}, false
	}
	var p scanPeer
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &p); err != nil {
		return scanPeer{}, false
	}
	if p.Name == "" {
		p.Name = host
	}
	p.IP = host
	if p.Role == "" {
		p.Role = "agent"
	}
	return p, true
}

func joinPeer(host string, port int, signal, token string) bool {
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	c, err := net.DialTimeout("tcp", addr, 600*time.Millisecond)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	fmt.Fprintf(c, "%s JOIN %s %s\n", scanMagic, signal, token)
	buf := make([]byte, 64)
	_, _ = c.Read(buf)
	return true
}

// lanIPv4 取本机局域网 IPv4（Windows 外壳复用；与 srv_windows.go 的 lanIP 等价）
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
