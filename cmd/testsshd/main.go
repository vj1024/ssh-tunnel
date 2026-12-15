// Command testsshd starts a local SSH server for manual testing, with a
// tiny web service behind it that only the server can reach.
//
//	go run ./cmd/testsshd
//
//	SSH   127.0.0.1:2222   user "test", password "test"
//	HTTP  127.0.0.1:3000   http://127.0.0.1:3000  (forward it with 8080 → 127.0.0.1:3000)
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"

	"github.com/vj1024/ssh-tunnel/engine"
	"github.com/vj1024/ssh-tunnel/internal/testsshd"
)

func main() {
	var sshAddr, httpAddr string
	flag.StringVar(&sshAddr, "ssh", "127.0.0.1:2222", "SSH listen address")
	flag.StringVar(&httpAddr, "http", "127.0.0.1:3000", "address of the demo web service")
	flag.Parse()
	log.SetFlags(log.Ltime)

	sshd, err := testsshd.Listen(sshAddr, testsshd.Options{User: "test", Password: "test"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("SSH  %s  user=test password=test\n", sshd.Addr())
	fmt.Printf("     主机指纹 %s (%s)\n", engine.HostKeyFingerprint(sshd.HostKey()), sshd.HostKey().Type())

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><h1>隧道已打通</h1><p>这个页面来自只有测试服务器自己能访问的 127.0.0.1:%s，现在通过 SSH 隧道到达了你的浏览器。</p><p>remote=%s</p>", httpAddr, r.RemoteAddr)
	})
	ln, err := net.Listen("tcp", httpAddr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("HTTP http://%s  (只监听本机，需要通过隧道访问)\n", ln.Addr())
	go http.Serve(ln, mux)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	<-ctx.Done()
	sshd.Close()
}
