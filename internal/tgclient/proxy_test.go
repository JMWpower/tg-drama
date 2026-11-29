package tgclient

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// echoServer 起一个 TCP 回显服务：接通先发一句问候（测 CONNECT 后
// 服务端立即发来的字节会不会被 ReadResponse 的 bufio 吞掉），之后原样回显。
func echoServer(t *testing.T) (addr string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				fmt.Fprint(c, "HI\r\n")
				buf := make([]byte, 1024)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						c.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}(c)
		}
	}()
	return ln.Addr().String(), func() { ln.Close() }
}

// connectProxy 起一个只支持 CONNECT 的 HTTP 代理；wantAuth 非空时要求
// Proxy-Authorization: Basic <wantAuth>，否则 407。
func connectProxy(t *testing.T, wantAuth string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only CONNECT", http.StatusMethodNotAllowed)
			return
		}
		if wantAuth != "" {
			if r.Header.Get("Proxy-Authorization") != "Basic "+wantAuth {
				w.Header().Set("Proxy-Authenticate", `Basic realm="test"`)
				http.Error(w, "proxy auth required", http.StatusProxyAuthRequired)
				return
			}
		}
		target, err := net.DialTimeout("tcp", r.Host, 5*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			target.Close()
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		client, brw, err := hj.Hijack()
		if err != nil {
			target.Close()
			return
		}
		fmt.Fprint(client, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { io.Copy(target, brw); target.Close(); client.Close() }()
		go func() { io.Copy(client, target); target.Close(); client.Close() }()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHTTPConnectDialer(t *testing.T) {
	echoAddr, closeEcho := echoServer(t)
	defer closeEcho()
	proxy := connectProxy(t, "")

	d, err := proxyDialer("http://" + strings.TrimPrefix(proxy.URL, "http://"))
	if err != nil {
		t.Fatalf("proxyDialer: %v", err)
	}
	conn, err := d.Dial("tcp", echoAddr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	// 服务端接通即发的问候：可能已进 bufio，必须能读到
	br := bufio.NewReader(conn)
	greet, err := br.ReadString('\n')
	if err != nil || greet != "HI\r\n" {
		t.Fatalf("greeting = %q, err = %v", greet, err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	// 注意：这里用 br 读回显，模拟真实调用方直接用 conn 读的场景下
	// bufferedConn 仍能正确回放已缓冲字节
	echo := make([]byte, 4)
	if _, err := io.ReadFull(br, echo); err != nil || string(echo) != "ping" {
		t.Fatalf("echo = %q, err = %v", echo, err)
	}
}

func TestHTTPConnectDialerAuth(t *testing.T) {
	echoAddr, closeEcho := echoServer(t)
	defer closeEcho()
	want := base64.StdEncoding.EncodeToString([]byte("user:pass"))
	proxy := connectProxy(t, want)
	proxyHost := strings.TrimPrefix(proxy.URL, "http://")

	okDialer, err := proxyDialer("http://user:pass@" + proxyHost)
	if err != nil {
		t.Fatalf("proxyDialer: %v", err)
	}
	conn, err := okDialer.Dial("tcp", echoAddr)
	if err != nil {
		t.Fatalf("Dial with auth: %v", err)
	}
	conn.Close()

	badDialer, err := proxyDialer("http://user:wrong@" + proxyHost)
	if err != nil {
		t.Fatalf("proxyDialer: %v", err)
	}
	if _, err := badDialer.Dial("tcp", echoAddr); err == nil {
		t.Fatal("Dial with wrong auth should fail")
	}
}

func TestProxyDialerUnknownScheme(t *testing.T) {
	if _, err := proxyDialer("foo://127.0.0.1:1"); err == nil {
		t.Fatal("unknown scheme should fail")
	}
}
