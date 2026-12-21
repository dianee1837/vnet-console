package main

// ============================================================
// peer.go —— P2P 节点库（agent 与 mcp 共用）
// - 连信令服务器，注册自己，拿到节点列表
// - 与对方建立 WebRTC DataChannel 直连（打洞成功 = 不损失网速）
// - 打洞失败时自动降级：数据经信令服务器 relay 转发（一定能连上，但走服务端）
// - 业务层只需 PeerNode.Send / OnData，不关心底层是直连还是中继
// ============================================================

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
)

const maxMsg = 60000 // 单条消息大小上限（DataChannel 限制），业务层需分片

type PeerLink struct {
	id      string
	pc      *webrtc.PeerConnection
	dc      *webrtc.DataChannel
	dcOpen  bool
	mu      sync.RWMutex
	tryRelay bool
}

func (l *PeerLink) isOpen() bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.dcOpen
}

type PeerNode struct {
	signalURL string
	token     string
	name      string
	role      string
	osName    string
	turnURL   string
	turnUser  string
	turnPass  string

	ws     *websocket.Conn
	wsMu   sync.Mutex
	done   chan struct{}
	once   sync.Once

	id     string
	peersMu sync.RWMutex
	peers  map[string]*PeerLink
	roster map[string]SignalPeer

	OnData  func(fromID string, data []byte)
	OnRoster func(list []SignalPeer)

	logf func(format string, args ...interface{})
}

func (n *PeerNode) logfDefault(format string, args ...interface{}) {
	log.Printf(format, args...)
}

func NewPeerNode(signalURL, token, name, role, osName string) *PeerNode {
	n := &PeerNode{
		signalURL: signalURL, token: token, name: name, role: role, osName: osName,
		done: make(chan struct{}),
		peers: map[string]*PeerLink{},
		roster: map[string]SignalPeer{},
	}
	n.logf = n.logfDefault
	// 从环境变量读取可选 TURN
	n.turnURL = os.Getenv("VNET_TURN_URL")
	n.turnUser = os.Getenv("VNET_TURN_USER")
	n.turnPass = os.Getenv("VNET_TURN_PASS")
	return n
}

func (n *PeerNode) Stop() { n.once.Do(func() { close(n.done) }) }

func (n *PeerNode) rtcConfig() webrtc.Configuration {
	cfg := webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{
			{URLs: []string{"stun:stun.qq.com:3478"}},
			{URLs: []string{"stun:stun.miwifi.com:3478"}},
		},
	}
	if n.turnURL != "" {
		s := webrtc.ICEServer{URLs: []string{n.turnURL}}
		if n.turnUser != "" {
			s.Username = n.turnUser
			s.Credential = n.turnPass
		}
		cfg.ICEServers = append(cfg.ICEServers, s)
	}
	return cfg
}

func (n *PeerNode) sendSig(m SigMsg) error {
	n.wsMu.Lock()
	defer n.wsMu.Unlock()
	if n.ws == nil {
		return fmt.Errorf("signal not connected")
	}
	n.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return n.ws.WriteJSON(m)
}

// Start 连接信令并阻塞运行，直到 Stop
func (n *PeerNode) Start() error {
	u, err := url.Parse(n.signalURL)
	if err != nil {
		return err
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return fmt.Errorf("signal url must be ws:// or wss://")
	}
	q := u.Query()
	if n.token != "" {
		q.Set("token", n.token)
	}
	u.RawQuery = q.Encode()

	d := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	conn, _, err := d.Dial(u.String(), nil)
	if err != nil {
		return fmt.Errorf("connect signal: %w", err)
	}
	n.ws = conn
	conn.SetReadLimit(2 << 20)
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return nil
	})
	conn.SetPingHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return conn.WriteControl(websocket.PongMessage, []byte{}, time.Now().Add(5*time.Second))
	})
	conn.SetReadDeadline(time.Now().Add(90 * time.Second))

	if err := n.sendSig(SigMsg{T: "hello", Name: n.name, Role: n.role, OS: n.osName}); err != nil {
		return err
	}

	// 心跳：每 25s 发 ping，保住 NAT/防火墙/空闲过滤
	go func() {
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-n.done:
				return
			case <-t.C:
				_ = conn.WriteControl(websocket.PingMessage,
					[]byte{}, time.Now().Add(5*time.Second))
			}
		}
	}()

	// 自动重连读循环放这里（简化：断线返回错误，由调用方决定是否重启）
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			select {
			case <-n.done:
				return nil
			default:
			}
			return fmt.Errorf("signal read: %w", err)
		}
		var m SigMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		n.handleSig(m)
	}
}

