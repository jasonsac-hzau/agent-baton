package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Record 是注册表里的一条。
type Record struct {
	Path         string   `json:"path"`
	Alias        string   `json:"alias"`
	AddedAt      string   `json:"addedAt"`
	LastOpenedAt string   `json:"lastOpenedAt"`
	ExtraDirs    []string `json:"extraDirs"`
}

// Registry 是 `~/.baton/workspaces.json` 的内容。
//
// 为什么放用户目录而不是工作区内：注册表要跨工作区存在（最近列表、当前选中），
// 而工作区自己的 `.baton/board.db` 只存该项目的数据——与 VS Code 的
// 「全局最近列表 + 目录内 .vscode」两级结构同构。
type Registry struct {
	Version    int      `json:"version"`
	ActivePath *string  `json:"activePath"`
	Items      []Record `json:"items"`
}

// RegistryPath 返回注册表路径。
func RegistryPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".baton", "workspaces.json")
}

// LoadRegistry 读注册表；损坏时按空处理，不阻断控制台启动。
func LoadRegistry() Registry {
	empty := Registry{Version: 1, ActivePath: nil, Items: []Record{}}
	raw, err := os.ReadFile(RegistryPath())
	if err != nil {
		return empty
	}
	var parsed Registry
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return empty
	}
	if parsed.Items == nil {
		parsed.Items = []Record{}
	}
	parsed.Version = 1
	return parsed
}

// SaveRegistry 写回注册表（目录不存在则创建）。
func SaveRegistry(registry Registry) error {
	path := RegistryPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if registry.Items == nil {
		registry.Items = []Record{}
	}
	registry.Version = 1
	body, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(body, '\n'), 0o644)
}

// FindRecord 按路径查记录（忽略大小写与符号链接差异）。
func FindRecord(registry Registry, path string) *Record {
	key := Key(path)
	for index := range registry.Items {
		if Key(registry.Items[index].Path) == key {
			return &registry.Items[index]
		}
	}
	return nil
}

func nowISO() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// Add 加入注册表并设为当前；已存在时只更新打开时间。
func Add(registry Registry, inputPath string, alias string) Registry {
	path := Normalize(inputPath)
	if existing := FindRecord(registry, path); existing != nil {
		items := make([]Record, len(registry.Items))
		copy(items, registry.Items)
		for index := range items {
			if Key(items[index].Path) == Key(existing.Path) {
				items[index].LastOpenedAt = nowISO()
			}
		}
		active := existing.Path
		return Registry{Version: 1, ActivePath: &active, Items: items}
	}

	name := alias
	if name == "" {
		name = Name(path)
	}
	stamp := nowISO()
	items := make([]Record, 0, len(registry.Items)+1)
	items = append(items, registry.Items...)
	items = append(items, Record{
		Path: path, Alias: name, AddedAt: stamp, LastOpenedAt: stamp, ExtraDirs: []string{},
	})
	active := path
	return Registry{Version: 1, ActivePath: &active, Items: items}
}

// Remove 只从注册表移除，不动磁盘；移除当前项时回退到列表第一个。
func Remove(registry Registry, path string) Registry {
	key := Key(path)
	items := make([]Record, 0, len(registry.Items))
	for _, item := range registry.Items {
		if Key(item.Path) != key {
			items = append(items, item)
		}
	}
	active := registry.ActivePath
	if active != nil && Key(*active) == key {
		if len(items) > 0 {
			first := items[0].Path
			active = &first
		} else {
			active = nil
		}
	}
	return Registry{Version: 1, ActivePath: active, Items: items}
}

// SetActive 切换当前工作区；未纳管时原样返回。
func SetActive(registry Registry, path string) Registry {
	record := FindRecord(registry, path)
	if record == nil {
		return registry
	}
	items := make([]Record, len(registry.Items))
	copy(items, registry.Items)
	for index := range items {
		if Key(items[index].Path) == Key(record.Path) {
			items[index].LastOpenedAt = nowISO()
		}
	}
	active := record.Path
	return Registry{Version: 1, ActivePath: &active, Items: items}
}

// ---------------------------------------------------------------------------
// 发现：把三个工具的会话产物扫成「目录 → 痕迹」表
// ---------------------------------------------------------------------------

