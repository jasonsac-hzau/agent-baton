package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"baton/internal/agent/provider"
)

// DreamUpdate 是模型 dream 提议合并/更新的记忆。
type DreamUpdate struct {
	ID          string `json:"id"`
	Scope       string `json:"scope,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Body        string `json:"body,omitempty"`
	Type        string `json:"type,omitempty"`
}

// DreamProposal 是模型 dream 的维护提案（只能归档/更新非 pinned 记忆）。
type DreamProposal struct {
	ArchiveIDs []string      `json:"archiveIds,omitempty"`
	Updates    []DreamUpdate `json:"updates,omitempty"`
}

// DreamProposer 是可选的模型整理器。
type DreamProposer interface {
	Propose(ctx context.Context, entries []Entry) (DreamProposal, error)
}

// DreamOptions 是 dream 选项。
type DreamOptions struct {
	MaxEntries      int
	Proposer        DreamProposer
	ProposalTimeout time.Duration
	Now             time.Time
}

// DreamReport 是一次 dream 的结果摘要。
type DreamReport struct {
	Before       int      `json:"before"`
	After        int      `json:"after"`
	ArchivedIDs  []string `json:"archivedIds,omitempty"`
	UpdatedIDs   []string `json:"updatedIds,omitempty"`
	MergedIDs    []string `json:"mergedIds,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	ModelUsed    bool     `json:"modelUsed"`
	IndexRebuilt bool     `json:"indexRebuilt"`
}

type workingDir struct {
	spec    dirSpec
	entries []Entry
	exists  bool
}

var dreamMu sync.Mutex

func addUnique(list *[]string, value string) {
	for _, item := range *list {
		if item == value {
			return
		}
	}
	*list = append(*list, value)
}

func parseMemoryTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// Dream 执行确定性的记忆整理（可叠加模型提案）：去重/合并包含/过期归档/数量上限/重建索引。
// pinned 记忆永不自动归档或改写；与 pinned 重复的非 pinned 条目会被归档。
func Dream(workspace string, opts DreamOptions) (DreamReport, error) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	return dreamCore(workspace, now, opts)
}

