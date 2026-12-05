//go:build !windows

package app

import (
	"errors"
	"syscall"
)

// addrInUse 判断监听失败是不是端口被占用。
func addrInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }
