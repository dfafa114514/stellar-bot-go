package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"stellar-bot-go/internal/bot"
	"stellar-bot-go/internal/server"
)

func main() {
	serverMode := flag.Bool("server", false, "以服务器控制器模式运行（Linux 低占用）")
	listen := flag.String("listen", "", "监听地址（桌面默认 127.0.0.1:17890，控制器默认 :8080）")
	token := flag.String("token", strings.TrimSpace(os.Getenv("STELLAR_TOKEN")), "API 访问 token（控制器模式必填；留空自动生成）")
	noBrowser := flag.Bool("no-browser", false, "桌面模式不自动打开浏览器")
	flag.Parse()

	mode := "desktop"
	defListen := "127.0.0.1:17890"
	if *serverMode {
		mode = "server"
		defListen = ":8080"
		if p := strings.TrimSpace(os.Getenv("PORT")); p != "" {
			defListen = ":" + p
		}
	}
	addr := *listen
	if strings.TrimSpace(addr) == "" {
		addr = defListen
	}
	tok := strings.TrimSpace(*token)
	if mode == "server" && tok == "" {
		tok = randomToken()
		fmt.Printf("[stellar] 自动生成控制器 token: %s\n", tok)
	}

	mgr := bot.NewManager()
	srv := server.New(mgr, mode, tok)
	srv.Listen = addr
	httpSrv := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}

	go func() {
		fmt.Printf("[stellar] Stellar Bot Go %s 启动，模式=%s，监听=%s\n", server.Version, mode, addr)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[stellar] HTTP 服务失败: %v", err)
		}
	}()

	if mode == "desktop" && !*noBrowser {
		url := "http://" + addr
		if strings.HasPrefix(addr, ":") {
			url = "http://127.0.0.1" + addr
		}
		go func() {
			time.Sleep(350 * time.Millisecond)
			openBrowser(url)
		}()
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	fmt.Println("\n[stellar] 正在退出…")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
	mgr.RemoveAll()
}

func randomToken() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
