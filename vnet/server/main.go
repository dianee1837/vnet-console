package main

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ============================================================
// vnet-relay：L2(以太网帧) + L3(IP 包) 混合 WSS 中继
// - 电脑端 mode=l2：收发以太网帧，服务端按 MAC 转发 + ARP 代答
// - 手机端 mode=l3：收发 IP 包，服务端按 IP 转发
// - 桥接：L2->L3 剥以太网头；L3->L2 封以太网头（用网关 MAC）
// 安全：token 鉴权；每连接单写者 + 发送队列，杜绝并发写 panic
// ============================================================

var ffMAC = []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}

const (
	ethIPv4 = 0x0800
	ethARP  = 0x0806
)

type Client struct {
	id     string
	conn   *websocket.Conn
	mode   string // "l2" | "l3"
	ip     net.IP
	mac    net.HardwareAddr
	name   string
	send   chan []byte
	done   chan struct{}
	once   sync.Once
}

func (c *Client) stop() { c.once.Do(func() { close(c.done) }) }

func (c *Client) enqueue(b []byte) {
	select {
	case <-c.done:
		return
	default:
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	select {
	case c.send <- cp:
	case <-c.done:
	default: // 队列满：丢这一帧，保连接活着
	}
}

func (c *Client) writeLoop() {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-c.done:
			return
		case msg := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.BinaryMessage, msg); err != nil {
				return
			}
		case <-tick.C:
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

type Server struct {
	mu      sync.RWMutex
	clients map[string]*Client
	byIP    map[string]*Client
	byMAC   map[string]*Client
	token   string
	gwMAC   net.HardwareAddr
}

func newServer(token string) *Server {
	gw, _ := net.ParseMAC("02:00:00:00:00:01") // 本地管理地址，不会和真实网卡冲突
	return &Server{
		clients: map[string]*Client{},
		byIP:    map[string]*Client{},
		byMAC:   map[string]*Client{},
		token:   token,
		gwMAC:   gw,
	}
}

func (s *Server) getByIP(ip string) *Client {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.byIP[ip]
}

func (s *Server) getByMAC(mac string) *Client {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.byMAC[mac]
}

func (s *Server) setByMAC(mac string, c *Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byMAC[mac] == nil {
		s.byMAC[mac] = c
	}
}

// register：处理 IP/MAC 冲突（同地址后到的踢掉先到的）
func (s *Server) register(c *Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kick := map[*Client]bool{}
	if old := s.byIP[c.ip.String()]; old != nil {
		kick[old] = true
	}
	if c.mode == "l2" {
		if old := s.byMAC[c.mac.String()]; old != nil {
			kick[old] = true
		}
	}
	for k := range kick {
		delete(s.clients, k.id)
		delete(s.byIP, k.ip.String())
		if k.mode == "l2" {
			delete(s.byMAC, k.mac.String())
		}
		k.stop()
	}
	s.clients[c.id] = c
	s.byIP[c.ip.String()] = c
	if c.mode == "l2" {
		s.byMAC[c.mac.String()] = c
	}
}

func (s *Server) unregister(c *Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur := s.clients[c.id]; cur == c {
		delete(s.clients, c.id)
		delete(s.byIP, c.ip.String())
		if c.mode == "l2" && s.byMAC[c.mac.String()] == c {
			delete(s.byMAC, c.mac.String())
		}
	}
}

func (s *Server) peerCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.clients)
}

// ---------- 泛洪 ----------
func (s *Server) floodL2(from *Client, frame []byte) {
	s.mu.RLock()
	var targets []*Client
	for _, c := range s.clients {
		if c.mode == "l2" && c != from {
			targets = append(targets, c)
		}
	}
	s.mu.RUnlock()
	for _, t := range targets {
		t.enqueue(frame)
	}
}

func (s *Server) floodL3(from *Client, packet []byte) {
	s.mu.RLock()
	var targets []*Client
	for _, c := range s.clients {
		if c.mode == "l3" && c != from {
			targets = append(targets, c)
		}
	}
	s.mu.RUnlock()
	for _, t := range targets {
		t.enqueue(packet)
	}
}

// ---------- 以太网帧处理（L2） ----------
func isBroadcastMAC(m []byte) bool {
	return len(m) == 6 && bytes.Equal(m, ffMAC)
}
func isMulticastMAC(m []byte) bool {
	return len(m) > 0 && m[0]&1 == 1
}

func clone(b []byte) []byte {
	c := make([]byte, len(b))
	copy(c, b)
	return c
}

