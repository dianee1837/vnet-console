package main

// ============================================================
// p2p.go —— vnet 的 P2P 数据面
// HF/Cloudflare 节点只负责信令；同一 mode 的 vnet 节点之间建立 WebRTC
// DataChannel，二层帧 / 三层包直接点对点传输，不经过服务器，不损失网速。
// 打洞失败时自动降级为信令 relay（服务器兜底）。
// ============================================================

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
)

const vnetMaxMsg = 60000

type SigMsg struct {
	T     string          `json:"t"`
	From  string          `json:"from,omitempty"`
	To    string          `json:"to,omitempty"`
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Role  string          `json:"role,omitempty"`
	OS    string          `json:"os,omitempty"`
	Mode  string          `json:"mode,omitempty"`
	IP    string          `json:"ip,omitempty"`
	MAC   string          `json:"mac,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
	Peers []SignalPeer    `json:"peers,omitempty"`
	Msg   string          `json:"msg,omitempty"`
}

type SignalPeer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
	OS   string `json:"os,omitempty"`
	Mode string `json:"mode,omitempty"`
	IP   string `json:"ip,omitempty"`
	MAC  string `json:"mac,omitempty"`
}

type vnetLink struct {
	id      string
	pc      *webrtc.PeerConnection
	dc      *webrtc.DataChannel
	dcOpen  bool
	mu      sync.RWMutex
}

func (l *vnetLink) isOpen() bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.dcOpen
}

type VnetPeer struct {
	signalURL string
	token     string
	name      string
	role      string
	osName    string
	mode      string
	ip        string
	mac       string

	turnURL  string
	turnUser string
	turnPass string

	ws   *websocket.Conn
	wsMu sync.Mutex
	done chan struct{}
	once sync.Once

	id      string
	peersMu sync.RWMutex
	peers   map[string]*vnetLink
	roster  map[string]SignalPeer

	OnData func(fromID string, data []byte)
	logf   func(format string, args ...interface{})
}

func newVnetID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func NewVnetPeer(signalURL, token, name, role, osName, mode, ip, mac string) *VnetPeer {
	n := &VnetPeer{
		signalURL: signalURL, token: token, name: name, role: role,
		osName: osName, mode: mode, ip: ip, mac: mac,
		done: make(chan struct{}),
		peers: map[string]*vnetLink{}, roster: map[string]SignalPeer{},
	}
	n.logf = func(format string, args ...interface{}) { log.Printf(format, args...) }
	n.turnURL = os.Getenv("VNET_TURN_URL")
	n.turnUser = os.Getenv("VNET_TURN_USER")
	n.turnPass = os.Getenv("VNET_TURN_PASS")
	return n
}

func (n *VnetPeer) Stop() { n.once.Do(func() { close(n.done) }) }

func (n *VnetPeer) rtcConfig() webrtc.Configuration {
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

func (n *VnetPeer) sendSig(m SigMsg) error {
	n.wsMu.Lock()
	defer n.wsMu.Unlock()
	if n.ws == nil {
		return fmt.Errorf("signal not connected")
	}
	n.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return n.ws.WriteJSON(m)
}

func (n *VnetPeer) Start() error {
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
	conn.SetReadDeadline(time.Now().Add(90 * time.Second))

	if err := n.sendSig(SigMsg{
		T: "hello", Name: n.name, Role: n.role, OS: n.osName,
		Mode: n.mode, IP: n.ip, MAC: n.mac,
	}); err != nil {
		return err
	}
	n.logf("vnet P2P 已接入信令 %s（节点只做信令/中继兜底）", u.Host)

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

func (n *VnetPeer) handleSig(m SigMsg) {
	switch m.T {
	case "welcome":
		n.id = m.ID
		n.logf("我的 vnet id=%s mode=%s ip=%s", m.ID, n.mode, n.ip)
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
	case "offer":
		go n.onOffer(m.From, m.Data)
	case "answer":
		n.onAnswer(m.From, m.Data)
	case "candidate":
		n.onCandidate(m.From, m.Data)
	case "relay":
		var c struct{ Payload string `json:"payload"` }
		if json.Unmarshal(m.Data, &c) == nil && c.Payload != "" {
			if raw, err := base64.StdEncoding.DecodeString(c.Payload); err == nil && n.OnData != nil {
				n.OnData(m.From, raw)
			}
		}
	case "error":
		n.logf("信令错误: %s", m.Msg)
	}
}

func (n *VnetPeer) updateRoster(list []SignalPeer) {
	n.peersMu.Lock()
	n.roster = map[string]SignalPeer{}
	for _, p := range list {
		n.roster[p.ID] = p
	}
	n.peersMu.Unlock()

	// 同 mode 的 vnet 节点才直连。由 id 小的那方主动发起，避免双方同时 offer 造成 glare。
	if n.role == "vnet" && n.id != "" {
		for _, p := range list {
			if p.ID == n.id || p.Role != "vnet" || p.Mode != n.mode {
				continue
			}
			if n.id < p.ID {
				go n.ensureLink(p.ID, true)
			}
		}
	}
}

func (n *VnetPeer) getLink(id string) *vnetLink {
	n.peersMu.RLock()
	defer n.peersMu.RUnlock()
	return n.peers[id]
}

func (n *VnetPeer) ensureLink(id string, initiate bool) *vnetLink {
	if l := n.getLink(id); l != nil {
		return l
	}
	n.peersMu.Lock()
	if l := n.peers[id]; l != nil {
		n.peersMu.Unlock()
		return l
	}
	l := &vnetLink{id: id}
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
		b, _ := json.Marshal(c.ToJSON())
		_ = n.sendSig(SigMsg{T: "candidate", To: id, Data: b})
	})
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			l.mu.Lock()
			l.dcOpen = false
			l.mu.Unlock()
			n.logf("P2P %s 断开/失败(%s)，自动走服务器中继", id, s)
		}
	})
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		n.bindDC(id, l, dc)
	})

	if initiate {
		dc, err := pc.CreateDataChannel("vnet", nil)
		if err != nil {
			n.logf("创建 DataChannel 失败 %s: %v", id, err)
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

func (n *VnetPeer) bindDC(id string, l *vnetLink, dc *webrtc.DataChannel) {
	l.mu.Lock()
	l.dc = dc
	l.mu.Unlock()
	dc.OnOpen(func() {
		l.mu.Lock()
		l.dcOpen = true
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

func (n *VnetPeer) onOffer(from string, raw json.RawMessage) {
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

func (n *VnetPeer) onAnswer(from string, raw json.RawMessage) {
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

func (n *VnetPeer) onCandidate(from string, raw json.RawMessage) {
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

// Send 优先 P2P 直连；未连上时经信令服务器 relay 兜底。
func (n *VnetPeer) Send(toID string, data []byte) error {
	if len(data) > vnetMaxMsg {
		return fmt.Errorf("frame too large: %d > %d", len(data), vnetMaxMsg)
	}
	if l := n.getLink(toID); l != nil && l.isOpen() {
		l.mu.RLock()
		dc := l.dc
		l.mu.RUnlock()
		if dc != nil {
			return dc.Send(data)
		}
	}
	payload := base64.StdEncoding.EncodeToString(data)
	b, _ := json.Marshal(map[string]string{"payload": payload})
	return n.sendSig(SigMsg{T: "relay", To: toID, Data: b})
}

// RosterSnapshot 返回同 mode 的 vnet 节点，用于按 IP/MAC 路由帧。
func (n *VnetPeer) RosterSnapshot() map[string]SignalPeer {
	n.peersMu.RLock()
	defer n.peersMu.RUnlock()
	out := map[string]SignalPeer{}
	for id, p := range n.roster {
		if p.Role == "vnet" && p.Mode == n.mode {
			out[id] = p
		}
	}
	return out
}

// Route 返回到某节点的链路类型，用于状态显示。
func (n *VnetPeer) Route(id string) string {
	if l := n.getLink(id); l != nil && l.isOpen() {
		return "p2p"
	}
	return "relay"
}

func (n *VnetPeer) MyID() string { return n.id }
