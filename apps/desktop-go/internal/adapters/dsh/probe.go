package dsh

import (
	"os"
	"strings"
)

// ProbeCwd 从会话文件头部反查工作区路径。
//
// 整块解压只拿得到第一帧，所以按 magic 拆帧逐帧找 `"cwd"`，最多看 24 帧——
// 实测 cwd 出现在第一帧，上限是为了防止异常文件把整个头部解一遍。
func ProbeCwd(path string) string {
	const (
		headBytes = 160 * 1024
		maxFrames = 24
	)
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()

	buf := make([]byte, headBytes)
	read, err := file.Read(buf)
	if err != nil && read == 0 {
		return ""
	}
	head := buf[:read]

	offsets := make([]int, 0, 8)
	cursor := 0
	for {
		index := strings.Index(string(head[cursor:]), string(zstdMagic))
		if index < 0 {
			break
		}
		offsets = append(offsets, cursor+index)
		cursor = cursor + index + len(zstdMagic)
	}

	for index := 0; index < len(offsets) && index < maxFrames; index++ {
		from := offsets[index]
		to := len(head)
		if index+1 < len(offsets) {
			to = offsets[index+1]
		}
		text, decodeErr := decoder.DecodeAll(head[from:to], nil)
		if decodeErr != nil || len(text) == 0 {
			continue
		}
		if cwd := ExtractCwd(string(text)); cwd != "" {
			return cwd
		}
	}
	return ""
}

// ExtractCwd 从任意 JSON 文本里取第一个 `"cwd":"…"` 的值。
// 不做完整 JSON 解析：这段文本可能只是半条记录，正则更稳。
func ExtractCwd(text string) string {
	const marker = `"cwd"`
	index := strings.Index(text, marker)
	for index >= 0 {
		rest := text[index+len(marker):]
		colon := strings.Index(rest, ":")
		if colon >= 0 {
			value := strings.TrimSpace(rest[colon+1:])
			if strings.HasPrefix(value, `"`) {
				if end := strings.Index(value[1:], `"`); end >= 0 {
					return unescape(value[1 : 1+end])
				}
			}
		}
		next := strings.Index(text[index+len(marker):], marker)
		if next < 0 {
			break
		}
		index += len(marker) + next
	}
	return ""
}

// unescape 处理 JSON 字符串里的转义（Windows 路径的 `\\`）。
func unescape(raw string) string {
	decoded := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || i+1 >= len(raw) {
			decoded = append(decoded, raw[i])
			continue
		}
		i++
		switch raw[i] {
		case 'n':
			decoded = append(decoded, '\n')
		case 't':
			decoded = append(decoded, '\t')
		case 'r':
			decoded = append(decoded, '\r')
		default:
			decoded = append(decoded, raw[i])
		}
	}
	return string(decoded)
}
