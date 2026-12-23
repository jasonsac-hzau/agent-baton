// Package tools 实现 Harness 首版内置工具（文件/搜索/编辑/命令/todo/ask_user）。
package tools

import (
	"baton/internal/agent/tool"
)

// ---- JSON schema 构造辅助 ----

func objectSchema(props map[string]any, required ...string) map[string]any {
	schema := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func stringProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func enumProp(desc string, values ...string) map[string]any {
	list := make([]any, 0, len(values))
	for _, value := range values {
		list = append(list, value)
	}
	return map[string]any{"type": "string", "description": desc, "enum": list}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func intRangeProp(desc string, min, max int) map[string]any {
	return map[string]any{"type": "integer", "description": desc, "minimum": min, "maximum": max}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func arrayProp(desc string, items map[string]any) map[string]any {
	return map[string]any{"type": "array", "description": desc, "items": items}
}

func errResult(code, message, hint string) tool.Result {
	return tool.Result{OK: false, Error: &tool.Error{Code: code, Message: message, Hint: hint}}
}