func (n *PeerNode) handleSig(m SigMsg) {
	switch m.T {
	case "welcome":
		n.id = m.ID
		n.logf("已接入信令，我的 id=%s", m.ID)
		n.updateRoster(m.Peers)
	case "peers":
		n.updateRoster(m.Peers)
	case "bye":
		n.peersMu.Lock()
		if l := n.peers[m.From]; l != nil {
			if l.pc != nil {
				_ = l.pc.Close()
			}
			delete(n.peers, m.From)
		}
		n.peersMu.Unlock()
		n.logf("节点下线 %s", m.From)
	case "offer":
		go n.onOffer(m.From, m.Data)
	case "answer":
		n.onAnswer(m.From, m.Data)
	case "candidate":
		n.onCandidate(m.From, m.Data)
	case "relay":
		var c struct {
			Payload string `json:"payload"`
		}
		if json.Unmarshal(m.Data, &c) == nil && c.Payload != "" {
			if raw, err := base64.StdEncoding.DecodeString(c.Payload); err == nil && n.OnData != nil {
				n.OnData(m.From, raw)
			}
		}
	case "pong":
		// ignore
	case "error":
		n.logf("信令错误: %s", m.Msg)
	}
}

func (n *PeerNode) updateRoster(list []SignalPeer) {
	n.peersMu.Lock()
	n.roster = map[string]SignalPeer{}
	for _, p := range list {
		n.roster[p.ID] = p
	}
	n.peersMu.Unlock()
	if n.OnRoster != nil {
		n.OnRoster(list)
	}
	// 只由 mcp（主人机）主动发起，agent 被动等 offer。
	// 双方同时发 offer 会造成 glare（have-local-offer 状态冲突），P2P 永远建不起来 → 只能走中继。
	if n.role == "mcp" {
		for _, p := range list {
			if p.ID == n.id {
				continue
			}
			if p.Role == "agent" {
				go n.ensureLink(p.ID, true)
			}
		}
	}
}

func (n *PeerNode) getLink(id string) *PeerLink {
	n.peersMu.RLock()
	defer n.peersMu.RUnlock()
	return n.peers[id]
}

func (n *PeerNode) ensureLink(id string, initiate bool) *PeerLink {
	if l := n.getLink(id); l != nil {
		return l
	}
	n.peersMu.Lock()
	if l := n.peers[id]; l != nil {
		n.peersMu.Unlock()
		return l
	}
	l := &PeerLink{id: id}
	n.peers[id] = l
	n.peersMu.Unlock()

	pc, err := webrtc.NewPeerConnection(n.rtcConfig())
	if err != nil {
		n.logf("创建 PC 失败 %s: %v", id, err)
		return l
	}
	l.pc = pc

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		init := c.ToJSON()
		b, _ := json.Marshal(init)
		_ = n.sendSig(SigMsg{T: "candidate", To: id, Data: b})
	})

	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			l.mu.Lock()
			l.dcOpen = false
			l.mu.Unlock()
			n.logf("P2P %s 断开/失败(%s)，之后走中继", id, s)
		}
	})

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		n.bindDC(id, l, dc)
	})

	if initiate {
		dc, err := pc.CreateDataChannel("ctl", nil)
		if err != nil {
			n.logf("创建 DC 失败 %s: %v", id, err)
			return l
		}
		n.bindDC(id, l, dc)
		offer, err := pc.CreateOffer(nil)
		if err != nil {
			return l
		}
		if err := pc.SetLocalDescription(offer); err != nil {
			return l
		}
		b, _ := json.Marshal(map[string]string{"sdp": pc.LocalDescription().SDP})
		_ = n.sendSig(SigMsg{T: "offer", To: id, Data: b})
	}
	return l
}