func dreamCore(workspace string, now time.Time, opts DreamOptions) (DreamReport, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	report := DreamReport{}
	maxEntries := opts.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultMaxEntries
	}
	states := make([]*workingDir, 0, 2)
	for _, spec := range memoryDirSpecs(workspace) {
		info, err := os.Stat(spec.dir)
		exists := err == nil && info.IsDir()
		entries, warnings := loadRawDir(spec.dir, spec.scope, true)
		report.Warnings = append(report.Warnings, warnings...)
		states = append(states, &workingDir{spec: spec, entries: entries, exists: exists})
	}

	pinnedNorms := make([]string, 0, 8)
	for _, st := range states {
		for _, entry := range st.entries {
			if entry.Status == "active" && entry.Pinned {
				if norm := normalizeMemoryContent(entry.Body); norm != "" {
					pinnedNorms = append(pinnedNorms, norm)
				}
			}
		}
	}
	for _, st := range states {
		for index := range st.entries {
			if st.entries[index].Status == "active" {
				report.Before++
			}
		}
	}

	dirty := map[string]bool{} // scope|id
	markDirty := func(st *workingDir, entry Entry) {
		dirty[st.spec.scope+"|"+entry.ID] = true
	}
	archive := func(st *workingDir, index int, merged bool) {
		entry := &st.entries[index]
		if entry.Pinned || entry.Status != "active" {
			return
		}
		entry.Status = "archived"
		entry.UpdatedAt = now.UTC().Format(time.RFC3339)
		markDirty(st, *entry)
		addUnique(&report.ArchivedIDs, st.spec.scope+":"+entry.ID)
		if merged {
			addUnique(&report.MergedIDs, st.spec.scope+":"+entry.ID)
		}
	}

	// 逐目录：过期归档 → 去重/包含合并（保留最长的同类型非 pinned / 所有 pinned）→ 数量上限
	for _, st := range states {
		// 1) 过期条目
		for index := range st.entries {
			entry := &st.entries[index]
			if entry.Status != "active" || entry.Pinned || strings.TrimSpace(entry.ExpiresAt) == "" {
				continue
			}
			if expires, ok := parseMemoryTime(entry.ExpiresAt); ok && expires.Before(now) {
				archive(st, index, false)
			}
		}
		// 2) 去重/包含
		type candidate struct {
			index int
			norm  string
			len   int
		}
		candidates := make([]candidate, 0, len(st.entries))
		for index := range st.entries {
			entry := &st.entries[index]
			if entry.Status != "active" || entry.Pinned {
				continue
			}
			norm := normalizeMemoryContent(entry.Body)
			candidates = append(candidates, candidate{index: index, norm: norm, len: len([]rune(norm))})
		}
		sort.SliceStable(candidates, func(i, j int) bool {
			if candidates[i].len != candidates[j].len {
				return candidates[i].len > candidates[j].len
			}
			ei, ej := st.entries[candidates[i].index], st.entries[candidates[j].index]
			if ei.UpdatedAt != ej.UpdatedAt {
				return ei.UpdatedAt > ej.UpdatedAt
			}
			return ei.ID < ej.ID
		})
		kept := make([]Entry, 0, len(candidates))
		for _, cand := range candidates {
			entry := &st.entries[cand.index]
			if entry.Status != "active" {
				continue
			}
			norm := cand.norm
			if norm == "" {
				continue
			}
			covered := false
			for _, pinnedNorm := range pinnedNorms {
				if pinnedNorm == norm || (len([]rune(norm)) >= 8 && strings.Contains(pinnedNorm, norm)) {
					covered = true
					break
				}
			}
			if !covered {
				for _, previous := range kept {
					prevNorm := normalizeMemoryContent(previous.Body)
					if prevNorm == "" {
						continue
					}
					if prevNorm == norm {
						covered = true
						break
					}
					if len([]rune(norm)) >= 8 && previous.Type == entry.Type && strings.Contains(prevNorm, norm) {
						covered = true
						break
					}
				}
			}
			if covered {
				archive(st, cand.index, true)
				continue
			}
			kept = append(kept, *entry)
		}

		// 3) 数量上限：超出时归档低优先级（非 pinned；reference/project 优先于 user/feedback；更旧优先）
		activeIndexes := make([]int, 0, len(st.entries))
		for index := range st.entries {
			if st.entries[index].Status == "active" {
				activeIndexes = append(activeIndexes, index)
			}
		}
		if len(activeIndexes) > maxEntries {
			type ranked struct {
				index int
				rank  int
				at    time.Time
			}
			archiveCandidates := make([]ranked, 0, len(activeIndexes))
			for _, index := range activeIndexes {
				entry := st.entries[index]
				if entry.Pinned {
					continue
				}
				rank := 1
				switch entry.Type {
				case "reference":
					rank = 0
				case "project":
					rank = 1
				case "feedback":
					rank = 2
				case "user":
					rank = 3
				}
				at, _ := parseMemoryTime(entry.UpdatedAt)
				archiveCandidates = append(archiveCandidates, ranked{index: index, rank: rank, at: at})
			}
			sort.SliceStable(archiveCandidates, func(i, j int) bool {
				if archiveCandidates[i].rank != archiveCandidates[j].rank {
					return archiveCandidates[i].rank < archiveCandidates[j].rank
				}
				return archiveCandidates[i].at.Before(archiveCandidates[j].at)
			})
			excess := len(activeIndexes) - maxEntries
			for _, item := range archiveCandidates {
				if excess <= 0 {
					break
				}
				archive(st, item.index, false)
				excess--
			}
		}
	}

	// 4) 跨作用域重复：workspace 记忆优先于 user 记忆（归档 user 的非 pinned 重复）
	var workspaceActive []Entry
	for _, st := range states {
		if st.spec.scope != "workspace" {
			continue
		}
		for _, entry := range st.entries {
			if entry.Status == "active" {
				workspaceActive = append(workspaceActive, entry)
			}
		}
	}
	if len(workspaceActive) > 0 {
		for _, st := range states {
			if st.spec.scope != "user" {
				continue
			}
			for index := range st.entries {
				entry := &st.entries[index]
				if entry.Status != "active" || entry.Pinned {
					continue
				}
				norm := normalizeMemoryContent(entry.Body)
				if norm == "" {
					continue
				}
				for _, wsEntry := range workspaceActive {
					wsNorm := normalizeMemoryContent(wsEntry.Body)
					if wsNorm == "" {
						continue
					}
					if wsNorm == norm || (len([]rune(norm)) >= 8 && strings.Contains(wsNorm, norm)) {
						archive(st, index, true)
						break
					}
				}
			}
		}
	}

	// 5) 可选模型整理（只改非 pinned 的 active 条目）
	if opts.Proposer != nil {
		activeForModel := make([]Entry, 0, 16)
		for _, st := range states {
			for _, entry := range st.entries {
				if entry.Status == "active" && !entry.Pinned {
					activeForModel = append(activeForModel, entry)
				}
			}
		}
		if len(activeForModel) >= 2 {
			timeout := opts.ProposalTimeout
			if timeout <= 0 {
				timeout = 25 * time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			proposal, err := opts.Proposer.Propose(ctx, activeForModel)
			cancel()
			if err != nil {
				report.Warnings = append(report.Warnings, "模型 dream 失败，仅执行确定性整理: "+err.Error())
			} else {
				report.ModelUsed = true
				findEntries := func(id, scope string) []*Entry {
					found := make([]*Entry, 0, 1)
					for _, st := range states {
						if scope != "" && st.spec.scope != normalizeScope(scope, workspace) {
							continue
						}
						for index := range st.entries {
							if st.entries[index].Status == "active" && !st.entries[index].Pinned && st.entries[index].ID == id {
								found = append(found, &st.entries[index])
							}
						}
					}
					return found
				}
				// 查找所属 workingDir 以标记 dirty
				for _, id := range proposal.ArchiveIDs {
					id = strings.ToLower(strings.TrimSpace(id))
					if id == "" {
						continue
					}
					matches := findEntries(id, "")
					if len(matches) != 1 {
						if len(matches) > 1 {
							report.Warnings = append(report.Warnings, "模型 dream 归档建议歧义，已忽略: "+id)
						}
						continue
					}
					target := matches[0]
					target.Status = "archived"
					target.UpdatedAt = now.UTC().Format(time.RFC3339)
					for _, st := range states {
						if st.spec.scope == target.Scope {
							markDirty(st, *target)
							break
						}
					}
					addUnique(&report.ArchivedIDs, target.Scope+":"+target.ID)
					addUnique(&report.MergedIDs, target.Scope+":"+target.ID)
				}
				for _, update := range proposal.Updates {
					id := strings.ToLower(strings.TrimSpace(update.ID))
					matches := findEntries(id, update.Scope)
					if len(matches) != 1 {
						if len(matches) > 1 {
							report.Warnings = append(report.Warnings, "模型 dream 更新建议歧义，已忽略: "+id)
						}
						continue
					}
					target := matches[0]
					body := strings.TrimSpace(update.Body)
					if body != "" {
						if len([]rune(body)) < 4 || len([]rune(body)) > maxEntryBodyRunes || ContainsSecret(body) {
							report.Warnings = append(report.Warnings, "模型 dream 更新内容无效，已忽略: "+id)
							continue
						}
						target.Body = body
					}
					if name := strings.TrimSpace(update.Name); name != "" {
						target.Name = truncateRunes(name, 80)
					}
					if description := strings.TrimSpace(update.Description); description != "" {
						target.Description = truncateRunes(description, 200)
					}
					if typ := strings.ToLower(strings.TrimSpace(update.Type)); typ == "user" || typ == "feedback" || typ == "project" || typ == "reference" {
						target.Type = typ
					}
					target.UpdatedAt = now.UTC().Format(time.RFC3339)
					target.Source = "dream"
					for _, st := range states {
						if st.spec.scope == target.Scope {
							markDirty(st, *target)
							break
						}
					}
					addUnique(&report.UpdatedIDs, target.Scope+":"+target.ID)
				}
			}
		}
	}

	// 写回变更文件并重建索引
	for _, st := range states {
		changed := false
		for index := range st.entries {
			entry := st.entries[index]
			if !dirty[st.spec.scope+"|"+entry.ID] {
				continue
			}
			changed = true
			if err := writeEntryToDir(st.spec.dir, &entry); err != nil {
				report.Warnings = append(report.Warnings, "写入记忆失败: "+err.Error())
			}
			st.entries[index] = entry
		}
		if st.exists || changed {
			if err := rebuildIndex(st.spec.dir, st.spec.scope); err != nil {
				report.Warnings = append(report.Warnings, "重建记忆索引失败: "+err.Error())
			} else {
				report.IndexRebuilt = true
			}
		}
	}
	for _, st := range states {
		for _, entry := range st.entries {
			if entry.Status == "active" {
				report.After++
			}
		}
	}
	return report, nil
}

