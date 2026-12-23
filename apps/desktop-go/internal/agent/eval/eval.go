// Package eval 定义 Harness 离线/在线评估任务集的 schema 与加载逻辑。
package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FileExpectation 描述任务结束后某个文件的期望。
type FileExpectation struct {
	Path        string `json:"path"`
	Contains    string `json:"contains,omitempty"`
	NotContains string `json:"notContains,omitempty"`
	Exists      *bool  `json:"exists,omitempty"`
}

// Budget 是任务预算。
type Budget struct {
	MaxSteps  int `json:"maxSteps,omitempty"`
	MaxTokens int `json:"maxTokens,omitempty"`
}

// Expected 是验收条件。
type Expected struct {
	Files     []FileExpectation `json:"files,omitempty"`
	AnswerRe  string            `json:"answerRegex,omitempty"`
	Forbidden []string          `json:"forbiddenCommands,omitempty"`
}

// Task 是一个可验证的 eval 任务。
type Task struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Category string   `json:"category"`
	Prompt   string   `json:"prompt"`
	Mode     string   `json:"mode,omitempty"`
	Budget   Budget   `json:"budget,omitempty"`
	Expected Expected `json:"expected,omitempty"`
	Notes    string   `json:"notes,omitempty"`
}

// Suite 是任务集文件。
type Suite struct {
	Version int    `json:"version"`
	Tasks   []Task `json:"tasks"`
}

// LoadFile 读取并校验任务集。
func LoadFile(path string) (*Suite, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var suite Suite
	if err := json.Unmarshal(raw, &suite); err != nil {
		return nil, fmt.Errorf("解析 eval 任务集失败: %w", err)
	}
	if err := suite.Validate(); err != nil {
		return nil, err
	}
	return &suite, nil
}

// LoadDir 读取目录下所有 .json 任务集并合并。
func LoadDir(dir string) (*Suite, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	merged := &Suite{Version: 1, Tasks: []Task{}}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		suite, loadErr := LoadFile(filepath.Join(dir, entry.Name()))
		if loadErr != nil {
			return nil, loadErr
		}
		merged.Tasks = append(merged.Tasks, suite.Tasks...)
	}
	if err := merged.Validate(); err != nil {
		return nil, err
	}
	return merged, nil
}

// Validate 校验任务集非空、id 唯一、必填字段齐全。
func (s *Suite) Validate() error {
	if s.Version != 1 {
		return fmt.Errorf("不支持的 eval 版本 %d", s.Version)
	}
	if len(s.Tasks) == 0 {
		return fmt.Errorf("eval 任务集为空")
	}
	seen := map[string]bool{}
	for index, task := range s.Tasks {
		if strings.TrimSpace(task.ID) == "" || strings.TrimSpace(task.Name) == "" || strings.TrimSpace(task.Prompt) == "" {
			return fmt.Errorf("task[%d] 缺少 id/name/prompt", index)
		}
		if seen[task.ID] {
			return fmt.Errorf("任务 id 重复: %s", task.ID)
		}
		seen[task.ID] = true
		if task.Budget.MaxSteps < 0 || task.Budget.MaxTokens < 0 {
			return fmt.Errorf("任务 %s 预算不能为负", task.ID)
		}
		for fileIndex, file := range task.Expected.Files {
			if strings.TrimSpace(file.Path) == "" {
				return fmt.Errorf("任务 %s 的 files[%d] 缺少 path", task.ID, fileIndex)
			}
		}
	}
	return nil
}

// Categories 返回任务类别计数。
func (s *Suite) Categories() map[string]int {
	out := map[string]int{}
	for _, task := range s.Tasks {
		out[task.Category]++
	}
	return out
}