func (s *Server) handleL2Frame(from *Client, frame []byte) {
	if len(frame) < 14 {
		return
	}
	srcMAC := frame[6:12]
	dstMAC := frame[0:6]
	etype := binary.BigEndian.Uint16(frame[12:14])

	// 学习源 MAC -> 客户端
	s.setByMAC(net.HardwareAddr(srcMAC).String(), from)

	// ARP：代答或泛洪
	if etype == ethARP {
		if len(frame) >= 42 {
			oper := binary.BigEndian.Uint16(frame[20:22]) // 14 + 6
			if oper == 1 {
				s.handleARPRequest(from, frame)
				return
			}
		}
		s.forwardL2ByMAC(from, dstMAC, frame)
		return
	}

	// IPv4：按目的 IP 决定 L2 直转 / 桥到 L3 / 泛洪
	if etype == ethIPv4 && len(frame) >= 34 {
		dstIP := net.IP(frame[30:34]).String() // 14 + 16
		if dstIP == "255.255.255.255" || bytes.HasSuffix([]byte(dstIP), []byte(".255")) {
			// 广播：泛洪 L2，并剥头发给所有 L3
			s.floodL2(from, frame)
			s.floodL3(nil, frame[14:])
			return
		}
		if target := s.getByIP(dstIP); target != nil {
			if target.mode == "l2" {
				s.forwardL2ByMAC(from, dstMAC, frame)
			} else {
				target.enqueue(clone(frame[14:])) // 剥以太网头 -> 纯 IP 包
			}
			return
		}
		// 未知单播：泛洪（交换机行为）
		s.floodL2(from, frame)
		return
	}

	s.forwardL2ByMAC(from, dstMAC, frame)
}

func (s *Server) forwardL2ByMAC(from *Client, dstMAC []byte, frame []byte) {
	if isBroadcastMAC(dstMAC) || isMulticastMAC(dstMAC) {
		s.floodL2(from, frame)
		return
	}
	if t := s.getByMAC(net.HardwareAddr(dstMAC).String()); t != nil && t != from {
		t.enqueue(frame)
	} else {
		s.floodL2(from, frame) // 未知目的泛洪
	}
}

// ARP 代答：让 L2 客户端能解析所有节点（含没有 MAC 的 L3 手机）
func (s *Server) handleARPRequest(from *Client, frame []byte) {
	arp := frame[14:]
	if len(arp) < 28 {
		return
	}
	oper := binary.BigEndian.Uint16(arp[6:8])
	if oper != 1 {
		return
	}
	reqSHA := arp[8:14]   // 请求方 MAC
	reqSPA := arp[14:18]  // 请求方 IP
	targetIP := net.IP(arp[24:28]).String()

	target := s.getByIP(targetIP)
	var replyMAC net.HardwareAddr
	if target == nil {
		s.floodL2(from, frame) // 不知道就泛洪，让真机自己答
		return
	} else if target.mode == "l2" {
		replyMAC = target.mac
	} else {
		replyMAC = s.gwMAC // L3 手机没有 MAC，用网关 MAC 代答，服务端负责桥接
	}
	from.enqueue(padFrame(buildARPReply(reqSHA, reqSPA, replyMAC, arp[24:28])))
}

func buildARPReply(reqSHA, reqSPA, replyMAC, targetIP []byte) []byte {
	b := make([]byte, 42) // 以太网头 14 + ARP 28
	copy(b[0:6], reqSHA)
	copy(b[6:12], replyMAC)
	binary.BigEndian.PutUint16(b[12:14], ethARP)
	a := b[14:]
	binary.BigEndian.PutUint16(a[0:2], 1)      // 硬件类型：以太网
	binary.BigEndian.PutUint16(a[2:4], ethIPv4) // 协议类型：IPv4
	a[4] = 6                                   // MAC 长度
	a[5] = 4                                   // IP 长度
	binary.BigEndian.PutUint16(a[6:8], 2)       // 操作码：reply
	copy(a[8:14], replyMAC)
	copy(a[14:18], targetIP)
	copy(a[18:24], reqSHA)
	copy(a[24:28], reqSPA)
	return b
}

func buildEthFrame(dstMAC, srcMAC net.HardwareAddr, etype uint16, payload []byte) []byte {
	b := make([]byte, 14+len(payload))
	copy(b[0:6], dstMAC)
	copy(b[6:12], srcMAC)
	binary.BigEndian.PutUint16(b[12:14], etype)
	copy(b[14:], payload)
	return b
}

