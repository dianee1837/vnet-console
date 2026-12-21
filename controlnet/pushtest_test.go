package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestScreenPush(t *testing.T) {
	srv := newSignalServer("tok", true)
	ts := httptest.NewServer(http.HandlerFunc(srv.handleWS))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?token=tok"

	agentNode := NewPeerNode(url, "tok", "远程电脑", "agent", "linux")
	newRPCServer(agentNode, newScreenMgr(agentNode))
	go agentNode.Start()
	time.Sleep(400 * time.Millisecond)

	mcpNode := NewPeerNode(url, "tok", "主人", "mcp", "darwin")
	client := newRPCClient(mcpNode)
	pushes := 0
	client.OnPush = func(from string, m RPCMsg) { pushes++ }
	go mcpNode.Start()
	time.Sleep(600 * time.Millisecond)

	targetID := ""
	for i := 0; i < 20; i++ {
		mcpNode.peersMu.RLock()
		for id := range mcpNode.roster {
			if id != mcpNode.id {
				targetID = id
			}
		}
		mcpNode.peersMu.RUnlock()
		if targetID != "" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	for i := 0; i < 40; i++ {
		if mcpNode.Route(targetID) == "p2p" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("链路: %s", mcpNode.Route(targetID))

	resp, err := client.Call(targetID, "screen.start", map[string]interface{}{"fps": 3, "quality": 50, "scale": 0.3}, 15*time.Second)
	if err != nil {
		t.Fatalf("screen.start 失败: %v", err)
	}
	if !resp.OK {
		t.Fatalf("screen.start 返回失败: %s", resp.Err)
	}
	time.Sleep(6 * time.Second)
	client.Call(targetID, "screen.stop", map[string]interface{}{}, 5*time.Second)
	if pushes == 0 {
		t.Fatal("6 秒内没收到任何 push 帧")
	}
	t.Logf("push OK: 收到 %d 帧", pushes)
	mcpNode.Stop()
	agentNode.Stop()
}
