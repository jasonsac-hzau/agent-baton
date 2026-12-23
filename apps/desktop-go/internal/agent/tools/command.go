package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"baton/internal/agent/tool"
)

const maxCommandOutputBytes = 256 * 1024

type cappedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	remaining := c.limit - c.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			c.buf.Write(p[:remaining])
			c.truncated = true
		} else {
			c.buf.Write(p)
		}
	} else if len(p) > 0 {
		c.truncated = true
	}
	// 始终报告全部写入成功，避免子进程因管道写失败提前退出
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (c *cappedBuffer) Truncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.truncated
}

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		comspec := os.Getenv("ComSpec")
		if strings.TrimSpace(comspec) == "" {
			comspec = "cmd.exe"
		}
		return exec.CommandContext(ctx, comspec, "/d", "/s", "/c", command)
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}

func runCommandHandler(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
	command, _ := tool.ArgString(args, "command")
	if strings.TrimSpace(command) == "" {
		return errResult("invalid_args", "command 不能为空", "")
	}
	cwdRaw, _ := tool.ArgString(args, "cwd")
	cwd, err := securePath(env.Workspace, cwdRaw)
	if err != nil {
		return mapPathError(err)
	}
	info, statErr := os.Stat(cwd)
	if statErr != nil {
		return mapPathError(statErr)
	}
	if !info.IsDir() {
		return errResult("not_a_directory", "cwd 不是目录: "+cwdRaw, "")
	}
	timeoutMs, ok := tool.ArgInt(args, "timeoutMs")
	if !ok || timeoutMs <= 0 {
		timeoutMs = 60000
	}
	if timeoutMs > 300000 {
		timeoutMs = 300000
	}
	retain, _ := tool.ArgBool(args, "retain")

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	cmd := shellCommand(runCtx, command)
	cmd.Dir = cwd
	output := &cappedBuffer{limit: maxCommandOutputBytes}
	cmd.Stdout = output
	cmd.Stderr = output
	runErr := cmd.Run()

	text := strings.TrimRight(output.String(), "\r\n")
	timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded)
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else if timedOut {
			exitCode = -1
		} else if ctx.Err() != nil {
			return errResult("cancelled", "命令已取消", "")
		} else {
			exitCode = -1
		}
	}
	data := map[string]any{
		"command": command, "exitCode": exitCode, "output": text,
		"timedOut": timedOut, "truncated": output.Truncated(),
	}
	render := text
	if render == "" {
		render = "(no output)"
	}
	if timedOut {
		render = fmt.Sprintf("Command timed out after %dms\n%s", timeoutMs, render)
		return tool.Result{
			OK: false, Data: data, Render: render, Retain: retain,
			Error:   &tool.Error{Code: "timeout", Message: fmt.Sprintf("命令超时（%dms）", timeoutMs), Retryable: false},
			Summary: "timeout",
		}
	}
	if runErr != nil {
		if exitCode >= 0 {
			render = fmt.Sprintf("exit code %d\n%s", exitCode, render)
		}
		return tool.Result{
			OK: false, Data: data, Render: render, Retain: retain,
			Error:   &tool.Error{Code: "command_failed", Message: fmt.Sprintf("命令退出码 %d", exitCode), Hint: "请阅读输出并修正后重试"},
			Summary: fmt.Sprintf("exit %d", exitCode),
		}
	}
	return tool.Result{OK: true, Data: data, Render: render, Retain: retain, Summary: "exit 0"}
}

func registerCommand(reg *tool.Registry) error {
	return reg.Register(tool.Tool{
		Name: "run_command", Description: "在工作区内执行 shell 命令并返回输出（非零退出码会标记为失败）。需要审批/策略允许的命令才能执行。",
		Parameters: objectSchema(map[string]any{
			"command":   stringProp("要执行的 shell 命令"),
			"cwd":       stringProp("工作目录（相对工作区），默认工作区根目录"),
			"timeoutMs": intRangeProp("超时毫秒数 1–300000，默认 60000", 1, 300000),
			"retain":    boolProp("true 时标记该输出在压缩后仍尽量保留（用于关键测试结果）"),
		}, "command"),
		ReadOnly: false, ConcurrencySafe: false, Timeout: 330 * time.Second,
		Handler: runCommandHandler,
	})
}
