package app

import (
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
)

// 只保存端口；环境变量中的主机文本不会传给监听器或 HTTP 客户端。
type localPort uint16

const loopbackPrefix = "127.0.0.1:"

var errListenAddr = errors.New("IMLS_ADDR 必须为 127.0.0.1:<端口>，端口为 1–65535 的十进制数字")

func configuredPort() (localPort, error) {
	raw := os.Getenv("IMLS_ADDR")
	if raw == "" {
		return 18081, nil
	}
	digits, ok := strings.CutPrefix(raw, loopbackPrefix)
	if !ok {
		return 0, errListenAddr
	}
	port, err := strconv.ParseUint(digits, 10, 16)
	if err != nil || port == 0 {
		return 0, errListenAddr
	}
	return localPort(port), nil
}

func (p localPort) addr() string    { return loopbackPrefix + strconv.Itoa(int(p)) }
func (p localPort) baseURL() string { return "http://" + p.addr() }
func (p localPort) listen(bind func(string, string) (net.Listener, error)) (net.Listener, error) {
	if p == 0 {
		return nil, errListenAddr
	}
	return bind("tcp4", p.addr())
}

// ConfiguredBaseURL 在 stdio MCP 探测或启动后台之前验证地址。
func ConfiguredBaseURL() (string, error) {
	p, err := configuredPort()
	if err != nil {
		return "", err
	}
	return p.baseURL(), nil
}

// BaseURL 与此 App 的监听器使用同一个已验证的端口。
func (a *App) BaseURL() string { return a.port.baseURL() }
