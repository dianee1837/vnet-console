package main

import (
	"fmt"
	"net"
	"testing"
	"time"
)

func TestDiscoveryPingJoin(t *testing.T) {
	ds := NewDiscoveryServer(DiscoveryInfo{Name: "测试机", OS: "darwin", Role: "agent", Signal: "ws://old:7860/ws", Token: "tok-old"})
	claimed := make(chan [2]string, 1)
	ds.onClaim = func(s, tk string) { claimed <- [2]string{s, tk} }
	ln, err := ds.Start(17862)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer ln.Close()
	time.Sleep(50 * time.Millisecond)

	// PING 查询
	p, ok := probeOne("127.0.0.1", 17862, 500*time.Millisecond)
	if !ok {
		t.Fatal("probeOne 失败")
	}
	if p.Name != "测试机" || p.Signal != "ws://old:7860/ws" {
		t.Fatalf("返回信息不对: %+v", p)
	}

	// JOIN：带主任 signal + token
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", 17862), time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c.Write([]byte(discoverMagic + " JOIN ws://host:7860/ws tok-new\n"))
	buf := make([]byte, 2048)
	c.Read(buf)
	c.Close()
	select {
	case got := <-claimed:
		if got[0] != "ws://host:7860/ws" || got[1] != "tok-new" {
			t.Fatalf("JOIN 参数不对: %v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("JOIN 未触发 onClaim")
	}
}
