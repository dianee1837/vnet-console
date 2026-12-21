package main

// ============================================================
// controlnet —— 自己写的 P2P 电脑控制网 + TRAE MCP 中枢
// 子命令：
//   signal  —— 信令服务器（部署到 Hugging Face Docker Space / 任意服务器）
//   agent   —— 被控电脑上运行，接受主人电脑的指令
//   mcp     —— 主人电脑上运行，作为 stdio MCP server 供 TRAE 调用
// ============================================================

import (
	"flag"
	"fmt"
	"log"
	"os"
	"runtime"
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
  controlnet agent   -signal wss://xxx.hf.space/ws -token XXX [-name 我的电脑]
  controlnet mcp     -signal wss://xxx.hf.space/ws -token XXX [-name 主人机]

说明：
  signal  信令服务器，只负责介绍节点互相认识（数据量极小）
  agent   跑在被控电脑上，执行命令/读写文件
  mcp     跑在主人电脑上，作为 stdio MCP server 供 TRAE 调用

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

// ---------- agent ----------
func runAgentCmd(args []string) {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	signal := fs.String("signal", "", "信令地址 ws:// 或 wss://")
	token := fs.String("token", "", "鉴权 token")
	name := fs.String("name", "", "本机名称（默认主机名）")
	_ = fs.Parse(args)
	if *signal == "" {
		log.Fatal("agent 需要 -signal 参数")
	}
	if *token == "" {
		*token = os.Getenv("VNET_TOKEN")
	}
	if *name == "" {
		*name, _ = os.Hostname()
	}
	node := NewPeerNode(*signal, *token, *name, "agent", runtime.GOOS)
	srv := newRPCServer(node, newScreenMgr(node))
	_ = srv
	log.Printf("agent 启动 name=%s signal=%s", *name, *signal)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		// 断线自动重连
		backoff := time.Second
		for {
			err := node.Start()
			if err != nil {
				log.Printf("信令断开：%v，%v 后重连", err, backoff)
			}
			select {
			case <-node.done:
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			node = NewPeerNode(*signal, *token, *name, "agent", runtime.GOOS)
			newRPCServer(node, newScreenMgr(node))
		}
	}()
	// 简单保活：每 30s 打一条日志
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for range tick.C {
		log.Printf("agent 在线，节点数=%d", len(node.roster))
	}
}
