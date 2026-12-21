package main

import (
	"testing"
	"time"
)

// 需要先启动信令：controlnet signal -addr :8890 -token p2ptest123 -relay
// 这个测试不创建虚拟网卡，只验证 vnet 节点之间的 WebRTC 数据面与链路选择。
func TestVnetP2PData(t *testing.T) {
	signal := "ws://127.0.0.1:8890/ws"
	a := NewVnetPeer(signal, "p2ptest123", "A", "vnet", "darwin", "l3", "10.66.0.2", "")
	b := NewVnetPeer(signal, "p2ptest123", "B", "vnet", "darwin", "l3", "10.66.0.3", "")

	got := make(chan []byte, 1)
	b.OnData = func(_ string, data []byte) { got <- append([]byte(nil), data...) }

	go func() { _ = a.Start() }()
	go func() { _ = b.Start() }()
	defer a.Stop()
	defer b.Stop()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if a.MyID() != "" && b.MyID() != "" && a.Route(b.MyID()) == "p2p" && b.Route(a.MyID()) == "p2p" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if a.MyID() == "" || b.MyID() == "" {
		t.Fatal("节点未接入信令")
	}
	if a.Route(b.MyID()) != "p2p" || b.Route(a.MyID()) != "p2p" {
		t.Fatalf("未建立 P2P 直连: a->b=%s b->a=%s", a.Route(b.MyID()), b.Route(a.MyID()))
	}

	if err := a.Send(b.MyID(), []byte("hello-p2p")); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	select {
	case data := <-got:
		if string(data) != "hello-p2p" {
			t.Fatalf("收到错误数据: %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("P2P 数据未到达")
	}
	t.Log("vnet P2P 数据面验证通过：未走服务器中继")
}
