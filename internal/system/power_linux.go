//go:build linux

package system

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Power authenticates the pi account before requesting a host power action.
func Power(ctx context.Context, action, password string) error {
	if os.Geteuid() != 0 {
		return errors.New("电源操作需要以 root 运行的面板服务")
	}
	var flag string
	switch action {
	case "reboot":
		flag = "-r"
	case "shutdown":
		flag = "-h"
	default:
		return errors.New("不支持的电源操作")
	}
	if password == "" || len(password) > 512 || strings.ContainsAny(password, "\r\n\x00") {
		return errors.New("无效的 sudo 密码")
	}
	if err := authenticatePi(ctx, password); err != nil {
		return err
	}
	if err := exec.CommandContext(ctx, "/sbin/shutdown", flag, "now").Run(); err != nil {
		return fmt.Errorf("执行电源操作失败: %w", err)
	}
	return nil
}

func authenticatePi(ctx context.Context, password string) error {
	account, err := user.Lookup("pi")
	if err != nil {
		return fmt.Errorf("查找 pi 用户失败: %w", err)
	}
	uid, err := strconv.Atoi(account.Uid)
	if err != nil {
		return fmt.Errorf("无效的 pi 用户 ID: %w", err)
	}
	gid, err := strconv.Atoi(account.Gid)
	if err != nil {
		return fmt.Errorf("无效的 pi 用户组 ID: %w", err)
	}
	dir, err := os.MkdirTemp("/tmp", "pi-panel-askpass-")
	if err != nil {
		return fmt.Errorf("创建 sudo 认证目录失败: %w", err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0711); err != nil {
		return fmt.Errorf("设置 sudo 认证目录权限失败: %w", err)
	}
	fifo := dir + "/password"
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		return fmt.Errorf("创建 sudo 认证管道失败: %w", err)
	}
	if err := os.Chown(fifo, uid, gid); err != nil {
		return fmt.Errorf("设置 sudo 认证管道权限失败: %w", err)
	}
	helper := dir + "/askpass"
	script := "#!/bin/sh\nIFS= read -r password < '" + fifo + "' || exit 1\nprintf '%s\\n' \"$password\"\n"
	if err := os.WriteFile(helper, []byte(script), 0755); err != nil {
		return fmt.Errorf("创建 sudo askpass 失败: %w", err)
	}
	cmd := exec.CommandContext(ctx, "/usr/sbin/runuser", "-u", "pi", "--", "/usr/bin/sudo", "-k", "-A", "-v")
	cmd.Env = append(os.Environ(), "SUDO_ASKPASS="+helper)
	return runPasswordValidation(ctx, cmd, fifo, password)
}

func runPasswordValidation(ctx context.Context, cmd *exec.Cmd, fifo, password string) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	done := make(chan struct{})
	sent := make(chan int, 1)
	go func() {
		count := 0
		defer func() { sent <- count }()
		for {
			fd, err := syscall.Open(fifo, syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
			if err == nil {
				f := os.NewFile(uintptr(fd), fifo)
				if _, err := f.WriteString(password + "\n"); err == nil {
					count++
				}
				f.Close()
			}
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	err := cmd.Run()
	close(done)
	count := <-sent
	if err != nil {
		return errors.New("sudo 密码验证失败或 sudo 不可用")
	}
	if count == 0 {
		return errors.New("sudo 未要求密码，拒绝执行电源操作；请检查 sudoers 认证配置")
	}
	return nil
}
