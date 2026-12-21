// 虚拟网总控台 · Windows 桌面外壳
// 内嵌 index.html，起本地 http 服务，用 Edge/Chrome 的应用窗口模式打开，
// 关掉窗口后进程自动退出。
package main

import (
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

//go:embed web
var webFS embed.FS

var (
	beatAt  atomic.Int64 // 最后一次心跳
	sawBeat atomic.Bool
	byeFlag atomic.Bool
)

const version = "1.0"

func main() {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		fatal(err)
	}
	page, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		fatal(err)
	}
	html := injectShell(string(page))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(html))
	})
	mux.HandleFunc("/api/beat", func(w http.ResponseWriter, r *http.Request) {
		beatAt.Store(time.Now().UnixMilli())
		sawBeat.Store(true)
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/bye", func(w http.ResponseWriter, r *http.Request) {
		byeFlag.Store(true)
		w.Write([]byte("bye"))
	})
	mux.HandleFunc("/api/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"app":"vnet-console","version":%q,"os":%q}`, version, osName())
	})

	srv := &http.Server{Handler: mux}
	registerShellAPI(mux)
	registerLanScan(mux)
	go srv.Serve(ln)
	go watchLife()

	profile := filepath.Join(os.TempDir(), "vnet-console-profile")
	if os.Getenv("VNET_NO_OPEN") == "" {
		if err := openApp(url, profile); err != nil {
			fatal(err)
		}
	} else {
		fmt.Println("URL:", url)
	}

	// 兜底：浏览器彻底没起起来时，别留一个空白进程
	time.Sleep(3 * time.Second)
	if !sawBeat.Load() {
		log.Println("未能检测到界面心跳，可能浏览器未启动；120 秒后退出")
	}

	select {}
}

func watchLife() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	grace := time.Now().Add(120 * time.Second)
	for range t.C {
		if byeFlag.Load() {
			onExit()
			time.Sleep(300 * time.Millisecond)
			os.Exit(0)
		}
		if !sawBeat.Load() {
			if time.Now().After(grace) {
				onExit()
				os.Exit(0)
			}
			continue
		}
		// 窗口最小化时浏览器会节流定时器，阈值放宽到 10 分钟
		if time.Since(time.UnixMilli(beatAt.Load())) > 10*time.Minute {
			onExit()
			os.Exit(0)
		}
	}
}

func injectShell(html string) string {
	plat := os.Getenv("VNET_PLATFORM")
	if plat == "" {
		plat = "windows"
	}
	snippet := `<script>
window.__SHELL__={app:true,platform:"` + plat + `",version:"` + version + `"};
(function(){
  function beat(){ try{ fetch("/api/beat",{cache:"no-store"}).catch(function(){}); }catch(e){} }
  beat(); setInterval(beat, 4000);
  window.addEventListener("pagehide", function(){ try{ navigator.sendBeacon("/api/bye","1"); }catch(e){} });
  window.addEventListener("beforeunload", function(){ try{ navigator.sendBeacon("/api/bye","1"); }catch(e){} });
})();
</script>`
	idx := -1
	for i := len(html) - 7; i >= 0; i-- {
		if html[i:i+7] == "</body>" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return html + snippet
	}
	return html[:idx] + snippet + html[idx:]
}

func osName() string {
	if p := os.Getenv("VNET_PLATFORM"); p != "" {
		return p
	}
	return "windows"
}

func fatal(err error) {
	log.Println(err)
	// windowsgui 下没有控制台，用系统弹窗提示
	msgBox("虚拟网总控台启动失败：\n" + err.Error())
	os.Exit(1)
}
