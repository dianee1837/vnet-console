package main

// ============================================================
// signal.go —— 信令服务器
// 只做"介绍"：节点注册、节点列表、WebRTC offer/answer/candidate 转发、
// 以及 P2P 打洞失败时的中继兜底（relay）。
// 不接触任何业务数据内容，数据量极小。
// ============================================================

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type SignalPeer struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Role  string `json:"role"`  // "agent" | "mcp" | "view" | "vnet"
	OS    string `json:"os"`
	Mode  string `json:"mode,omitempty"` // vnet: "l2" / "l3"
	IP    string `json:"ip,omitempty"`   // vnet 虚拟 IP
	MAC   string `json:"mac,omitempty"`  // vnet 虚拟 MAC（l2）
	conn  *websocket.Conn
	send  chan []byte
	done  chan struct{}
	once  sync.Once
}

func (p *SignalPeer) stop() { p.once.Do(func() { close(p.done) }) }

func (p *SignalPeer) enqueue(b []byte) {
	select {
	case <-p.done:
		return
	default:
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	select {
	case p.send <- cp:
	case <-p.done:
	default: // 队列满，丢这条信令，连接保活
	}
}

func (p *SignalPeer) writeLoop() {
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-p.done:
			return
		case msg := <-p.send:
			p.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := p.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-tick.C:
			p.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := p.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

// SigMsg 信令信封：所有消息都走这个结构
type SigMsg struct {
	T     string          `json:"t"`               // hello/welcome/peers/offer/answer/candidate/relay/bye/error
	From  string          `json:"from,omitempty"`
	To    string          `json:"to,omitempty"`
	ID    string          `json:"id,omitempty"`    // 服务端分配的新 id
	Name  string          `json:"name,omitempty"`
	Role  string          `json:"role,omitempty"`
	OS    string          `json:"os,omitempty"`
	Mode  string          `json:"mode,omitempty"`
	IP    string          `json:"ip,omitempty"`
	MAC   string          `json:"mac,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`  // offer/answer/candidate 的载荷，或 relay 的二进制(base64)
	Peers []SignalPeer    `json:"peers,omitempty"`
	Msg   string          `json:"msg,omitempty"`
}

type SignalServer struct {
	mu     sync.RWMutex
	peers  map[string]*SignalPeer
	token  string
	relay  bool // 是否允许中继兜底
}

func newSignalServer(token string, relay bool) *SignalServer {
	return &SignalServer{peers: map[string]*SignalPeer{}, token: token, relay: relay}
}

func (s *SignalServer) snapshot() []SignalPeer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SignalPeer, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, SignalPeer{ID: p.ID, Name: p.Name, Role: p.Role, OS: p.OS, Mode: p.Mode, IP: p.IP, MAC: p.MAC})
	}
	return out
}

func (s *SignalServer) get(id string) *SignalPeer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.peers[id]
}

func (s *SignalServer) broadcastPeers() {
	list := s.snapshot()
	b, _ := json.Marshal(SigMsg{T: "peers", Peers: list})
	s.mu.RLock()
	targets := make([]*SignalPeer, 0, len(s.peers))
	for _, p := range s.peers {
		targets = append(targets, p)
	}
	s.mu.RUnlock()
	for _, p := range targets {
		p.enqueue(b)
	}
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var upgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

func (s *SignalServer) handleWS(w http.ResponseWriter, r *http.Request) {
	if s.token != "" && r.URL.Query().Get("token") != s.token {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Println("upgrade:", err)
		return
	}
	p := &SignalPeer{
		ID: newID(), conn: conn,
		send: make(chan []byte, 128), done: make(chan struct{}),
	}

	conn.SetReadLimit(1 << 20) // relay 帧最大 1MB
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return nil
	})
	conn.SetPingHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return conn.WriteControl(websocket.PongMessage, []byte{}, time.Now().Add(5*time.Second))
	})
	conn.SetReadDeadline(time.Now().Add(90 * time.Second))

	defer func() {
		p.stop()
		s.mu.Lock()
		if s.peers[p.ID] == p {
			delete(s.peers, p.ID)
		}
		s.mu.Unlock()
		conn.Close()
		// 通知其他人：有人下线（用 bye 消息带上 id）
		b, _ := json.Marshal(SigMsg{T: "bye", From: p.ID})
		s.mu.RLock()
		for _, q := range s.peers {
			q.enqueue(b)
		}
		s.mu.RUnlock()
		s.broadcastPeers()
		log.Printf("节点下线 %s", p.ID)
	}()

	go p.writeLoop()

	// 服务器主动心跳：保活 NAT/空闲过滤，浏览器/Go 客户端都会自动回 pong
	go func() {
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for range t.C {
			if err := conn.WriteControl(websocket.PingMessage,
				[]byte{}, time.Now().Add(5*time.Second)); err != nil {
				return
			}
		}
	}()

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var m SigMsg
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		switch m.T {
		case "hello":
			p.Name = m.Name
			p.Role = m.Role
			p.OS = m.OS
			p.Mode = m.Mode
			p.IP = m.IP
			p.MAC = m.MAC
			s.mu.Lock()
			s.peers[p.ID] = p
			s.mu.Unlock()
			welcome, _ := json.Marshal(SigMsg{T: "welcome", ID: p.ID, Peers: s.snapshot()})
			p.enqueue(welcome)
			s.broadcastPeers()
			log.Printf("节点上线 %s name=%s role=%s os=%s", p.ID, p.Name, p.Role, p.OS)

		case "offer", "answer", "candidate", "relay":
			// P2P 信令 + 中继兜底：一律按 To 转发，服务端不看内容
			if m.To == "" {
				continue
			}
			if m.T == "relay" && !s.relay {
				continue
			}
			target := s.get(m.To)
			if target == nil {
				errMsg, _ := json.Marshal(SigMsg{T: "error", To: p.ID, Msg: "peer not found: " + m.To})
				p.enqueue(errMsg)
				continue
			}
			forward := SigMsg{T: m.T, From: p.ID, To: m.To, Data: m.Data}
			b, _ := json.Marshal(forward)
			target.enqueue(b)

		case "ping":
			p.enqueue([]byte(`{"t":"pong"}`))

		default:
			// 忽略未知消息
		}
	}
}

func maskToken(t string) string {
	if len(t) <= 6 {
		return "****"
	}
	return t[:3] + "***" + t[len(t)-3:]
}

func runSignal(addr, token string, relay bool) {
	tok := token
	if tok == "" {
		tok = os.Getenv("VNET_TOKEN")
	}
	if tok == "" {
		b := make([]byte, 12)
		_, _ = rand.Read(b)
		tok = hex.EncodeToString(b)
		log.Printf("未设置 token，已随机生成：%s （发给所有客户端！）", tok)
	}
	s := newSignalServer(tok, relay)
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.handleWS)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "controlnet signal alive")
	})
	log.Printf("signal 启动 %s token=%s relay=%v", addr, maskToken(tok), relay)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}
