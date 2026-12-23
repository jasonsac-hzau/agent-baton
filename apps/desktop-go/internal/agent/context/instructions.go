package context

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

const (
	instructionFileMaxBytes  = 32 * 1024
	defaultInstructionTokens = 4000
	defaultPinTokens         = 500
	defaultSelectedTokens    = 1200
	defaultIndexTokens       = 400
	defaultSkillTokens       = 800
	defaultDynamicTokens     = 600
)

// InstructionResult 是 L1 工作区指令加载结果。
type InstructionResult struct {
	Text     string
	Files    []string
	Warnings []string
	Hash     string
}

// LoadInstructions 加载 AGENTS.md 层级（用户级 → 祖先目录 → 工作区）+ 工作区 override。
func LoadInstructions(workspace string, maxTokens int) InstructionResult {
	result := InstructionResult{}
	if maxTokens <= 0 {
		maxTokens = defaultInstructionTokens
	}
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return result
	}
	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		return result
	}
	absWorkspace = filepath.Clean(absWorkspace)

	type candidate struct {
		path  string
		label string
	}
	seen := map[string]bool{}
	var candidates []candidate
	add := func(path, label string) {
		path = filepath.Clean(path)
		key := strings.ToLower(path)
		if seen[key] {
			return
		}
		info, statErr := os.Stat(path)
		if statErr != nil || info.IsDir() {
			return
		}
		seen[key] = true
		candidates = append(candidates, candidate{path: path, label: label})
	}

	if home, homeErr := os.UserHomeDir(); homeErr == nil && home != "" {
		add(filepath.Join(home, ".baton", "AGENTS.md"), "user")
	}
	// 从根到工作区的祖先链，先收集再反转为「上层 → 下层」
	var ancestors []string
	for dir := absWorkspace; ; {
		ancestors = append(ancestors, dir)
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	for index := len(ancestors) - 1; index >= 0; index-- {
		dir := ancestors[index]
		label := "workspace"
		if dir != absWorkspace {
			label = "ancestor:" + filepath.Base(dir)
		}
		add(filepath.Join(dir, "AGENTS.md"), label)
	}

	var parts []string
	for _, item := range candidates {
		raw, readErr := os.ReadFile(item.path)
		if readErr != nil {
			result.Warnings = append(result.Warnings, "读取指令文件失败 "+item.path+": "+readErr.Error())
			continue
		}
		text := strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n"))
		if text == "" {
			continue
		}
		if len(text) > instructionFileMaxBytes {
			text = truncateUTF8Bytes(text, instructionFileMaxBytes)
			result.Warnings = append(result.Warnings, "指令文件超过 32KiB，已截断: "+item.path)
		}
		result.Files = append(result.Files, item.path)
		parts = append(parts, text)
	}
	if len(parts) == 0 {
		return result
	}
	merged := strings.Join(parts, "\n\n")
	overridePath := filepath.Join(absWorkspace, ".baton", "AGENTS.override.md")
	if raw, readErr := os.ReadFile(overridePath); readErr == nil {
		overrideText := strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n"))
		if overrideText != "" {
			if len(overrideText) > instructionFileMaxBytes {
				overrideText = truncateUTF8Bytes(overrideText, instructionFileMaxBytes)
				result.Warnings = append(result.Warnings, "AGENTS.override.md 超过 32KiB，已截断: "+overridePath)
			}
			merged = applyInstructionOverride(merged, overrideText)
			result.Files = append(result.Files, overridePath)
		}
	}
	merged = strings.TrimSpace(merged)
	if EstimateText(merged) > maxTokens {
		merged, _ = truncateToTokens(merged, maxTokens)
		result.Warnings = append(result.Warnings, "工作区指令超过 token 预算，已截断")
	}
	sum := sha256.Sum256([]byte(merged))
	result.Hash = hex.EncodeToString(sum[:8])
	result.Text = merged
	return result
}

func truncateUTF8Bytes(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && (text[cut]&0xC0) == 0x80 {
		cut--
	}
	return text[:cut] + "\n…[truncated]"
}

// applyInstructionOverride 按 Markdown 二级标题覆盖同名段落；override 中新增的标题追加到末尾。
func applyInstructionOverride(base, override string) string {
	baseParts := splitSections(base)
	overrideParts := splitSections(override)
	if len(overrideParts) == 0 {
		return base
	}
	overrideByHeading := map[string]int{}
	for index, part := range overrideParts {
		if part.heading != "" {
			overrideByHeading[part.heading] = index
		}
	}
	used := map[int]bool{}
	out := make([]string, 0, len(baseParts)+len(overrideParts))
	for _, part := range baseParts {
		if index, ok := overrideByHeading[part.heading]; ok && part.heading != "" {
			out = append(out, overrideParts[index].text)
			used[index] = true
		} else {
			out = append(out, part.text)
		}
	}
	for index, part := range overrideParts {
		if used[index] {
			continue
		}
		// 无标题的 override 前导内容也追加（覆盖语义：放在末尾，优先级最高）
		if strings.TrimSpace(part.text) != "" || part.heading != "" {
			out = append(out, strings.TrimSpace(part.text))
		}
		_ = index
	}
	return strings.Join(out, "\n\n")
}

type mdSection struct {
	heading string // 包含 "## " 的完整标题行（trim 后）
	text    string
}

func splitSections(text string) []mdSection {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var sections []mdSection
	current := mdSection{}
	flush := func() {
		content := strings.TrimSpace(current.text)
		if content == "" && current.heading == "" {
			return
		}
		if current.heading != "" {
			sections = append(sections, mdSection{heading: current.heading, text: current.heading + "\n" + content})
		} else {
			sections = append(sections, mdSection{text: content})
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") && !strings.HasPrefix(trimmed, "###") {
			flush()
			current = mdSection{heading: trimmed}
			continue
		}
		if current.text != "" {
			current.text += "\n" + line
		} else {
			current.text = line
		}
	}
	flush()
	return sections
}

// truncateToTokens 返回不超过 maxTokens 的最长前缀，并附加截断标记。
func truncateToTokens(text string, maxTokens int) (string, bool) {
	if maxTokens <= 0 {
		return "", len(text) > 0
	}
	if EstimateText(text) <= maxTokens {
		return text, false
	}
	runes := []rune(text)
	marker := "\n…[truncated]"
	limit := maxTokens
	if limit > 8 {
		limit -= EstimateText(marker)
	}
	low, high := 0, len(runes)
	for low < high {
		mid := (low + high + 1) / 2
		if EstimateText(string(runes[:mid])) <= limit {
			low = mid
		} else {
			high = mid - 1
		}
	}
	if low == 0 {
		return marker, true
	}
	return strings.TrimRight(string(runes[:low]), "\n") + marker, true
}

// TruncateToTokens 导出给压缩等模块复用：返回不超过 maxTokens 的最长前缀（附截断标记）。
func TruncateToTokens(text string, maxTokens int) (string, bool) {
	return truncateToTokens(text, maxTokens)
}
