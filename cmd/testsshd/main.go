// Command testsshd starts a local SSH server for manual testing, with a
// tiny web service behind it that only the server can reach.
//
// go run ./cmd/testsshd [-keys authorized_keys]
//
// SSH   127.0.0.1:2222   user "test", password "test"; with -keys also any
//
//	listed public key
//
// HTTP  127.0.0.1:3000   http://127.0.0.1:3000  (forward it with 8080 → 127.0.0.1:3000)
package main

import (
	"bufio"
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
	"golang.org/x/crypto/ssh"
)

func main() {
	var sshAddr, httpAddr, keysFile string
	flag.StringVar(&sshAddr, "ssh", "127.0.0.1:2222", "SSH listen address")
	flag.StringVar(&httpAddr, "http", "127.0.0.1:3000", "address of the demo web service")
	flag.StringVar(&keysFile, "keys", "", "authorized_keys `file`: public keys that may log in as test")
	flag.Parse()
	log.SetFlags(log.Ltime)

	opts := testsshd.Options{User: "test", Password: "test"}
	if keysFile != "" {
		keys, err := loadPublicKeys(keysFile)
		if err != nil {
			log.Fatal(err)
		}
		opts.AuthorizedKeys = keys
		fmt.Printf("     接受 %d 个公钥\n", len(keys))
	}
	sshd, err := testsshd.Listen(sshAddr, opts)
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

// loadPublicKeys reads an authorized_keys file: one public key per line.
func loadPublicKeys(path string) ([]ssh.PublicKey, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var keys []ssh.PublicKey
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(scanner.Text())); err == nil {
			keys = append(keys, key)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%s holds no public key", path)
	}
	return keys, nil
}
