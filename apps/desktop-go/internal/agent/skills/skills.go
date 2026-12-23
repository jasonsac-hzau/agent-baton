// Package skills 实现技能的发现、目录渲染与按需加载（progressive disclosure）。
package skills

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"baton/internal/agent/tool"
)

// Skill 是一个技能包（SKILL.md：frontmatter + 正文）。
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	WhenToUse   string `json:"whenToUse,omitempty"`
	Body        string `json:"body"`
	Path        string `json:"path"`
	Scope       string `json:"scope"` // user | workspace
}

// Load 扫描用户级与工作区级技能；同名时工作区覆盖用户级。结果按名称排序。
func Load(workspace string) ([]Skill, []string) {
	warnings := []string{}
	byName := map[string]Skill{}
	order := []string{}
	loadDir := func(root, scope string) {
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := filepath.Join(root, entry.Name(), "SKILL.md")
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				continue
			}
			skill, parseErr := parseSkill(string(raw), entry.Name(), scope, path)
			if parseErr != nil {
				warnings = append(warnings, parseErr.Error())
				continue
			}
			key := strings.ToLower(skill.Name)
			if _, exists := byName[key]; exists {
				// 后加载的覆盖先加载的（workspace 覆盖 user）
				for index, name := range order {
					if name == key {
						order = append(order[:index], order[index+1:]...)
						break
					}
				}
			}
			byName[key] = skill
			order = append(order, key)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		loadDir(filepath.Join(home, ".baton", "skills"), "user")
	}
	if strings.TrimSpace(workspace) != "" {
		loadDir(filepath.Join(workspace, ".baton", "skills"), "workspace")
	}
	out := make([]Skill, 0, len(byName))
	for _, skill := range byName {
		out = append(out, skill)
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, warnings
}

func parseSkill(raw, dirName, scope, path string) (Skill, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	meta := map[string]string{}
	body := normalized
	if strings.HasPrefix(normalized, "---\n") {
		rest := normalized[4:]
		end := strings.Index(rest, "\n---\n")
		if end < 0 {
			if strings.HasSuffix(rest, "\n---") {
				end = len(rest) - 4
				rest += "\n"
			} else {
				return Skill{}, fmt.Errorf("技能 %s: frontmatter 未闭合，已跳过", path)
			}
		}
		front := rest[:end]
		// 正文从结束分隔符之后开始
		after := rest[end+len("\n---\n"):]
		body = strings.TrimSpace(after)
		for _, line := range strings.Split(front, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			colon := strings.Index(line, ":")
			if colon <= 0 {
				continue
			}
			key := strings.TrimSpace(line[:colon])
			value := strings.TrimSpace(line[colon+1:])
			value = strings.Trim(value, `"'`)
			meta[key] = value
		}
	} else {
		body = strings.TrimSpace(normalized)
	}
	name := strings.TrimSpace(meta["name"])
	if name == "" {
		name = dirName
	}
	description := strings.TrimSpace(meta["description"])
	if description == "" {
		for _, line := range strings.Split(body, "\n") {
			trimmed := strings.TrimSpace(strings.TrimLeft(line, "# "))
			if trimmed != "" {
				description = trimmed
				break
			}
		}
	}
	if len([]rune(description)) > 120 {
		description = string([]rune(description)[:120]) + "…"
	}
	when := strings.TrimSpace(meta["whenToUse"])
	if when == "" {
		when = strings.TrimSpace(meta["when_to_use"])
	}
	return Skill{Name: name, Description: description, WhenToUse: when, Body: body, Path: path, Scope: scope}, nil
}

// CatalogText 渲染技能目录（名称 + 一句话描述 + 触发条件），不含正文。
func CatalogText(list []Skill) string {
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# 技能目录\n")
	b.WriteString("需要某项技能的完整步骤时，调用 skill(name) 加载正文；不要凭空假设技能内容。\n")
	for _, skill := range list {
		b.WriteString("- " + skill.Name)
		if skill.Description != "" {
			b.WriteString(": " + skill.Description)
		}
		if skill.WhenToUse != "" {
			b.WriteString("（适用：" + skill.WhenToUse + "）")
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// Find 按名称查找技能（大小写不敏感）。
func Find(list []Skill, name string) (Skill, bool) {
	for _, skill := range list {
		if strings.EqualFold(skill.Name, strings.TrimSpace(name)) {
			return skill, true
		}
	}
	return Skill{}, false
}

// RegisterTool 注册 skill(name) 工具（按需加载技能正文）。
func RegisterTool(reg *tool.Registry) error {
	if _, exists := reg.Get("skill"); exists {
		return nil
	}
	parameters := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name": map[string]any{"type": "string", "description": "技能名称（来自上下文中的技能目录）"},
		},
		"required":             []any{"name"},
		"additionalProperties": false,
	}
	return reg.Register(tool.Tool{
		Name:        "skill",
		Description: "按名称加载一个技能的完整说明正文（先查看上下文里的技能目录）。",
		Parameters:  parameters,
		ReadOnly:    true, ConcurrencySafe: true,
		Handler: func(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
			name, _ := args["name"].(string)
			skills, _ := Load(env.Workspace)
			skill, ok := Find(skills, name)
			if !ok {
				names := make([]string, 0, len(skills))
				for _, item := range skills {
					names = append(names, item.Name)
				}
				hint := "当前没有可用技能"
				if len(names) > 0 {
					hint = "可用技能: " + strings.Join(names, ", ")
				}
				return tool.Result{OK: false, Error: &tool.Error{Code: "unknown_skill", Message: "未知技能: " + name, Hint: hint}}
			}
			return tool.Result{
				OK: true, Data: map[string]any{"name": skill.Name, "description": skill.Description, "body": skill.Body},
				Render: skill.Body, Target: skill.Name, Summary: "已加载技能",
			}
		},
	})
}
