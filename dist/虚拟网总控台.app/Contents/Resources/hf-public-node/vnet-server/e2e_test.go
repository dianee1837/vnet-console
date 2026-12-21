package main

import (
	"encoding/binary"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func dialNode(t *testing.T, base string, mode, ip, mac string) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(base, "http") + "/ws?token=tok&mode=" + mode + "&ip=" + ip + "&mac=" + mac + "&name=test"
	c, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial %s failed: %v", mode, err)
	}
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, data, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("read welcome failed: %v", err)
	}
	if !bytesContains(data, []byte(`"ok":true`)) {
		t.Fatalf("welcome not ok: %s", data)
	}
	return c
}

func bytesContains(b, sub []byte) bool {
	if len(sub) > len(b) {
		return false
	}
	for i := 0; i+len(sub) <= len(b); i++ {
		if bytesEqual(b[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}
func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func buildIPv4(src, dst string) []byte {
	p := make([]byte, 20)
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], 20)
	p[8] = 64
	p[9] = 1 // ICMP
	copy(p[12:16], net.ParseIP(src).To4())
	copy(p[16:20], net.ParseIP(dst).To4())
	return p
}

func buildARPReq(sha net.HardwareAddr, spa, tpa string) []byte {
	f := make([]byte, 42)
	copy(f[0:6], ffMAC)
	copy(f[6:12], sha)
	binary.BigEndian.PutUint16(f[12:14], ethARP)
	a := f[14:]
	binary.BigEndian.PutUint16(a[0:2], 1)
	binary.BigEndian.PutUint16(a[2:4], ethIPv4)
	a[4], a[5] = 6, 4
	binary.BigEndian.PutUint16(a[6:8], 1) // request
	copy(a[8:14], sha)
	copy(a[14:18], net.ParseIP(spa).To4())
	copy(a[24:28], net.ParseIP(tpa).To4())
	return f
}

func TestBridgeL2ToL3AndBack(t *testing.T) {
	s := newServer("tok")
	ts := httptest.NewServer(http.HandlerFunc(s.wsHandler))
	defer ts.Close()

	l2mac, _ := net.ParseMAC("02:00:00:00:00:02")
	l2 := dialNode(t, ts.URL, "l2", "10.66.0.2", l2mac.String())
	defer l2.Close()
	l3 := dialNode(t, ts.URL, "l3", "10.66.0.3", "")
	defer l3.Close()

	// 1) L2 发 ARP 请求问 10.66.0.3 -> 应收到代答，sender MAC = 网关
	l2.WriteMessage(websocket.BinaryMessage, buildARPReq(l2mac, "10.66.0.2", "10.66.0.3"))
	_, arpReply, err := l2.ReadMessage()
	if err != nil {
		t.Fatalf("ARP reply timeout: %v", err)
	}
	if len(arpReply) < 42 {
		t.Fatalf("ARP reply too short: %d", len(arpReply))
	}
	if binary.BigEndian.Uint16(arpReply[20:22]) != 2 {
		t.Fatalf("ARP reply oper != 2")
	}
	a := arpReply[14:]
	if !bytesEqual(a[14:18], net.ParseIP("10.66.0.3").To4()) {
		t.Fatalf("ARP reply sender IP wrong: %v", a[14:18])
	}
	t.Logf("ARP 代答 OK: 10.66.0.3 -> %s", net.HardwareAddr(a[8:14]))

	// 2) L2 发以太网帧 (dst=网关, 内嵌 IP 包 dst=10.66.0.3) -> L3 应收到纯 IP 包
	eth := buildEthFrame(s.gwMAC, l2mac, ethIPv4, buildIPv4("10.66.0.2", "10.66.0.3"))
	l2.WriteMessage(websocket.BinaryMessage, eth)
	_, ipPacket, err := l3.ReadMessage()
	if err != nil {
		t.Fatalf("L2->L3 packet timeout: %v", err)
	}
	if len(ipPacket) != 20 || !bytesEqual(ipPacket[16:20], net.ParseIP("10.66.0.3").To4()) {
		t.Fatalf("L2->L3 wrong packet: %x", ipPacket)
	}
	t.Logf("L2->L3 桥接 OK: 剥以太网头, IP dst=10.66.0.3")

	// 3) L3 发 IP 包 dst=10.66.0.2 -> L2 应收到以太网帧 (dst MAC=l2mac)
	l3.WriteMessage(websocket.BinaryMessage, buildIPv4("10.66.0.3", "10.66.0.2"))
	_, backEth, err := l2.ReadMessage()
	if err != nil {
		t.Fatalf("L3->L2 frame timeout: %v", err)
	}
	if !bytesEqual(backEth[0:6], l2mac) {
		t.Fatalf("L3->L2 dst MAC wrong: %x", backEth[0:6])
	}
	if !bytesEqual(backEth[30:34], net.ParseIP("10.66.0.2").To4()) { // 14 以太网头 + 16 IP 目的地址
		t.Fatalf("L3->L2 inner IP wrong: %x", backEth[30:34])
	}
	t.Logf("L3->L2 桥接 OK: 封以太网帧, dst MAC=%s", net.HardwareAddr(backEth[0:6]))
}

func TestTokenReject(t *testing.T) {
	s := newServer("tok")
	ts := httptest.NewServer(http.HandlerFunc(s.wsHandler))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?token=WRONG&mode=l3&ip=10.66.0.9"
	_, resp, err := websocket.DefaultDialer.Dial(url, nil)
	if err == nil {
		resp.Body.Close()
		t.Fatal("wrong token should be rejected")
	}
	t.Logf("错误 token 被拒绝 OK")
}
