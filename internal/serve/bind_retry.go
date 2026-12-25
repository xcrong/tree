package serve

import (
	"fmt"
	"net"
	"time"
)

// bindRetryInterval 是交接重启期间端口等待的轮询间隔。
const bindRetryInterval = 100 * time.Millisecond

// listenWithRetry 只对「地址被占用」短重试：交接重启时新实例先于旧进程 Shutdown 启动，
// 等旧进程释放监听即可；其他监听错误（权限/地址非法等）立刻返回，不空等。
func listenWithRetry(addr string, retry time.Duration) (net.Listener, error) {
	deadline := time.Now().Add(retry)
	for {
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			return ln, nil
		}
		if retry <= 0 || !isAddrInUse(err) || !time.Now().Before(deadline) {
			return nil, fmt.Errorf("监听 %s 失败（端口已被占用？先关掉旧进程：lsof -iTCP:%s -sTCP:LISTEN）：%w",
				addr, listenPort(addr), err)
		}
		time.Sleep(bindRetryInterval)
	}
}
