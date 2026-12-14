// Package wire 负责把三个 adapter 的「发现」能力接到 workspace 上。
//
// 为什么不直接 import：adapters 已经依赖 domain，若 workspace 再依赖 adapters，
// 会形成 workspace → adapters → domain 与 server → workspace 的双向缠绕。
// 用注册式接线让依赖方向保持单向：main 认识所有人，其余包互不相识。
package wire

import (
	"os"
	"path/filepath"

	"baton/internal/adapters/datalens"
	"baton/internal/adapters/dsh"
	"baton/internal/adapters/workbuddy"
	"baton/internal/workspace"
)

type hit struct {
	Path         string
	Tool         string
	LastActiveMS int64
}

// Register 注册三个发现来源；重复调用只生效一次。
func Register() {
	if registered {
		return
	}
	registered = true
	workspace.RegisterHitSource(workbuddyHits)
	workspace.RegisterHitSource(dshHits)
	workspace.RegisterHitSource(datalensHits)
}

var registered bool

func workbuddyHits() []struct {
	Path         string
	Tool         string
	LastActiveMS int64
} {
	root := workbuddy.ProjectsDir()
	buckets, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	out := make([]hit, 0, 32)
	for _, bucket := range buckets {
		if !bucket.IsDir() {
			continue
		}
		dir := filepath.Join(root, bucket.Name())
		files, readErr := os.ReadDir(dir)
		if readErr != nil {
			continue
		}
		for _, file := range files {
			if file.IsDir() || filepath.Ext(file.Name()) != ".jsonl" {
				continue
			}
			full := filepath.Join(dir, file.Name())
			cwd := workbuddy.ProbeCwd(full)
			if cwd == "" {
				continue
			}
			info, statErr := file.Info()
			if statErr != nil {
				continue
			}
			out = append(out, hit{Path: cwd, Tool: "workbuddy", LastActiveMS: info.ModTime().UnixMilli()})
		}
	}
	return convert(out, "workbuddy")
}

func dshHits() []struct {
	Path         string
	Tool         string
	LastActiveMS int64
} {
	root := dsh.SessionsRoot()
	buckets, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	out := make([]hit, 0, 16)
	for _, bucket := range buckets {
		if !bucket.IsDir() {
			continue
		}
		dir := filepath.Join(root, bucket.Name())
		sessions, readErr := os.ReadDir(dir)
		if readErr != nil {
			continue
		}
		for _, session := range sessions {
			if !session.IsDir() {
				continue
			}
			full := filepath.Join(dir, session.Name(), dsh.SessionFileName)
			info, statErr := os.Stat(full)
			if statErr != nil {
				continue
			}
			cwd := dsh.ProbeCwd(full)
			if cwd == "" {
				continue
			}
			out = append(out, hit{Path: cwd, Tool: "dsh", LastActiveMS: info.ModTime().UnixMilli()})
		}
	}
	return convert(out, "dsh")
}

func datalensHits() []struct {
	Path         string
	Tool         string
	LastActiveMS int64
} {
	traces := datalens.ListWorkspaces()
	out := make([]hit, 0, len(traces))
	for _, trace := range traces {
		out = append(out, hit{Path: trace.Workspace, Tool: "datalens", LastActiveMS: trace.LastActiveMS})
	}
	return convert(out, "datalens")
}

func convert(items []hit, tool string) []struct {
	Path         string
	Tool         string
	LastActiveMS int64
} {
	out := make([]struct {
		Path         string
		Tool         string
		LastActiveMS int64
	}, 0, len(items))
	for _, item := range items {
		out = append(out, struct {
			Path         string
			Tool         string
			LastActiveMS int64
		}{Path: item.Path, Tool: tool, LastActiveMS: item.LastActiveMS})
	}
	return out
}
