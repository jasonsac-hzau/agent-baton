package context

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// DynamicInput 是 L2 动态状态的输入。
type DynamicInput struct {
	Workspace  string
	Mode       string
	Model      string
	Now        time.Time
	Todos      []TodoItem
	DisableGit bool
}

// BuildDynamic 生成易变尾部状态段（只包含当前事实；不包含 token 水位/提醒）。
func BuildDynamic(in DynamicInput) string {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	lines := []string{}
	lines = append(lines, "# 当前状态")
	if in.Workspace != "" {
		lines = append(lines, "工作区: "+in.Workspace)
	}
	lines = append(lines, "时间: "+now.Format("2006-01-02 15:04 MST"))
	lines = append(lines, "系统: "+runtime.GOOS+"/"+runtime.GOARCH)
	if in.Mode != "" {
		lines = append(lines, "模式: "+in.Mode)
	}
	if in.Model != "" {
		lines = append(lines, "模型: "+in.Model)
	}
	if len(in.Todos) > 0 {
		lines = append(lines, "待办:")
		for index, item := range in.Todos {
			if index >= 20 {
				lines = append(lines, "- …")
				break
			}
			mark := " "
			switch item.Status {
			case "completed":
				mark = "x"
			case "in_progress":
				mark = "~"
			}
			lines = append(lines, fmt.Sprintf("- [%s] %s", mark, item.Text))
		}
	}
	if in.Workspace != "" && !in.DisableGit {
		if gitSummary := readGitStatus(in.Workspace); gitSummary != "" {
			lines = append(lines, "Git:")
			lines = append(lines, gitSummary)
		}
	}
	return "<system-reminder>\n" + strings.Join(lines, "\n") + "\n</system-reminder>"
}

func readGitStatus(workspace string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", workspace, "status", "--porcelain=v1", "-b")
	raw, err := cmd.Output()
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n"))
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, 12)
	if len(lines) > 0 {
		branch := strings.TrimSpace(strings.TrimPrefix(lines[0], "##"))
		if len([]rune(branch)) > 120 {
			branch = string([]rune(branch)[:120]) + "…"
		}
		if branch != "" {
			out = append(out, "branch: "+branch)
		}
		rest := lines[1:]
		limit := len(rest)
		if limit > 10 {
			limit = 10
		}
		for index := 0; index < limit; index++ {
			out = append(out, strings.TrimSpace(rest[index]))
		}
		if len(rest) > limit {
			out = append(out, fmt.Sprintf("… 还有 %d 项变更", len(rest)-limit))
		}
	}
	return strings.Join(out, "\n")
}
