package harness

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"baton/internal/workspace"
)

// Baton Harness 自己的本地工作区列表（ADR-045）。
//
// 与外部工作区注册表（~/.baton/workspaces.json）完全分离：外部模块纳管/切换
// 只影响外部工具观察；Harness 工作区可以由用户直接选择任意本地文件夹，
// 不要求先加入外部注册表。
type WorkspaceRecord struct {
	Path         string `json:"path"`
	Alias        string `json:"alias"`
	AddedAt      string `json:"addedAt"`
	LastOpenedAt string `json:"lastOpenedAt"`
}

type WorkspaceRegistry struct {
	Version    int               `json:"version"`
	ActivePath *string           `json:"activePath"`
	Items      []WorkspaceRecord `json:"items"`
}

const workspaceRegistryVersion = 1

var workspaceRegistryMu sync.Mutex

// WorkspaceRegistryPath 返回 Harness 工作区注册表路径（~/.baton/harness/workspaces.json）。
func WorkspaceRegistryPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".baton", "harness", "workspaces.json")
}

func LoadWorkspaceRegistry() WorkspaceRegistry {
	empty := WorkspaceRegistry{Version: workspaceRegistryVersion, Items: []WorkspaceRecord{}}
	path := WorkspaceRegistryPath()
	if path == "" {
		return empty
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	var parsed WorkspaceRegistry
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return empty
	}
	if parsed.Items == nil {
		parsed.Items = []WorkspaceRecord{}
	}
	parsed.Version = workspaceRegistryVersion
	return parsed
}

func SaveWorkspaceRegistry(registry WorkspaceRegistry) error {
	path := WorkspaceRegistryPath()
	if path == "" {
		return errors.New("无法定位用户目录")
	}
	if registry.Items == nil {
		registry.Items = []WorkspaceRecord{}
	}
	registry.Version = workspaceRegistryVersion
	body, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".workspaces-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if _, err := tmp.Write(body); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// AddWorkspaceRegistry 新增或更新 Baton Harness 工作区记录，并设为最近活动。
func AddWorkspaceRegistry(path, alias string) (WorkspaceRegistry, error) {
	workspaceRegistryMu.Lock()
	defer workspaceRegistryMu.Unlock()
	registry := LoadWorkspaceRegistry()
	normalized := workspace.Normalize(strings.TrimSpace(path))
	if normalized == "" || normalized == "." {
		return registry, errors.New("工作区路径不能为空")
	}
	alias = strings.TrimSpace(alias)
	key := workspace.Key(normalized)
	index := -1
	for i := range registry.Items {
		if workspace.Key(registry.Items[i].Path) == key {
			index = i
			break
		}
	}
	stamp := nowISO()
	var record WorkspaceRecord
	if index >= 0 {
		record = registry.Items[index]
		record.Path = normalized
		if alias != "" {
			record.Alias = alias
		}
		if strings.TrimSpace(record.Alias) == "" {
			record.Alias = workspace.Name(normalized)
		}
		record.LastOpenedAt = stamp
		registry.Items = append(registry.Items[:index], registry.Items[index+1:]...)
	} else {
		if alias == "" {
			alias = workspace.Name(normalized)
		}
		record = WorkspaceRecord{Path: normalized, Alias: alias, AddedAt: stamp, LastOpenedAt: stamp}
	}
	registry.Items = append([]WorkspaceRecord{record}, registry.Items...)
	active := record.Path
	registry.ActivePath = &active
	if err := SaveWorkspaceRegistry(registry); err != nil {
		return registry, err
	}
	return registry, nil
}

// ListWorkspaceRecords 返回按最近打开倒序排列的 Harness 工作区。
func ListWorkspaceRecords() []WorkspaceRecord {
	registry := LoadWorkspaceRegistry()
	items := make([]WorkspaceRecord, len(registry.Items))
	copy(items, registry.Items)
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].LastOpenedAt != items[j].LastOpenedAt {
			return items[i].LastOpenedAt > items[j].LastOpenedAt
		}
		return items[i].AddedAt > items[j].AddedAt
	})
	return items
}
