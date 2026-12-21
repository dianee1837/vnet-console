package main

// ============================================================
// rpc.go —— 跑在 P2P/中继之上的请求-响应协议
// 方法：ping / sysinfo / exec / read / write / list
// 大消息自动分片（绕过 DataChannel 单条大小限制）
// ============================================================

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const chunkSize = 40000 // 分片大小：base64 后约 53KB，留足余量给 maxMsg(60000) 和 relay 双重封装

type RPCMsg struct {
	T      string          `json:"t"`               // req / resp / chunk
	ID     string          `json:"id"`              // 请求 id
	M      string          `json:"m,omitempty"`     // 方法
	P      json.RawMessage `json:"p,omitempty"`     // 参数 / 结果
	OK     bool            `json:"ok,omitempty"`
	Err    string          `json:"err,omitempty"`
	Seq    int             `json:"seq,omitempty"`   // 分片序号
	Total  int             `json:"total,omitempty"` // 分片总数
	Buf    string          `json:"buf,omitempty"`   // 分片内容(base64)
}

func newReqID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---------- 分片发送 ----------
func sendRPC(node *PeerNode, to string, msg RPCMsg) error {
	full, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(full) <= chunkSize {
		return node.Send(to, full)
	}
	// 分片
	total := (len(full) + chunkSize - 1) / chunkSize
	for i := 0; i < total; i++ {
		start := i * chunkSize
		end := start + chunkSize
		if end > len(full) {
			end = len(full)
		}
		ch := RPCMsg{
			T: "chunk", ID: msg.ID, Seq: i, Total: total,
			Buf: base64.StdEncoding.EncodeToString(full[start:end]),
		}
		b, _ := json.Marshal(ch)
		if err := node.Send(to, b); err != nil {
			return err
		}
	}
	return nil
}

// ---------- 分片重组器 ----------
type chunkAssembler struct {
	mu    sync.Mutex
	parts map[string]map[int][]byte
}

func newChunkAssembler() *chunkAssembler {
	return &chunkAssembler{parts: map[string]map[int][]byte{}}
}

// add 返回重组完成后的完整消息；未完成返回 nil
func (a *chunkAssembler) add(ch RPCMsg) []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.parts[ch.ID]
	if m == nil {
		m = map[int][]byte{}
		a.parts[ch.ID] = m
	}
	raw, err := base64.StdEncoding.DecodeString(ch.Buf)
	if err != nil {
		return nil
	}
	m[ch.Seq] = raw
	if len(m) < ch.Total {
		return nil
	}
	var buf bytes.Buffer
	for i := 0; i < ch.Total; i++ {
		part, ok := m[i]
		if !ok {
			return nil
		}
		buf.Write(part)
	}
	delete(a.parts, ch.ID)
	return buf.Bytes()
}

// ---------- 等待响应的调用表 ----------
type rpcClient struct {
	node   *PeerNode
	asm    *chunkAssembler
	mu     sync.Mutex
	wait   map[string]chan RPCMsg
	OnPush func(from string, m RPCMsg) // 对端主动推送（如屏幕帧）
}

func newRPCClient(node *PeerNode) *rpcClient {
	c := &rpcClient{node: node, asm: newChunkAssembler(), wait: map[string]chan RPCMsg{}}
	node.OnData = c.onData
	return c
}

func (c *rpcClient) onData(from string, data []byte) {
	var probe struct{ T string `json:"t"` }
	if json.Unmarshal(data, &probe) != nil {
		return
	}
	if probe.T == "chunk" {
		var ch RPCMsg
		if json.Unmarshal(data, &ch) != nil {
			return
		}
		full := c.asm.add(ch)
		if full == nil {
			return
		}
		data = full
	}
	var m RPCMsg
	if json.Unmarshal(data, &m) != nil {
		return
	}
	if m.T == "push" {
		if c.OnPush != nil {
			c.OnPush(from, m)
		}
		return
	}
	if m.T != "resp" {
		return
	}
	c.mu.Lock()
	ch := c.wait[m.ID]
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- m:
		default:
		}
	}
}

// Call 向 to 发起方法调用，等待响应（超时 60s）
func (c *rpcClient) Call(to, method string, params interface{}, timeout time.Duration) (RPCMsg, error) {
	pb, _ := json.Marshal(params)
	id := newReqID()
	ch := make(chan RPCMsg, 1)
	c.mu.Lock()
	c.wait[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.wait, id)
		c.mu.Unlock()
	}()
	req := RPCMsg{T: "req", ID: id, M: method, P: pb}
	if err := sendRPC(c.node, to, req); err != nil {
		return RPCMsg{}, err
	}
	select {
	case resp := <-ch:
		return resp, nil
	case <-time.After(timeout):
		return RPCMsg{}, fmt.Errorf("调用 %s@%s 超时", method, to)
	}
}

// ---------- 服务端：执行方法 ----------
type rpcServer struct {
	node   *PeerNode
	asm    *chunkAssembler
	screen *screenMgr
}

func newRPCServer(node *PeerNode, screen *screenMgr) *rpcServer {
	s := &rpcServer{node: node, asm: newChunkAssembler(), screen: screen}
	node.OnData = s.onData
	return s
}

func (s *rpcServer) onData(from string, data []byte) {
	var probe struct{ T string `json:"t"` }
	if json.Unmarshal(data, &probe) != nil {
		return
	}
	var m RPCMsg
	if probe.T == "chunk" {
		var ch RPCMsg
		if json.Unmarshal(data, &ch) != nil {
			return
		}
		full := s.asm.add(ch)
		if full == nil {
			return
		}
		if json.Unmarshal(full, &m) != nil {
			return
		}
	} else if json.Unmarshal(data, &m) != nil {
		return
	}
	if m.T != "req" {
		return
	}
	// 执行（放 goroutine，避免阻塞读循环）
	go func() {
		resp := s.execute(from, m)
		_ = sendRPC(s.node, from, resp)
	}()
}