func (n *PeerNode) bindDC(id string, l *PeerLink, dc *webrtc.DataChannel) {
	l.mu.Lock()
	l.dc = dc
	l.mu.Unlock()
	dc.OnOpen(func() {
		l.mu.Lock()
		l.dcOpen = true
		l.tryRelay = false
		l.mu.Unlock()
		n.logf("P2P 直连建立 %s（不经过服务器，不损失网速）", id)
	})
	dc.OnClose(func() {
		l.mu.Lock()
		l.dcOpen = false
		l.mu.Unlock()
	})
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		if n.OnData != nil {
			n.OnData(id, msg.Data)
		}
	})
}

func (n *PeerNode) onOffer(from string, raw json.RawMessage) {
	var d struct{ SDP string `json:"sdp"` }
	if json.Unmarshal(raw, &d) != nil || d.SDP == "" {
		return
	}
	l := n.ensureLink(from, false)
	if l == nil || l.pc == nil {
		return
	}
	if err := l.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: d.SDP}); err != nil {
		n.logf("set offer 失败 %s: %v", from, err)
		return
	}
	answer, err := l.pc.CreateAnswer(nil)
	if err != nil {
		return
	}
	if err := l.pc.SetLocalDescription(answer); err != nil {
		return
	}
	b, _ := json.Marshal(map[string]string{"sdp": l.pc.LocalDescription().SDP})
	_ = n.sendSig(SigMsg{T: "answer", To: from, Data: b})
}

func (n *PeerNode) onAnswer(from string, raw json.RawMessage) {
	var d struct{ SDP string `json:"sdp"` }
	if json.Unmarshal(raw, &d) != nil || d.SDP == "" {
		return
	}
	l := n.getLink(from)
	if l == nil || l.pc == nil {
		return
	}
	_ = l.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: d.SDP})
}

func (n *PeerNode) onCandidate(from string, raw json.RawMessage) {
	var init webrtc.ICECandidateInit
	if json.Unmarshal(raw, &init) != nil || init.Candidate == "" {
		return
	}
	l := n.getLink(from)
	if l == nil || l.pc == nil {
		return
	}
	_ = l.pc.AddICECandidate(init)
}

// Send 发给指定节点：优先 P2P 直连，未连上则经信令中继
func (n *PeerNode) Send(toID string, data []byte) error {
	if len(data) > maxMsg {
		return fmt.Errorf("message too large: %d > %d", len(data), maxMsg)
	}
	l := n.getLink(toID)
	if l != nil && l.isOpen() {
		l.mu.RLock()
		dc := l.dc
		l.mu.RUnlock()
		if dc != nil {
			return dc.Send(data)
		}
	}
	// 中继兜底：base64 后经信令转发
	payload := base64.StdEncoding.EncodeToString(data)
	b, _ := json.Marshal(map[string]string{"payload": payload})
	return n.sendSig(SigMsg{T: "relay", To: toID, Data: b})
}

// Route 返回当前到某节点的链路类型（给状态显示用）
func (n *PeerNode) Route(toID string) string {
	l := n.getLink(toID)
	if l != nil && l.isOpen() {
		return "p2p"
	}
	return "relay"
}

func (n *PeerNode) MyID() string { return n.id }

func stripWSS(s string) string {
	return strings.TrimSpace(s)
}