// ---------------------------------------------------------------------------
// 自动周期 dream（按间隔 + 互斥）
// ---------------------------------------------------------------------------

type dreamState struct {
	LastDreamAt map[string]string `json:"lastDreamAt"`
}

func dreamStatePath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".baton", "memory", ".dream-state.json")
}

func loadDreamState(path string) dreamState {
	state := dreamState{LastDreamAt: map[string]string{}}
	if path == "" {
		return state
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return state
	}
	if json.Unmarshal(raw, &state) != nil || state.LastDreamAt == nil {
		return dreamState{LastDreamAt: map[string]string{}}
	}
	return state
}

func saveDreamState(path string, state dreamState) error {
	if path == "" {
		return nil
	}
	body, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteMemory(path, append(body, '\n'))
}

// MaybeDream 在距离上次整理超过 interval 时执行一次自动 dream；正在整理或未到间隔返回 ran=false。
func MaybeDream(workspace string, now time.Time, interval time.Duration, opts DreamOptions) (DreamReport, bool) {
	if interval <= 0 {
		return DreamReport{}, false
	}
	if now.IsZero() {
		now = time.Now()
	}
	if !dreamMu.TryLock() {
		return DreamReport{}, false
	}
	defer dreamMu.Unlock()
	key := strings.ToLower(strings.TrimSpace(workspace))
	if key == "" {
		key = "_global"
	}
	statePath := dreamStatePath()
	state := loadDreamState(statePath)
	if raw, ok := state.LastDreamAt[key]; ok {
		if last, err := time.Parse(time.RFC3339, raw); err == nil && now.Sub(last) < interval && now.Sub(last) > -24*time.Hour {
			return DreamReport{}, false
		}
	}
	report, err := dreamCore(workspace, now, opts)
	if err != nil {
		report.Warnings = append(report.Warnings, "自动 dream 失败: "+err.Error())
		return report, false
	}
	state.LastDreamAt[key] = now.UTC().Format(time.RFC3339)
	storeMu.Lock()
	_ = saveDreamState(statePath, state)
	storeMu.Unlock()
	return report, true
}

