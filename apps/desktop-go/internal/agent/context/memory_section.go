package context

import (
	stdctx "context"
	"strings"

	"baton/internal/agent/memory"
	"baton/internal/agent/provider"
)

type memorySectionResult struct {
	Text       string
	Selected   []string
	PinCount   int
	IndexCount int
}

func normalizeMemoryText(text string) string {
	lower := strings.ToLower(strings.ReplaceAll(text, "\r\n", "\n"))
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case '。', '，', ',', '.', '！', '!', '？', '?', '；', ';', '：', ':', '、', '\'', '"', '“', '”', '‘', '’', '（', '）', '(', ')':
			return ' '
		}
		return r
	}, lower)
	fields := strings.Fields(cleaned)
	return strings.Join(fields, " ")
}

func isDuplicateMemory(entry memory.Entry, corpus string) bool {
	normBody := normalizeMemoryText(entry.Body)
	if len([]rune(normBody)) >= 12 && strings.Contains(corpus, normBody) {
		return true
	}
	normDesc := normalizeMemoryText(entry.Description)
	if len([]rune(normDesc)) >= 16 && strings.Contains(corpus, normDesc) {
		return true
	}
	return false
}

func recentConversation(history History) (string, []string) {
	messages := history.Messages
	if len(messages) == 0 {
		return "", nil
	}
	recent := make([]string, 0, 4)
	var query string
	// 跳过开头的 compacted-summary，取最近消息
	for index := len(messages) - 1; index >= 0 && len(recent) < 3; index-- {
		msg := messages[index]
		if msg.Role == provider.RoleTool {
			continue
		}
		content := strings.TrimSpace(msg.Content)
		if content == "" {
			continue
		}
		if len([]rune(content)) > 500 {
			content = string([]rune(content)[:500]) + "…"
		}
		recent = append([]string{content}, recent...)
		if query == "" && msg.Role == provider.RoleUser {
			query = content
		}
	}
	return query, recent
}