func (s *rpcServer) execute(from string, req RPCMsg) RPCMsg {
	resp := RPCMsg{T: "resp", ID: req.ID, OK: true}
	switch req.M {
	case "ping":
		resp.P, _ = json.Marshal(map[string]string{"pong": "ok"})

	case "sysinfo":
		host, _ := os.Hostname()
		wd, _ := os.Getwd()
		resp.P, _ = json.Marshal(map[string]string{
			"os": runtime.GOOS, "arch": runtime.GOARCH,
			"hostname": host, "user": os.Getenv("USER"), "cwd": wd,
		})

	case "exec":
		var p struct {
			Cmd     string   `json:"cmd"`
			Args    []string `json:"args"`
			Timeout int      `json:"timeout"` // 秒
		}
		if json.Unmarshal(req.P, &p) != nil || strings.TrimSpace(p.Cmd) == "" {
			resp.OK, resp.Err = false, "empty cmd"
			return resp
		}
		to := p.Timeout
		if to <= 0 {
			to = 120
		}
		if to > 600 {
			to = 600
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(to)*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, p.Cmd, p.Args...)
		cmd.Dir, _ = os.Getwd()
		var out, errb bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errb
		err := cmd.Run()
		result := map[string]interface{}{
			"stdout": out.String(), "stderr": errb.String(),
			"combined": out.String() + errb.String(),
		}
		if err != nil {
			result["error"] = err.Error()
		}
		resp.P, _ = json.Marshal(result)

	case "read":
		var p struct{ Path string `json:"path"` }
		if json.Unmarshal(req.P, &p) != nil {
			resp.OK, resp.Err = false, "bad params"
			return resp
		}
		data, err := os.ReadFile(p.Path)
		if err != nil {
			resp.OK, resp.Err = false, err.Error()
			return resp
		}
		resp.P, _ = json.Marshal(map[string]string{
			"path": p.Path, "content": string(data),
			"size": fmt.Sprintf("%d", len(data)),
		})

	case "write":
		var p struct {
			Path    string `json:"path"`
			Content string `json:"content"`
			Append  bool   `json:"append"`
		}
		if json.Unmarshal(req.P, &p) != nil || p.Path == "" {
			resp.OK, resp.Err = false, "bad params"
			return resp
		}
		if err := os.MkdirAll(filepath.Dir(p.Path), 0755); err != nil {
			resp.OK, resp.Err = false, err.Error()
			return resp
		}
		var err error
		if p.Append {
			var f *os.File
			f, err = os.OpenFile(p.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
			if err == nil {
				_, err = f.WriteString(p.Content)
				f.Close()
			}
		} else {
			err = os.WriteFile(p.Path, []byte(p.Content), 0644)
		}
		if err != nil {
			resp.OK, resp.Err = false, err.Error()
			return resp
		}
		resp.P, _ = json.Marshal(map[string]string{"path": p.Path, "ok": "written"})

	case "list":
		var p struct{ Path string `json:"path"` }
		if json.Unmarshal(req.P, &p) != nil {
			resp.OK, resp.Err = false, "bad params"
			return resp
		}
		if p.Path == "" {
			p.Path = "."
		}
		entries, err := os.ReadDir(p.Path)
		if err != nil {
			resp.OK, resp.Err = false, err.Error()
			return resp
		}
		type item struct {
			Name  string `json:"name"`
			Dir   bool   `json:"dir"`
			Size  int64  `json:"size"`
		}
		list := make([]item, 0, len(entries))
		for _, e := range entries {
			info, _ := e.Info()
			var sz int64
			if info != nil {
				sz = info.Size()
			}
			list = append(list, item{Name: e.Name(), Dir: e.IsDir(), Size: sz})
		}
		resp.P, _ = json.Marshal(map[string]interface{}{"path": p.Path, "entries": list})

	case "screen.start":
		var p struct {
			FPS     int     `json:"fps"`
			Quality int     `json:"quality"`
			Scale   float64 `json:"scale"`
		}
		_ = json.Unmarshal(req.P, &p)
		if s.screen == nil {
			resp.OK, resp.Err = false, "screen 不可用"
			return resp
		}
		if err := s.screen.Start(from, p.FPS, p.Quality, p.Scale); err != nil {
			resp.OK, resp.Err = false, err.Error()
			return resp
		}
		resp.P, _ = json.Marshal(map[string]string{"ok": "streaming"})

	case "screen.stop":
		if s.screen != nil {
			s.screen.Stop()
		}
		resp.P, _ = json.Marshal(map[string]string{"ok": "stopped"})

	case "screen.shot":
		var p struct {
			Quality int     `json:"quality"`
			Scale   float64 `json:"scale"`
		}
		_ = json.Unmarshal(req.P, &p)
		if s.screen == nil {
			resp.OK, resp.Err = false, "screen 不可用"
			return resp
		}
		f, err := s.screen.Shot(p.Quality, p.Scale)
		if err != nil {
			resp.OK, resp.Err = false, err.Error()
			return resp
		}
		f.MS = 0
		resp.P, _ = json.Marshal(f)

	case "screen.input":
		if s.screen == nil {
			resp.OK, resp.Err = false, "screen 不可用"
			return resp
		}
		if err := s.screen.Input(req.P); err != nil {
			resp.OK, resp.Err = false, err.Error()
			return resp
		}
		resp.P, _ = json.Marshal(map[string]string{"ok": "injected"})

	default:
		resp.OK, resp.Err = false, "unknown method: "+req.M
	}
	return resp
}