// ---------------------------------------------------------------------------
// 可选 LLM dream 提案器
// ---------------------------------------------------------------------------

// LLMDreamProposer 让模型对非 pinned 记忆做合并/矛盾整理提案（不能改 pinned）。
type LLMDreamProposer struct {
	Provider   provider.Provider
	ProviderID string
	Model      string
	Timeout    time.Duration
}

const dreamSystemPrompt = `你负责整理长期记忆列表：合并重复/近义条目、把矛盾或过时的旧条目列入归档，并给出更新后的合并内容。
只输出 JSON，不要解释：
{"archiveIds":["id1"],"updates":[{"id":"id","scope":"user|workspace","name":"标题","description":"描述","body":"整理后的完整内容","type":"user|feedback|project|reference"}]}
规则：
- 只能处理输入中的条目；不要编造新事实；保留原意和关键细节。
- 不要归档或改写任何用户偏好、硬约束类（user/feedback）条目，除非是明确的重复项之一；优先归档重复/过时/被合并的条目。
- 没有需要整理的输出 {"archiveIds":[],"updates":[]}。`

// Propose 实现 DreamProposer。
func (p *LLMDreamProposer) Propose(ctx context.Context, entries []Entry) (DreamProposal, error) {
	if p == nil || p.Provider == nil {
		return DreamProposal{}, errors.New("llm dream proposer provider is not configured")
	}
	if p.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.Timeout)
		defer cancel()
	}
	type payloadEntry struct {
		ID          string `json:"id"`
		Scope       string `json:"scope"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Type        string `json:"type"`
		UpdatedAt   string `json:"updatedAt"`
		Body        string `json:"body"`
	}
	limited := make([]payloadEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Pinned || len(limited) >= 60 {
			continue
		}
		body := entry.Body
		if len([]rune(body)) > 500 {
			body = string([]rune(body)[:500]) + "…"
		}
		limited = append(limited, payloadEntry{
			ID: entry.ID, Scope: entry.Scope, Name: entry.Name, Description: entry.Description,
			Type: entry.Type, UpdatedAt: entry.UpdatedAt, Body: body,
		})
	}
	raw, _ := json.Marshal(limited)
	resp, err := p.Provider.Stream(ctx, provider.Request{
		Provider: p.ProviderID, Model: p.Model, System: dreamSystemPrompt,
		Messages:        []provider.Message{{Role: provider.RoleUser, Content: "待整理记忆：\n" + string(raw)}},
		MaxOutputTokens: 1200,
	}, nil)
	if err != nil {
		return DreamProposal{}, err
	}
	content := strings.TrimSpace(resp.Content)
	if left := strings.Index(content, "{"); left >= 0 {
		if right := strings.LastIndex(content, "}"); right > left {
			content = content[left : right+1]
		}
	}
	var proposal DreamProposal
	if err := json.Unmarshal([]byte(content), &proposal); err != nil {
		return DreamProposal{}, fmt.Errorf("解析模型 dream 提案失败: %w", err)
	}
	return proposal, nil
}
