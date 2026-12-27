package main

import (
	"io"
	"os"

	"github.com/xcrong/tree/internal/logging"
)

// daemonLogFlush 由 redirectDaemonStdio 安装，收尾时排空管道避免末尾日志丢失。
var daemonLogFlush func()

// redirectDaemonStdio 把后台子进程的 stdout/stderr 接到按大小轮转的 ta.log（0600）。
// 为什么在子进程内接管而不是给 os/exec 传 rotateWriter：父进程 ta start 探到健康就退出，
// 非 *os.File 的 Stdout 会由父进程建管道并泵数据，父一退子进程写日志就断管；
// 故子进程内建自己的管道 + 常驻 pump 写进 logging 的 rotateWriter，并关掉继承自父进程的
// ta.log 句柄（Windows 上句柄没关会让轮转 Rename 失败）。
func redirectDaemonStdio(path string) error {
	rw, err := logging.NewRotatingWriter(path)
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		_ = rw.Close()
		return err
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	_ = oldOut.Close()
	_ = oldErr.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(rw, r)
		_ = rw.Close()
		_ = r.Close()
	}()
	daemonLogFlush = func() {
		_ = w.Close()
		<-done
	}
	return nil
}
