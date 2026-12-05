package app

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestConfiguredLocalAddress(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		t.Setenv("IMLS_ADDR", "")
		if err := os.Unsetenv("IMLS_ADDR"); err != nil {
			t.Fatal(err)
		}
		checkBindArgs(t, "127.0.0.1:18081")
	})
	for input, want := range map[string]string{"": "127.0.0.1:18081", "127.0.0.1:18081": "127.0.0.1:18081", "127.0.0.1:18091": "127.0.0.1:18091", "127.0.0.1:018091": "127.0.0.1:18091", "127.0.0.1:1": "127.0.0.1:1", "127.0.0.1:65535": "127.0.0.1:65535"} {
		t.Run(input, func(t *testing.T) {
			t.Setenv("IMLS_ADDR", input)
			checkBindArgs(t, want)
			u, err := ConfiguredBaseURL()
			if err != nil || u != "http://"+want {
				t.Fatalf("url=%q, err=%v", u, err)
			}
		})
	}
	for _, input := range []string{"0.0.0.0:42", ":42", "[::]:42", "192.0.2.10:42", "127.0.0.2:42", "localhost:42", "example.invalid:42", "[::1]:42", "[::ffff:127.0.0.1]:42", "127.0.0.1", "127.0.0.1:", "127.0.0.1:http", "http://127.0.0.1:42", " 127.0.0.1:42", " ", "127.0.0.1:0", "127.0.0.1:-1", "127.0.0.1:+1", "127.0.0.1:65536", "127.0.0.1:１",
		"127.0.0.1:42 ", "127.0.0.1:42\n", "127.0.0.1: 42", "127.0.0.1:4_2", "127.0.0.1:0x2a", "127.0.0.1:42:43", "127.0.0.1:000", "127.0.0.1:999999999999999999999999"} {
		t.Run(input, func(t *testing.T) {
			t.Setenv("IMLS_ADDR", input)
			if a, err := New("test"); a != nil || !errors.Is(err, errListenAddr) {
				t.Fatalf("New error=%v", err)
			}
			p, err := configuredPort()
			if !errors.Is(err, errListenAddr) || !strings.Contains(err.Error(), "IMLS_ADDR") || !strings.Contains(err.Error(), "127.0.0.1:<端口>") {
				t.Fatalf("diagnostic=%v", err)
			}
			_, err = p.listen(func(string, string) (net.Listener, error) {
				t.Fatal("rejected configuration reached bind")
				return nil, nil
			})
			if !errors.Is(err, errListenAddr) {
				t.Fatal(err)
			}
			t.Logf("input=%q bind_calls=0 error=%q", input, err)
			if u, err := ConfiguredBaseURL(); u != "" || !errors.Is(err, errListenAddr) {
				t.Fatalf("url=%q, err=%v", u, err)
			}
		})
	}
}

func TestUnconfiguredAppCannotListen(t *testing.T) {
	if err := new(App).Serve(context.Background()); !errors.Is(err, errListenAddr) {
		t.Fatal(err)
	}
}

func TestLocalAddressSnapshot(t *testing.T) {
	t.Setenv("IMLS_ADDR", "127.0.0.1:018091")
	p, err := configuredPort()
	if err != nil {
		t.Fatal(err)
	}
	a := &App{port: p}
	t.Setenv("IMLS_ADDR", "0.0.0.0:42")
	if got := a.BaseURL(); got != "http://127.0.0.1:18091" {
		t.Fatalf("existing app URL changed: %q", got)
	}
	stop := errors.New("bind failed")
	calls := 0
	_, err = a.port.listen(func(network, address string) (net.Listener, error) {
		calls++
		if network != "tcp4" || address != "127.0.0.1:18091" {
			t.Fatalf("bind(%q, %q)", network, address)
		}
		return nil, stop
	})
	if err != stop || calls != 1 {
		t.Fatalf("bind error=%v calls=%d; want original error and no fallback", err, calls)
	}
}

// 捕获生产监听入口传给 bind 的参数，不打开 socket。
func checkBindArgs(t *testing.T, want string) {
	t.Helper()
	p, err := configuredPort()
	if err != nil {
		t.Fatal(err)
	}
	if u, err := ConfiguredBaseURL(); err != nil || u != "http://"+want {
		t.Fatalf("url=%q, err=%v", u, err)
	}
	stop := errors.New("captured bind")
	calls := 0
	_, err = p.listen(func(network, address string) (net.Listener, error) {
		calls++
		if network != "tcp4" || address != want {
			t.Fatalf("bind(%q,%q); want tcp4 %s", network, address, want)
		}
		t.Logf("bind(%q, %q)", network, address)
		return nil, stop
	})
	if err != stop || calls != 1 {
		t.Fatalf("bind error=%v calls=%d; want captured error and one call", err, calls)
	}
}

// 端口被占用时说人话，还指出是哪个端口（自定义端口不能误报成 18081）
func TestServePortInUse(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skip("沙箱不允许监听：", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	err = (&App{port: localPort(port)}).Serve(context.Background())
	if err == nil || !strings.Contains(err.Error(), "后台已经在运行") || !strings.Contains(err.Error(), strconv.Itoa(port)) {
		t.Fatalf("%v", err)
	}
}
