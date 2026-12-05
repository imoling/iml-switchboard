package app

import (
	"errors"
	"syscall"
)

// wsaeAddrInUse 是 Windows 套接字的「地址已在使用」（WSAEADDRINUSE）。Go 在 Windows 上的 syscall.EADDRINUSE
// 是自己编的号，监听失败时实际拿到的是这个，两者不互认
const wsaeAddrInUse = syscall.Errno(10048)

// addrInUse 判断监听失败是不是端口被占用。
func addrInUse(err error) bool {
	return errors.Is(err, wsaeAddrInUse) || errors.Is(err, syscall.EADDRINUSE)
}
