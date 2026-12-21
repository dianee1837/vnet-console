package main

// ============================================================
// controlnet —— 自己写的 P2P 电脑控制网 + TRAE MCP 中枢
// 子命令：
//   signal  —— 信令服务器（部署到 Hugging Face Docker Space / 任意服务器）
//   agent   —— 被控电脑上运行，接受主人电脑的指令
//   mcp     —— 主人电脑上运行，作为 stdio MCP server 供 TRAE 调用
// ============================================================

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	switch cmd {
	case "signal":
		runSignalCmd(args)
	case "agent":
		runAgentCmd(args)
	case "mcp":
		runMCPCmd(args)
	case "lan":
		runLanCmd(args)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintln(os.Stderr, "未知命令:", cmd)
		usage()
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `controlnet —— P2P 电脑控制网 + TRAE MCP 中枢

用法：
  controlnet signal  [-addr :7860] [-token XXX] [-relay]
  controlnet agent   -signal wss://xxx.hf.space/ws -token XXX [-name 我的电脑] [-discover-port 7862]
  controlnet mcp     -signal wss://xxx.hf.space/ws -token XXX [-name 主人机]
  controlnet lan scan [-port 7862]        扫描本局域网的 agent，输出 JSON

说明：
  signal  信令服务器，只负责介绍节点互相认识（数据量极小）
  agent   跑在被控电脑上，执行命令/读写文件；同时开 7862 发现端口供主任扫描
  mcp     跑在主人电脑上，作为 stdio MCP server 供 TRAE 调用
  lan     局域网发现：scan 扫同网段成员；主任扫描到后自动连接

环境变量（可选）：
  VNET_TOKEN       默认 token
  VNET_TURN_URL    TURN 中继地址，如 turn:host:3478（打洞失败且需要中继时）
  VNET_TURN_USER / VNET_TURN_PASS   TURN 凭据`)
}

func runSignalCmd(args []string) {
	fs := flag.NewFlagSet("signal", flag.ExitOnError)
	addr := fs.String("addr", ":7860", "监听地址")
	token := fs.String("token", "", "鉴权 token")
	relay := fs.Bool("relay", true, "允许打洞失败时经服务器中继兜底")
	_ = fs.Parse(args)
	runSignal(*addr, *token, *relay)
}

// ---------- lan 局域网发现 ----------
func runLanCmd(args []string) {
	fs := flag.NewFlagSet("lan", flag.ExitOnError)
	sub := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		args = args[1:]
	}
	port := fs.Int("port", discoverDefaultPort, "发现端口")
	_ = fs.Parse(args)
	switch sub {
	case "scan":
		peers := ProbeLAN(*port, 220*time.Millisecond)
		if peers == nil {
			peers = []DiscoveredPeer{}
		}
		b, _ := json.Marshal(peers)
		fmt.Println(string(b))
	default:
		fmt.Fprintln(os.Stderr, "用法: controlnet lan scan [-port 7862]")
	}
}

// ---------- agent ----------
func runAgentCmd(args []string) {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	signal := fs.String("signal", "", "信令地址 ws:// 或 wss://")
	token := fs.String("token", "", "鉴权 token")
	name := fs.String("name", "", "本机名称（默认主机名）")
	discoverPort := fs.Int("discover-port", discoverDefaultPort, "局域网发现端口（0=关闭）")
	_ = fs.Parse(args)
	if *token == "" {
		*token = os.Getenv("VNET_TOKEN")
	}
	if *name == "" {
		*name, _ = os.Hostname()
	}
	// 允许 -signal 为空：此时只开发现端口，等主任扫描后用 JOIN 把 signal 推过来
	cur := struct {
		mu     sync.Mutex
		signal string
		token  string
	}{signal: *signal, token: *token}

	// 当前节点指针（重连/被认领切换时替换），供发现服务读取最新 id
	var nodeMu sync.RWMutex
	var node *PeerNode

	ds := NewDiscoveryServer(DiscoveryInfo{
		Name: *name, OS: runtime.GOOS, Role: "agent",
		Signal: *signal, Token: *token,
	})
	// 主任扫描时发 JOIN <主任signal> <token>，成员切过去（用主任本机当服务器时）
	ds.onClaim = func(newSignal, newToken string) {
		cur.mu.Lock()
		changed := cur.signal != newSignal || cur.token != newToken
		cur.signal, cur.token = newSignal, newToken
		cur.mu.Unlock()
		ds.SetInfo(DiscoveryInfo{Name: *name, OS: runtime.GOOS, Role: "agent", Signal: newSignal, Token: newToken})
		if changed {
			nodeMu.RLock()
			n := node
			nodeMu.RUnlock()
			if n != nil {
				n.Stop() // 触发重连循环用新 signal 重建
			}
			log.Printf("被主任认领，切换到信令 %s", newSignal)
		}
	}
	if *discoverPort > 0 {
		ln, err := ds.Start(*discoverPort)
		if err != nil {
			log.Printf("发现端口 %d 启动失败（不影响被控功能）：%v", *discoverPort, err)
		} else {
			defer ln.Close()
			log.Printf("局域网发现已开启 :%d（主任可在本网段扫描到此机）", *discoverPort)
		}
	}

	// 信令主循环：断线自动重连；signal 为空时休眠等待 JOIN
	go func() {
		backoff := time.Second
		for {
			cur.mu.Lock()
			sig, tok := cur.signal, cur.token
			cur.mu.Unlock()
			if sig == "" {
				time.Sleep(time.Second)
				continue
			}
			n := NewPeerNode(sig, tok, *name, "agent", runtime.GOOS)
			nodeMu.Lock()
			node = n
			nodeMu.Unlock()
			ds.SetInfo(DiscoveryInfo{Name: *name, OS: runtime.GOOS, Role: "agent", Signal: sig, Token: tok})
			newRPCServer(n, newScreenMgr(n))
			log.Printf("agent 启动 name=%s signal=%s", *name, sig)
			err := n.Start()
			if err != nil {
				log.Printf("信令断开：%v，%v 后重连", err, backoff)
			}
			select {
			case <-n.done:
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
		}
	}()

	// 保活 + 每 5s 刷新发现信息里的 id（welcome 后才有）
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for range tick.C {
		info := ds.snapshot()
		nodeMu.RLock()
		n := node
		nodeMu.RUnlock()
		if n != nil && n.id != "" && n.id != info.ID {
			info.ID = n.id
			ds.SetInfo(info)
		}
		if n != nil {
			log.Printf("agent 在线，节点数=%d", len(n.roster))
		}
	}
}