const (
	cacheTTLMS    = 60_000
	maxWorkspaces = 200
)

// ToolTrace 是某工具在某目录的痕迹。
type ToolTrace struct {
	Tool         string `json:"tool"`
	Sessions     int    `json:"sessions"`
	LastActiveMS int64  `json:"lastActiveMs"`
}

// Discovered 是发现结果的一条。
type Discovered struct {
	Path         string      `json:"path"`
	Name         string      `json:"name"`
	Markers      Markers     `json:"markers"`
	Traces       []ToolTrace `json:"traces"`
	Sessions     int         `json:"sessions"`
	LastActiveMS int64       `json:"lastActiveMs"`
}

type hit struct {
	path         string
	tool         string
	lastActiveMS int64
}

var (
	discoverCache   []Discovered
	discoverCacheAt int64
)

// InvalidateDiscovery 清空发现缓存（纳管/切换后调用）。
func InvalidateDiscovery() {
	discoverCache = nil
	discoverCacheAt = 0
}

// Discover 返回发现结果；60 秒内复用缓存。
func Discover(force bool) []Discovered {
	if !force && discoverCache != nil && time.Now().UnixMilli()-discoverCacheAt < cacheTTLMS {
		return discoverCache
	}
	data := groupHits(collectHits())
	discoverCache = data
	discoverCacheAt = time.Now().UnixMilli()
	return data
}

// collectHits 由 server 层注入三个工具的探测结果，避免 workspace 反向依赖 adapters。
//
// 这里用注册式接线而不是直接 import adapters：adapters 已经依赖 domain，
// 若再让 workspace 依赖 adapters，三层会绕成环。
type HitSource func() []struct {
	Path         string
	Tool         string
	LastActiveMS int64
}

var sources []HitSource

// RegisterHitSource 注册一个发现来源（由 main/server 在启动时接线）。
func RegisterHitSource(source HitSource) { sources = append(sources, source) }

func collectHits() []hit {
	out := make([]hit, 0, 32)
	for _, source := range sources {
		for _, item := range source() {
			out = append(out, hit{path: item.Path, tool: item.Tool, lastActiveMS: item.LastActiveMS})
		}
	}
	return out
}

func groupHits(hits []hit) []Discovered {
	type group struct {
		path   string
		traces map[string]*ToolTrace
	}
	groups := map[string]*group{}
	order := make([]string, 0, len(hits))

	for _, item := range hits {
		key := Key(item.path)
		existing, seen := groups[key]
		if !seen {
			groups[key] = &group{
				path:   Normalize(item.path),
				traces: map[string]*ToolTrace{item.tool: {Tool: item.tool, Sessions: 1, LastActiveMS: item.lastActiveMS}},
			}
			order = append(order, key)
			continue
		}
		trace, has := existing.traces[item.tool]
		if !has {
			existing.traces[item.tool] = &ToolTrace{Tool: item.tool, Sessions: 1, LastActiveMS: item.lastActiveMS}
			continue
		}
		trace.Sessions++
		if item.lastActiveMS > trace.LastActiveMS {
			trace.LastActiveMS = item.lastActiveMS
		}
	}

	out := make([]Discovered, 0, len(groups))
	for _, key := range order {
		item := groups[key]
		traces := make([]ToolTrace, 0, len(item.traces))
		total := 0
		lastActive := int64(0)
		for _, trace := range item.traces {
			traces = append(traces, *trace)
			total += trace.Sessions
			if trace.LastActiveMS > lastActive {
				lastActive = trace.LastActiveMS
			}
		}
		sort.SliceStable(traces, func(i, j int) bool { return traces[i].LastActiveMS > traces[j].LastActiveMS })
		out = append(out, Discovered{
			Path:         item.path,
			Name:         Name(item.path),
			Markers:      ScanMarkers(item.path),
			Traces:       traces,
			Sessions:     total,
			LastActiveMS: lastActive,
		})
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].LastActiveMS > out[j].LastActiveMS })
	if len(out) > maxWorkspaces {
		out = out[:maxWorkspaces]
	}
	return out
}

// TrimTrailingSlash 供 UI 展示路径时清洗。
func TrimTrailingSlash(path string) string { return strings.TrimRight(path, "/") }
