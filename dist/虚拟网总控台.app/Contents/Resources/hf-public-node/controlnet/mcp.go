package main

// ============================================================
// mcp.go —— stdio MCP server，供 TRAE / Cursor / Claude 等调用
// 暴露工具：列出网内电脑、远程执行命令、读写文件、列目录
// 走标准 MCP JSON-RPC 2.0 over stdio；日志全部走 stderr（不能污染 stdout）
// ============================================================

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type jsonrpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonrpcResp struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      interface{} `json:"id,omitempty"`
	Result  interface{} `json:"result,omitempty"`
	Error   interface{} `json:"error,omitempty"`
}

type mcpTool struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"inputSchema"`
}

var tools = []mcpTool{
	{
		Name: "net_list_peers",
		Description: "列出虚拟网内所有在线的电脑（被控端 agent）。返回每台电脑的 id、名称、系统、链路。调其他工具前先用这个拿到目标电脑。",
		InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
	},
	{
		Name: "net_exec",
		Description: "在指定电脑远程执行一条命令，返回 stdout/stderr。target 填电脑名称或 id（用 net_list_peers 查）。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"target": map[string]interface{}{"type": "string", "description": "目标电脑名称或 id"},
				"cmd":    map[string]interface{}{"type": "string", "description": "要执行的命令，如 ls、python3、git"},
				"args":   map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "命令参数数组"},
				"timeout": map[string]interface{}{"type": "integer", "description": "超时秒数，默认 120"},
			},
			"required": []string{"target", "cmd"},
		},
	},
	{
		Name: "net_read_file",
		Description: "读取指定电脑上的文本文件内容。target 填电脑名称或 id。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"target": map[string]interface{}{"type": "string"},
				"path":   map[string]interface{}{"type": "string", "description": "绝对路径"},
			},
			"required": []string{"target", "path"},
		},
	},
	{
		Name: "net_write_file",
		Description: "在指定电脑上写文件（自动建目录）。target 填电脑名称或 id。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"target":  map[string]interface{}{"type": "string"},
				"path":    map[string]interface{}{"type": "string"},
				"content": map[string]interface{}{"type": "string", "description": "文件内容"},
				"append":  map[string]interface{}{"type": "boolean", "description": "是否追加，默认 false（覆盖）"},
			},
			"required": []string{"target", "path", "content"},
		},
	},
	{
		Name: "net_list_dir",
		Description: "列出指定电脑上某个目录的内容。target 填电脑名称或 id，path 省略则列当前目录。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"target": map[string]interface{}{"type": "string"},
				"path":   map[string]interface{}{"type": "string"},
			},
			"required": []string{"target"},
		},
	},
	{
		Name: "net_ping",
		Description: "测试某台电脑是否在线及链路类型（p2p 直连 / relay 中继）。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"target": map[string]interface{}{"type": "string"},
			},
			"required": []string{"target"},
		},
	},
	{
		Name: "net_sysinfo",
		Description: "获取指定电脑的系统信息（主机名、系统版本、CPU、内存、磁盘等）。target 填电脑名称或 id。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"target": map[string]interface{}{"type": "string"},
			},
			"required": []string{"target"},
		},
	},
	{
		Name: "net_agent_cmd",
		Description: "生成把一台新电脑接入虚拟网所需的启动命令（controlnet agent 和可选的 vnet 客户端）。把输出的命令发给那台电脑执行即可上线。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"os":   map[string]interface{}{"type": "string", "enum": []string{"mac", "linux", "windows"}, "description": "目标电脑系统，默认 mac"},
				"arch": map[string]interface{}{"type": "string", "enum": []string{"arm64", "amd64"}, "description": "CPU 架构，Apple Silicon 用 arm64，Intel/普通 Windows 用 amd64，默认 arm64"},
				"name": map[string]interface{}{"type": "string", "description": "给这台电脑起的显示名"},
				"ip":   map[string]interface{}{"type": "string", "description": "vnet 虚拟 IP，如 10.66.0.3；不填则不生成 vnet 命令"},
				"mode": map[string]interface{}{"type": "string", "enum": []string{"l2", "l3"}, "description": "vnet 模式，mac 只能 l3，linux/windows 可 l2，默认 l3"},
			},
		},
	},
	{
		Name: "net_screenshot",
		Description: "截取指定电脑的当前屏幕画面，保存为本机图片文件并返回路径（可再用读图工具查看）。target 填电脑名称或 id。",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"target":  map[string]interface{}{"type": "string", "description": "目标电脑名称或 id"},
				"path":    map[string]interface{}{"type": "string", "description": "保存路径，默认 /tmp/cn_screen_机器名.jpg"},
				"quality": map[string]interface{}{"type": "integer", "description": "JPEG 质量 1-95，默认 70"},
				"scale":   map[string]interface{}{"type": "number", "description": "缩放 0.1-1.0，默认 0.6"},
			},
			"required": []string{"target"},
		},
	},
}

type mcpBridge struct {
	node      *PeerNode
	rpc       *rpcClient
	mu        sync.RWMutex
	peers     map[string]SignalPeer // id -> info
	signalURL string
	token     string
}

func (b *mcpBridge) resolveAll(target string) []string {
	deadline := time.Now().Add(1200 * time.Millisecond)
	for {
		b.mu.RLock()
		var ids []string
		if _, ok := b.peers[target]; ok {
			ids = append(ids, target) // id 精确匹配最优先
		}
		for id, p := range b.peers {
			if strings.EqualFold(p.Name, target) && id != target {
				ids = append(ids, id)
			}
		}
		for id, p := range b.peers {
			if strings.Contains(strings.ToLower(p.Name), strings.ToLower(target)) &&
				id != target && !containsID(ids, id) {
				ids = append(ids, id)
			}
		}
		b.mu.RUnlock()
		if len(ids) > 0 || time.Now().After(deadline) {
			return ids
		}
		time.Sleep(400 * time.Millisecond)
	}
}

func containsID(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func (b *mcpBridge) resolve(target string) (string, bool) {
	ids := b.resolveAll(target)
	if len(ids) == 0 {
		return "", false
	}
	return ids[0], true
}

func (b *mcpBridge) call(target, method string, params map[string]interface{}) string {
	ids := b.resolveAll(target)
	if len(ids) == 0 {
		return "错误：找不到目标电脑「" + target + "」。请先用 net_list_peers 查看在线电脑。"
	}
	var lastErr string
	for _, id := range ids {
		resp, err := b.rpc.Call(id, method, params, 60*time.Second)
		if err != nil {
			lastErr = err.Error()
			continue // 这个候选不通（可能是僵尸条目），换下一个
		}
		if !resp.OK {
			// 明确的业务失败（如权限问题），不用换节点重试
			return "调用失败：" + resp.Err
		}
		var pretty interface{}
		if json.Unmarshal(resp.P, &pretty) == nil {
			out, _ := json.MarshalIndent(pretty, "", "  ")
			return string(out)
		}
		return string(resp.P)
	}
	return "错误：" + lastErr + "（尝试了 " + strconv.Itoa(len(ids)) + " 个同名节点）"
}

func (b *mcpBridge) handleTool(name string, args map[string]interface{}) string {
	switch name {
	case "net_list_peers":
		b.mu.RLock()
		list := make([]SignalPeer, 0, len(b.peers))
		for _, p := range b.peers {
			list = append(list, p)
		}
		b.mu.RUnlock()
		if len(list) == 0 {
			// 刚启动时花名册可能还没同步到，稍等重查一次
			time.Sleep(1500 * time.Millisecond)
			b.mu.RLock()
			for _, p := range b.peers {
				list = append(list, p)
			}
			b.mu.RUnlock()
		}
		out := make([]map[string]interface{}, 0, len(list))
		for _, p := range list {
			out = append(out, map[string]interface{}{
				"id": p.ID, "name": p.Name, "os": p.OS, "role": p.Role,
				"link": b.node.Route(p.ID),
			})
		}
		if len(out) == 0 {
			return "当前没有在线的被控电脑。请确认对方已启动 agent 并连上同一个信令服务器。"
		}
		res, _ := json.MarshalIndent(out, "", "  ")
		return string(res)

	case "net_exec":
		target, _ := args["target"].(string)
		cmd, _ := args["cmd"].(string)
		var a []string
		if v, ok := args["args"].([]interface{}); ok {
			for _, x := range v {
				if s, ok := x.(string); ok {
					a = append(a, s)
				}
			}
		}
		timeout := 120
		if v, ok := args["timeout"].(float64); ok && v > 0 {
			timeout = int(v)
		}
		return b.call(target, "exec", map[string]interface{}{"cmd": cmd, "args": a, "timeout": timeout})

	case "net_read_file":
		target, _ := args["target"].(string)
		path, _ := args["path"].(string)
		return b.call(target, "read", map[string]interface{}{"path": path})

	case "net_write_file":
		target, _ := args["target"].(string)
		path, _ := args["path"].(string)
		content, _ := args["content"].(string)
		append_, _ := args["append"].(bool)
		return b.call(target, "write", map[string]interface{}{"path": path, "content": content, "append": append_})

	case "net_list_dir":
		target, _ := args["target"].(string)
		path, _ := args["path"].(string)
		return b.call(target, "list", map[string]interface{}{"path": path})

	case "net_ping":
		target, _ := args["target"].(string)
		return b.call(target, "ping", map[string]interface{}{})

	case "net_sysinfo":
		target, _ := args["target"].(string)
		return b.call(target, "sysinfo", map[string]interface{}{})

	case "net_screenshot":
		target, _ := args["target"].(string)
		path, _ := args["path"].(string)
		quality := 70
		scale := 0.6
		if v, ok := args["quality"].(float64); ok && v > 0 {
			quality = int(v)
		}
		if v, ok := args["scale"].(float64); ok && v > 0 && v <= 1 {
			scale = v
		}
		ids := b.resolveAll(target)
		if len(ids) == 0 {
			return "错误：找不到目标电脑「" + target + "」。请先用 net_list_peers 查看在线电脑。"
		}
		var resp RPCMsg
		var err error
		for _, id := range ids {
			resp, err = b.rpc.Call(id, "screen.shot", map[string]interface{}{"quality": quality, "scale": scale}, 30*time.Second)
			if err == nil {
				break
			}
		}
		if err != nil {
			return "错误：" + err.Error()
		}
		if !resp.OK {
			return "截图失败：" + resp.Err
		}
		var f struct {
			JPEG string `json:"jpeg"`
			W    int    `json:"w"`
			H    int    `json:"h"`
		}
		if json.Unmarshal(resp.P, &f) != nil || f.JPEG == "" {
			return "截图返回数据异常"
		}
		data, err := base64.StdEncoding.DecodeString(f.JPEG)
		if err != nil {
			return "截图解码失败：" + err.Error()
		}
		if path == "" {
			safe := strings.Map(func(r rune) rune {
				if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
					return r
				}
				return '_'
			}, target)
			path = filepath.Join(os.TempDir(), "cn_screen_"+safe+".jpg")
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return "保存失败：" + err.Error()
		}
		if err := os.WriteFile(path, data, 0644); err != nil {
			return "保存失败：" + err.Error()
		}
		return fmt.Sprintf("已保存: %s（%d KB，画面 %dx%d）。可用图片查看工具查看该文件。", path, len(data)/1024, f.W, f.H)

	case "net_agent_cmd":
		return b.genAgentCmd(args)

	default:
		return "未知工具：" + name
	}
}

// genAgentCmd 生成新电脑的接入命令
func (b *mcpBridge) genAgentCmd(args map[string]interface{}) string {
	osName, _ := args["os"].(string)
	arch, _ := args["arch"].(string)
	name, _ := args["name"].(string)
	ip, _ := args["ip"].(string)
	mode, _ := args["mode"].(string)

	if osName == "" {
		osName = "mac"
	}
	if arch == "" {
		arch = "arm64"
	}
	if mode == "" {
		mode = "l3"
	}

	var cnBin, vnBin, pre, bkg string
	switch osName + "-" + arch {
	case "mac-arm64":
		cnBin, vnBin = "controlnet-mac-arm64", "vnet-client-mac-arm64"
	case "mac-amd64":
		cnBin, vnBin = "controlnet-mac-intel", "vnet-client-mac-intel"
	case "linux-amd64":
		cnBin, vnBin = "controlnet-linux-amd64", "vnet-client-linux-amd64"
	case "windows-amd64":
		cnBin, vnBin = "controlnet-windows-amd64.exe", "vnet-client-windows-amd64.exe"
	default:
		return "错误：不支持的系统/架构组合 " + osName + "-" + arch + "（支持 mac/linux/windows × arm64/amd64）"
	}
	if osName == "windows" {
		pre = ".\\"
		bkg = " （Windows 用 CMD/PowerShell 运行）"
	} else {
		pre = "./"
		bkg = " （先 chmod +x " + pre + cnBin + "，且 vnet 需要 sudo）"
	}
	if name == "" {
		name = "新电脑"
	}

	sig, tok := b.signalURL, b.token
	if sig == "" || tok == "" {
		return "错误：本 MCP 未配置信令地址，无法生成命令。请用 -signal 和 -token 参数重启 MCP。"
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "把总控台 bin/ 里对应平台的程序拷到目标电脑后，运行：\n\n")
	fmt.Fprintf(&sb, "1) 接入远程控制网：\n%s%s agent -signal \"%s\" -token \"%s\" -name \"%s\"%s\n",
		pre, cnBin, sig, tok, name, bkg)
	if ip != "" {
		sudo := ""
		if osName != "windows" {
			sudo = "sudo "
		}
		fmt.Fprintf(&sb, "\n2) 接入虚拟网（虚拟 IP %s，数据 P2P 直连）：\n%s%s -server \"%s\" -token \"%s\" -ip \"%s\" -p2p\n",
			ip, sudo, vnBin, sig, tok, ip)
		if osName == "mac" {
			sb.WriteString("   （注意：mac 是 utun 只能跑 l3；真正的二层 l2 要在 linux/windows 上跑）\n")
		} else {
			sb.WriteString("   （linux/windows 默认二层 l2；若提示需要 MAC，追加 -mac \"02:00:00:00:00:XX\"，XX 用不重复的编号）\n")
		}
	}
	sb.WriteString("\n上线后用 net_list_peers 就能看到这台电脑。")
	return sb.String()
}

func runMCPCmd(args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	signal := fs.String("signal", "", "信令地址 ws:// 或 wss://")
	token := fs.String("token", "", "鉴权 token")
	name := fs.String("name", "主人机", "本机名称")
	_ = fs.Parse(args)
	if *signal == "" {
		log.Fatal("mcp 需要 -signal 参数")
	}
	if *token == "" {
		*token = os.Getenv("VNET_TOKEN")
	}

	node := NewPeerNode(*signal, *token, *name, "mcp", runtime.GOOS)
	rpc := newRPCClient(node)
	b := &mcpBridge{node: node, rpc: rpc, peers: map[string]SignalPeer{}, signalURL: *signal, token: *token}
	node.OnRoster = func(list []SignalPeer) {
		b.mu.Lock()
		b.peers = map[string]SignalPeer{}
		for _, p := range list {
			b.peers[p.ID] = p
		}
		b.mu.Unlock()
	}

	// 信令连接放后台，断线重连
	go func() {
		backoff := time.Second
		cur := node
		for {
			err := cur.Start()
			if err != nil {
				fmt.Fprintf(os.Stderr, "[controlnet] 信令断开：%v，%v 后重连\n", err, backoff)
			}
			select {
			case <-cur.done:
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			// 重建节点（新连接）
			newNode := NewPeerNode(*signal, *token, *name, "mcp", runtime.GOOS)
			newRPC := newRPCClient(newNode)
			nb := &mcpBridge{node: newNode, rpc: newRPC, peers: map[string]SignalPeer{}, signalURL: *signal, token: *token}
			newNode.OnRoster = func(list []SignalPeer) {
				nb.mu.Lock()
				nb.peers = map[string]SignalPeer{}
				for _, p := range list {
					nb.peers[p.ID] = p
				}
				nb.mu.Unlock()
			}
			b.mu.Lock()
			*b = *nb
			b.mu.Unlock()
			cur = newNode
		}
	}()

	// MCP stdio 主循环：从 stdin 读 JSON-RPC，写 stdout
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req jsonrpcReq
		if json.Unmarshal([]byte(line), &req) != nil {
			continue
		}
		resp := handleMCPReq(&req, b)
		out, _ := json.Marshal(resp)
		fmt.Println(string(out))
	}
}

func handleMCPReq(req *jsonrpcReq, b *mcpBridge) jsonrpcResp {
	resp := jsonrpcResp{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		resp.Result = map[string]interface{}{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
			"serverInfo":      map[string]interface{}{"name": "controlnet", "version": "1.0"},
		}
	case "notifications/initialized":
		resp = jsonrpcResp{JSONRPC: "2.0"} // 通知无响应
		return resp
	case "tools/list":
		resp.Result = map[string]interface{}{"tools": tools}
	case "tools/call":
		var p struct {
			Name      string                 `json:"name"`
			Arguments map[string]interface{} `json:"arguments"`
		}
		if req.Params != nil {
			_ = json.Unmarshal(req.Params, &p)
		}
		if p.Arguments == nil {
			p.Arguments = map[string]interface{}{}
		}
		text := b.handleTool(p.Name, p.Arguments)
		resp.Result = map[string]interface{}{
			"content": []map[string]interface{}{{"type": "text", "text": text}},
		}
	case "ping":
		resp.Result = map[string]interface{}{}
	default:
		resp.Error = map[string]interface{}{"code": -32601, "message": "method not found: " + req.Method}
	}
	return resp
}