func padFrame(b []byte) []byte {
	if len(b) < 60 {
		return append(b, make([]byte, 60-len(b))...)
	}
	return b
}

// ---------- IP 包处理（L3） ----------
func (s *Server) handleL3Packet(from *Client, packet []byte) {
	if len(packet) < 20 {
		return
	}
	dstIP := net.IP(packet[16:20]).String()
	if dstIP == "255.255.255.255" || bytes.HasSuffix([]byte(dstIP), []byte(".255")) {
		s.floodL3(from, packet)
		eth := buildEthFrame(net.HardwareAddr(ffMAC), s.gwMAC, ethIPv4, packet)
		s.floodL2(nil, eth)
		return
	}
	if target := s.getByIP(dstIP); target != nil {
		if target.mode == "l3" {
			target.enqueue(packet)
		} else {
			// 封以太网帧交给 L2 电脑
			target.enqueue(buildEthFrame(target.mac, s.gwMAC, ethIPv4, packet))
		}
		return
	}
	s.floodL3(from, packet) // 未知单播泛洪
}

// ---------- WebSocket 接入 ----------
var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

func (s *Server) wsHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("token") != s.token {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	mode := q.Get("mode")
	if mode != "l2" && mode != "l3" {
		http.Error(w, "bad mode", http.StatusBadRequest)
		return
	}
	ip := net.ParseIP(q.Get("ip"))
	if ip == nil || ip.To4() == nil {
		http.Error(w, "bad ip", http.StatusBadRequest)
		return
	}
	c := &Client{
		id:   fmt.Sprintf("%d", time.Now().UnixNano()),
		mode: mode,
		ip:   ip.To4(),
		name: q.Get("name"),
		send: make(chan []byte, 256),
		done: make(chan struct{}),
	}
	if mode == "l2" {
		mac, err := net.ParseMAC(q.Get("mac"))
		if err != nil {
			http.Error(w, "bad mac", http.StatusBadRequest)
			return
		}
		c.mac = mac
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Println("upgrade:", err)
		return
	}
	c.conn = conn

	welcome := map[string]interface{}{
		"t": "welcome", "ok": true, "id": c.id,
		"ip": c.ip.String(), "mode": c.mode,
		"gwIP": "10.66.0.1", "gwMAC": s.gwMAC.String(),
		"peers": s.peerCount() + 1,
	}
	if err := conn.WriteJSON(welcome); err != nil {
		conn.Close()
		return
	}

	s.register(c)
	log.Printf("节点上线 %s %s %s ip=%s mac=%s", c.id, c.mode, c.name, c.ip, c.mac)

	go c.writeLoop()

	conn.SetReadLimit(2000)
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return nil
	})
	conn.SetReadDeadline(time.Now().Add(90 * time.Second))

	defer func() {
		c.stop()
		s.unregister(c)
		conn.Close()
		log.Printf("节点下线 %s %s", c.id, c.name)
	}()

	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if mt != websocket.BinaryMessage {
			continue
		}
		if c.mode == "l2" {
			s.handleL2Frame(c, data)
		} else {
			s.handleL3Packet(c, data)
		}
	}
}

func randomToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func main() {
	addr := flag.String("addr", "", "监听地址（留空用 PORT 环境变量，再退 :7860）")
	token := flag.String("token", "", "鉴权 token（留空用环境变量 VNET_TOKEN 或自动生成）")
	flag.Parse()

	tok := *token
	if tok == "" {
		tok = os.Getenv("VNET_TOKEN")
	}
	if tok == "" {
		tok = randomToken()
		log.Printf("未设置 token，已随机生成：%s （记下来发给客户端！）", tok)
	}

	// 云平台（Render 等）通过 PORT 环境变量指定监听端口
	ad := *addr
	if ad == "" {
		ad = os.Getenv("PORT")
	}
	if ad == "" {
		ad = ":7860"
	} else if !strings.HasPrefix(ad, ":") {
		ad = ":" + ad
	}

	s := newServer(tok)

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.wsHandler)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, "vnet-relay alive")
	})

	log.Printf("vnet-relay 启动 %s token=%s", ad, maskToken(tok))
	if err := http.ListenAndServe(ad, mux); err != nil {
		log.Fatal(err)
	}
}

func maskToken(t string) string {
	if len(t) <= 6 {
		return "****"
	}
	return t[:3] + "***" + t[len(t)-3:]
}
