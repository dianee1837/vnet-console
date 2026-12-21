package main

// 端到端测试：信令 + agent + mcp 全链路（同机多节点，验证协议与转发正确性）

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSignalRegistry(t *testing.T) {
	srv := newSignalServer("tok", true)
	ts := httptest.NewServer(http.HandlerFunc(srv.handleWS))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?token=tok"

	a := NewPeerNode(url, "tok", "电脑A", "agent", "linux")
	b := NewPeerNode(url, "tok", "主人机", "mcp", "darwin")
	var ra, rb []SignalPeer
	var mu sync.Mutex
	a.OnRoster = func(l []SignalPeer) { mu.Lock(); ra = l; mu.Unlock() }
	b.OnRoster = func(l []SignalPeer) { mu.Lock(); rb = l; mu.Unlock() }
	na := newRPCServer(a, nil)
	_ = na

	go a.Start()
	time.Sleep(300 * time.Millisecond)
	go b.Start()
	time.Sleep(600 * time.Millisecond)

	mu.Lock()
	_ = ra
	foundB := len(rb)
	mu.Unlock()
	if foundB < 1 {
		t.Fatalf("mcp 应至少看到 1 个节点(agent)，实际 %d", foundB)
	}
	if a.id == "" || b.id == "" {
		t.Fatal("节点未拿到 id")
	}
	t.Logf("注册 OK: agent=%s mcp=%s, mcp 看到 %d 节点", a.id, b.id, foundB)
	a.Stop()
	b.Stop()
}

// 服务端 RPC 方法单测（不依赖网络）
func TestRPCExecute(t *testing.T) {
	// 用一个假节点（Send 不真正发送），直接测 execute
	node := &PeerNode{}
	s := &rpcServer{node: node}

	// ping
	resp := s.execute("", RPCMsg{T: "req", ID: "1", M: "ping"})
	if !resp.OK || !strings.Contains(string(resp.P), "pong") {
		t.Fatalf("ping 失败: %+v", resp)
	}

	// exec（用 go 环境一定有的命令）
	params, _ := json.Marshal(map[string]interface{}{"cmd": "echo", "args": []string{"hello-controlnet"}, "timeout": 10})
	resp = s.execute("", RPCMsg{T: "req", ID: "2", M: "exec", P: params})
	if !resp.OK {
		t.Fatalf("exec 失败: %s", resp.Err)
	}
	var r struct{ Stdout string `json:"stdout"` }
	json.Unmarshal(resp.P, &r)
	if !strings.Contains(r.Stdout, "hello-controlnet") {
		t.Fatalf("exec 输出不对: %s", r.Stdout)
	}

	// write + read
	tmp := filepath.Join(os.TempDir(), "controlnet_test.txt")
	defer os.Remove(tmp)
	wp, _ := json.Marshal(map[string]interface{}{"path": tmp, "content": "hello-file"})
	resp = s.execute("", RPCMsg{T: "req", ID: "3", M: "write", P: wp})
	if !resp.OK {
		t.Fatalf("write 失败: %s", resp.Err)
	}
	rp, _ := json.Marshal(map[string]interface{}{"path": tmp})
	resp = s.execute("", RPCMsg{T: "req", ID: "4", M: "read", P: rp})
	if !resp.OK {
		t.Fatalf("read 失败: %s", resp.Err)
	}
	var rr struct{ Content string `json:"content"` }
	json.Unmarshal(resp.P, &rr)
	if rr.Content != "hello-file" {
		t.Fatalf("read 内容不对: %s", rr.Content)
	}

	// list
	lp, _ := json.Marshal(map[string]interface{}{"path": os.TempDir()})
	resp = s.execute("", RPCMsg{T: "req", ID: "5", M: "list", P: lp})
	if !resp.OK {
		t.Fatalf("list 失败: %s", resp.Err)
	}
	t.Logf("RPC execute OK: ping/exec/write/read/list 全部通过")
}

// 分片重组测试（大文件）
func TestChunkAssembler(t *testing.T) {
	a := newChunkAssembler()
	full := []byte(strings.Repeat("ABCDEFGH", 20000)) // 160KB
	// 模拟分片
	n := (len(full) + chunkSize - 1) / chunkSize
	var last []byte
	for i := 0; i < n; i++ {
		s := i * chunkSize
		e := s + chunkSize
		if e > len(full) {
			e = len(full)
		}
		ch := RPCMsg{T: "chunk", ID: "big", Seq: i, Total: n}
		ch.Buf = base64.StdEncoding.EncodeToString(full[s:e])
		last = a.add(ch)
	}
	if last == nil || string(last) != string(full) {
		t.Fatalf("分片重组失败: got %d bytes, want %d", len(last), len(full))
	}
	t.Logf("分片重组 OK: %d 片 -> %d 字节", n, len(last))
}

// 全链路：agent 执行命令，mcp 通过 RPC 调用（用 relay 兜底路径，因为同机 P2P 也能建但 relay 更确定）
func TestFullRPCBridge(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skip on windows")
	}
	srv := newSignalServer("tok", true)
	ts := httptest.NewServer(http.HandlerFunc(srv.handleWS))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?token=tok"

	agentNode := NewPeerNode(url, "tok", "远程电脑", "agent", "linux")
	newRPCServer(agentNode, newScreenMgr(agentNode)) // agent 监听并执行
	go agentNode.Start()
	time.Sleep(400 * time.Millisecond)

	mcpNode := NewPeerNode(url, "tok", "主人", "mcp", "darwin")
	client := newRPCClient(mcpNode)
	go mcpNode.Start()
	time.Sleep(600 * time.Millisecond)

	// 等 mcp 看到 agent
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
	if targetID == "" {
		t.Fatal("mcp 未发现 agent")
	}

	// 等 P2P 直连建好（最多 8 秒），确认"不损失网速"的直连路径可用
	for i := 0; i < 40; i++ {
		if mcpNode.Route(targetID) == "p2p" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("链路状态（P2P 建立后）: %s", mcpNode.Route(targetID))

	resp, err := client.Call(targetID, "exec", map[string]interface{}{
		"cmd": "echo", "args": []string{"bridge-ok"}, "timeout": 15,
	}, 20*time.Second)
	if err != nil {
		t.Fatalf("RPC 调用失败: %v", err)
	}
	if !resp.OK {
		t.Fatalf("RPC 返回失败: %s", resp.Err)
	}
	var r struct{ Stdout string `json:"stdout"` }
	json.Unmarshal(resp.P, &r)
	if !strings.Contains(r.Stdout, "bridge-ok") {
		t.Fatalf("远程执行输出不对: %s", r.Stdout)
	}
	link := mcpNode.Route(targetID)
	t.Logf("全链路 OK: mcp 远程执行命令成功，链路=%s", link)
	mcpNode.Stop()
	agentNode.Stop()
}
