package main

// HF 单端口复用器：
//   /ws        -> controlnet 信令 + P2P 失败中继
//   /vnet/ws   -> vnet L2/L3 中继
//   /          -> 健康检查
// HF Docker Space 只对外暴露一个端口，所以这里把两个服务合并到 7860。
import (
	"flag"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
)

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		log.Fatalf("bad proxy target %q: %v", s, err)
	}
	return u
}

func newProxy(target string, rewritePath string) *httputil.ReverseProxy {
	u := mustURL(target)
	p := httputil.NewSingleHostReverseProxy(u)
	orig := p.Director
	p.Director = func(r *http.Request) {
		orig(r)
		if rewritePath != "" {
			r.URL.Path = rewritePath
			r.URL.RawPath = ""
		}
	}
	return p
}

func main() {
	addr := flag.String("addr", ":7860", "监听地址（HF 用 :7860）")
	signal := flag.String("signal", "http://127.0.0.1:8780", "controlnet 信令后端")
	vnet := flag.String("vnet", "http://127.0.0.1:8781", "vnet 中继后端")
	flag.Parse()

	if p := os.Getenv("PORT"); p != "" && !strings.HasPrefix(p, ":") {
		*addr = ":" + p
	}

	sigProxy := newProxy(*signal, "")
	vnetProxy := newProxy(*vnet, "/ws")

	mux := http.NewServeMux()
	mux.HandleFunc("/vnet/ws", func(w http.ResponseWriter, r *http.Request) {
		vnetProxy.ServeHTTP(w, r)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		sigProxy.ServeHTTP(w, r)
	})

	log.Printf("HF 公共节点入口 %s -> signal=%s vnet=%s", *addr, *signal, *vnet)
	if err := http.ListenAndServe(*addr, mux); err != nil {
		log.Fatal(err)
	}
}
