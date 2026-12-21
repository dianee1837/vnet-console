package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/songgao/water"
)

// ============================================================
// vnet-client：把本机虚拟网卡接到 WSS 中继
// - Linux/Windows：TAP（L2，以太网帧），mode=l2
// - macOS：utun（L3，IP 包），mode=l3  —— macOS 真 TAP 需 feth+pcap，
//   太折腾；服务端已做 L2<->L3 桥接，用 utun 一样能和电脑/手机互通。
// 需要管理员权限建网卡（sudo / 管理员 CMD）。
// ============================================================

type Config struct {
	Server string // wss://host:443/ws
	Token  string
	IP     string // 10.66.0.x
	MAC    string // 仅 L2 需要
	MTU    int
	P2P    bool // true: 数据走 WebRTC 直连，服务器只做信令/兜底
}

// 平台决定设备类型
func deviceType() (water.DeviceType, string) {
	if runtime.GOOS == "darwin" {
		return water.TUN, "l3"
	}
	return water.TAP, "l2"
}

func main() {
	srv := flag.String("server", "", "WSS 地址, 如 wss://vnet.example.com/ws")
	token := flag.String("token", "", "鉴权 token")
	ip := flag.String("ip", "", "本机虚拟 IP, 如 10.66.0.2")
	mac := flag.String("mac", "", "本机虚拟 MAC (Linux/Windows L2 必填, 如 02:00:00:00:00:02)")
	mtu := flag.Int("mtu", 1500, "MTU")
	p2p := flag.Bool("p2p", false, "数据走 WebRTC P2P 直连（服务器只做信令+兜底中继，不损失网速）")
	flag.Parse()

	if *srv == "" || *token == "" || *ip == "" {
		log.Fatal("必须提供 -server / -token / -ip")
	}
	cfg := Config{Server: *srv, Token: *token, IP: *ip, MAC: *mac, MTU: *mtu, P2P: *p2p}
	if net.ParseIP(cfg.IP) == nil {
		log.Fatal("-ip 不是合法 IP")
	}

	devType, mode := deviceType()
	if devType == water.TAP {
		if _, err := net.ParseMAC(cfg.MAC); err != nil {
			log.Fatal("Linux/Windows 必须提供合法 -mac")
		}
	}

	log.Printf("平台=%s 设备=%v mode=%s ip=%s p2p=%v", runtime.GOOS, devType, mode, cfg.IP, cfg.P2P)

	// 连接中继，带指数退避重连。每次重建网卡，避免断线后残留 reader。
	backoff := time.Second
	for {
		ifce, err := water.New(water.Config{DeviceType: devType})
		if err != nil {
			log.Fatalf("创建虚拟网卡失败(需要 sudo/管理员?): %v", err)
		}
		log.Printf("虚拟网卡: %s", ifce.Name())
		if err := configureInterface(ifce.Name(), cfg.IP, cfg.MTU, cfg.MAC); err != nil {
			log.Printf("警告: 配置网卡失败 %v (可手动配置)", err)
		}

		if cfg.P2P {
			err = runP2PSession(cfg, ifce, mode)
		} else {
			err = runSession(cfg, ifce, mode)
		}
		_ = ifce.Close()

		log.Printf("会话中断: %v, %.0fs 后重连", err, backoff.Seconds())
		time.Sleep(backoff)
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func runSession(cfg Config, ifce *water.Interface, mode string) error {
	u, err := url.Parse(cfg.Server)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("token", cfg.Token)
	q.Set("mode", mode)
	q.Set("ip", cfg.IP)
	q.Set("name", hostname())
	if mode == "l2" {
		q.Set("mac", cfg.MAC)
	}
	u.RawQuery = q.Encode()

	conn, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		return fmt.Errorf("连接中继失败: %w", err)
	}
	defer conn.Close()
	log.Printf("已连接中继 %s", u.Host)

	// 读 welcome
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, hello, err := conn.ReadMessage()
	if err != nil {
		return err
	}
	conn.SetReadDeadline(time.Time{})
	log.Printf("中继欢迎: %s", hello)

	done := make(chan error, 2)

	// 网卡 -> WSS
	go func() {
		buf := make([]byte, 2000)
		for {
			n, err := ifce.Read(buf)
			if err != nil {
				done <- fmt.Errorf("读网卡失败: %w", err)
				return
			}
			if n <= 0 {
				continue
			}
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.BinaryMessage, buf[:n]); err != nil {
				done <- fmt.Errorf("发中继失败: %w", err)
				return
			}
		}
	}()

	// WSS -> 网卡
	go func() {
		conn.SetPongHandler(func(string) error {
			conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			return nil
		})
		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		for {
			mt, data, err := conn.ReadMessage()
			if err != nil {
				done <- fmt.Errorf("读中继失败: %w", err)
				return
			}
			if mt != websocket.BinaryMessage {
				continue
			}
			if _, err := ifce.Write(data); err != nil {
				done <- fmt.Errorf("写网卡失败: %w", err)
				return
			}
		}
	}()

	// 心跳
	go func() {
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for range t.C {
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}()

	return <-done
}

// runP2PSession：服务器只做信令；帧按目标 IP/MAC 点对点发送，未建连时自动中继。
func runP2PSession(cfg Config, ifce *water.Interface, mode string) error {
	node := NewVnetPeer(cfg.Server, cfg.Token, hostname(), "vnet", runtime.GOOS, mode, cfg.IP, cfg.MAC)
	defer node.Stop()

	node.OnData = func(from string, data []byte) {
		if _, err := ifce.Write(data); err != nil {
			log.Printf("写网卡失败(来自 %s): %v", from, err)
		}
	}

	done := make(chan error, 2)
	go func() { done <- node.Start() }()
	go func() {
		buf := make([]byte, 2000)
		for {
			n, err := ifce.Read(buf)
			if err != nil {
				done <- fmt.Errorf("读网卡失败: %w", err)
				return
			}
			if n <= 0 {
				continue
			}
			routeFrame(mode, buf[:n], node)
		}
	}()
	return <-done
}

// routeFrame：按二层 MAC 或三层 IP 找目标节点；广播/未知目标泛洪。
func routeFrame(mode string, frame []byte, node *VnetPeer) {
	roster := node.RosterSnapshot()
	if len(roster) == 0 {
		return
	}

	target := ""
	broadcast := false
	if mode == "l3" {
		if len(frame) < 20 || frame[0]>>4 != 4 {
			return
		}
		dip := net.IP(frame[16:20]).String()
		if dip == "255.255.255.255" || strings.HasSuffix(dip, ".255") {
			broadcast = true
		}
		for id, p := range roster {
			if p.IP == dip {
				target = id
				break
			}
		}
	} else {
		if len(frame) < 14 {
			return
		}
		dmac := net.HardwareAddr(frame[0:6]).String()
		if strings.EqualFold(dmac, "ff:ff:ff:ff:ff:ff") {
			broadcast = true
		}
		for id, p := range roster {
			if strings.EqualFold(p.MAC, dmac) {
				target = id
				break
			}
		}
	}

	if target != "" {
		if err := node.Send(target, frame); err != nil {
			log.Printf("发送帧失败 %s: %v", target, err)
		}
		return
	}
	if broadcast {
		for id := range roster {
			if err := node.Send(id, frame); err != nil {
				log.Printf("广播帧失败 %s: %v", id, err)
			}
		}
	}
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

// 配置虚拟网卡 IP / MTU / MAC（调用系统命令）
func configureInterface(name, ip string, mtu int, mac string) error {
	switch runtime.GOOS {
	case "linux":
		// TAP: 需先 ip addr + link up
		cmds := [][]string{
			{"ip", "addr", "add", ip + "/24", "dev", name},
			{"ip", "link", "set", "dev", name, "up"},
		}
		if mac != "" {
			cmds = append([][]string{{"ip", "link", "set", "dev", name, "address", mac}}, cmds...)
		}
		return runAll(cmds)
	case "darwin":
		// utun: ifconfig 设点对点地址
		gw := gatewayFor(ip)
		return runAll([][]string{
			{"ifconfig", name, "inet", ip, gw, "netmask", "255.255.255.0", "up"},
		})
	case "windows":
		// TAP-Windows: netsh（需管理员）
		return runAll([][]string{
			{"netsh", "interface", "ip", "set", "address", "name=", name, "static", ip, "255.255.255.0", "none"},
			{"netsh", "interface", "set", "interface", "name=", name, "admin=enabled"},
		})
	}
	return nil
}

func gatewayFor(ip string) string {
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return "10.66.0.1"
	}
	return parts[0] + "." + parts[1] + "." + parts[2] + ".1"
}

func runAll(cmds [][]string) error {
	for _, c := range cmds {
		out, err := exec.Command(c[0], c[1:]...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %v (%s)", strings.Join(c, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// keep binary import used (跨平台占位)
var _ = binary.BigEndian