func (a *Assembler) buildMemorySection(ctx stdctx.Context, in BuildInput, history History, query string, recent []string, corpus string) (memorySectionResult, []string) {
	result := memorySectionResult{}
	entries, warnings := memory.Load(in.Workspace)
	normalizedCorpus := normalizeMemoryText(CoreSystemPrompt + "\n" + corpus + "\n" + strings.Join(recent, "\n"))
	if query != "" {
		normalizedCorpus += "\n" + normalizeMemoryText(query)
	}

	pinned := make([]memory.Entry, 0, 4)
	rest := make([]memory.Entry, 0, len(entries))
	for _, entry := range entries {
		if isDuplicateMemory(entry, normalizedCorpus) {
			warnings = append(warnings, "记忆与工作区指令/当前对话重复，已跳过: "+entry.ID)
			continue
		}
		if entry.Pinned {
			pinned = append(pinned, entry)
		} else {
			rest = append(rest, entry)
		}
	}

	blocks := make([]string, 0, 4)
	if len(pinned) > 0 {
		lines := make([]string, 0, len(pinned))
		for _, entry := range pinned {
			body := strings.TrimSpace(entry.Body)
			if body == "" {
				body = entry.Description
			}
			lines = append(lines, "- "+entry.Name+": "+body)
		}
		text := strings.Join(lines, "\n")
		truncated := false
		if EstimateText(text) > a.pinBudget() {
			text, truncated = truncateToTokens(text, a.pinBudget())
		}
		if truncated {
			warnings = append(warnings, "记忆 pin 超过 token 预算，已截断")
		}
		result.PinCount = len(pinned)
		blocks = append(blocks, "<memory-pinned>\n"+text+"\n</memory-pinned>")
	}

	if len(rest) > 0 {
		indexLines := make([]string, 0, len(rest))
		for _, entry := range rest {
			line := "- " + entry.ID
			if entry.Description != "" {
				line += ": " + entry.Description
			}
			indexLines = append(indexLines, line)
		}
		indexText := strings.Join(indexLines, "\n")
		indexTruncated := false
		if EstimateText(indexText) > a.indexBudget() {
			indexText, indexTruncated = truncateToTokens(indexText, a.indexBudget())
		}
		if indexTruncated {
			warnings = append(warnings, "记忆索引超过 token 预算，已截断（可用 memory_recall 检索）")
		}
		result.IndexCount = len(rest)
		blocks = append(blocks, "<memory-index>\n"+indexText+"\n</memory-index>")

		// 只有候选数超过阈值时才调用 selector；允许返回 0 条。
		threshold := a.selectorThreshold()
		if len(rest) > threshold && a.MemorySelector != nil {
			candidates := make([]memory.Candidate, 0, len(rest))
			for _, entry := range rest {
				candidates = append(candidates, memory.Candidate{
					ID: entry.ID, Name: entry.Name, Description: entry.Description, Type: entry.Type, UpdatedAt: entry.UpdatedAt,
				})
			}
			ids, err := a.MemorySelector.Select(ctx, memory.SelectRequest{
				Workspace: in.Workspace, Query: query, Recent: recent, Candidates: candidates, MaxSelect: 5,
			})
			if err != nil {
				warnings = append(warnings, "记忆 selector 失败，仅注入索引: "+err.Error())
			} else if len(ids) > 0 {
				byID := map[string]memory.Entry{}
				for _, entry := range rest {
					byID[strings.ToLower(entry.ID)] = entry
				}
				seen := map[string]bool{}
				selectedLines := make([]string, 0, len(ids))
				for _, id := range ids {
					entry, ok := byID[strings.ToLower(strings.TrimSpace(id))]
					if !ok || seen[strings.ToLower(entry.ID)] {
						continue
					}
					seen[strings.ToLower(entry.ID)] = true
					body := strings.TrimSpace(entry.Body)
					if body == "" {
						body = entry.Description
					}
					selectedLines = append(selectedLines, "- ["+entry.ID+"] "+entry.Name+": "+body)
					result.Selected = append(result.Selected, entry.ID)
					if len(result.Selected) >= 5 {
						break
					}
				}
				if len(selectedLines) > 0 {
					text := strings.Join(selectedLines, "\n")
					truncated := false
					if EstimateText(text) > a.selectedBudget() {
						text, truncated = truncateToTokens(text, a.selectedBudget())
					}
					if truncated {
						warnings = append(warnings, "选中记忆正文超过 token 预算，已截断")
					}
					blocks = append(blocks, "<memory-selected>\n"+text+"\n</memory-selected>")
				}
			}
		}
	}

	if len(blocks) == 0 {
		return result, warnings
	}
	result.Text = "# 记忆\n以下为长期偏好/事实；与工作区指令冲突时以工作区指令为准。\n" + strings.Join(blocks, "\n")
	return result, warnings
}

func (a *Assembler) pinBudget() int {
	if a.PinTokenBudget > 0 {
		return a.PinTokenBudget
	}
	return defaultPinTokens
}

func (a *Assembler) selectedBudget() int {
	if a.SelectedTokenBudget > 0 {
		return a.SelectedTokenBudget
	}
	return defaultSelectedTokens
}

func (a *Assembler) indexBudget() int {
	if a.IndexTokenBudget > 0 {
		return a.IndexTokenBudget
	}
	return defaultIndexTokens
}

func (a *Assembler) selectorThreshold() int {
	if a.SelectorThreshold > 0 {
		return a.SelectorThreshold
	}
	return 12
}

func (a *Assembler) instructionBudget() int {
	if a.InstructionTokenBudget > 0 {
		return a.InstructionTokenBudget
	}
	return defaultInstructionTokens
}

func (a *Assembler) skillBudget() int {
	if a.SkillTokenBudget > 0 {
		return a.SkillTokenBudget
	}
	return defaultSkillTokens
}

func (a *Assembler) dynamicBudget() int {
	if a.DynamicTokenBudget > 0 {
		return a.DynamicTokenBudget
	}
	return defaultDynamicTokens
}
