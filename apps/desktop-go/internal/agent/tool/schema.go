package tool

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

// ParseArgs 解析模型给出的 JSON 参数（空串视为空对象）。
func ParseArgs(raw string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}, nil
	}
	var parsed any
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	if err := decoder.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("arguments 不是合法 JSON: %w", err)
	}
	// 拒绝尾随多余内容
	if decoder.More() {
		return nil, fmt.Errorf("arguments 包含多余内容")
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("arguments 必须是 JSON 对象")
	}
	return obj, nil
}

// ValidateArgs 校验参数是否符合 JSON Schema 子集；返回可读的问题列表（空表示通过）。
func ValidateArgs(schema map[string]any, args map[string]any) []string {
	if schema == nil {
		return nil
	}
	if args == nil {
		args = map[string]any{}
	}
	var issues []string
	validateObject("", schema, args, &issues)
	sort.Strings(issues)
	return issues
}

func validateObject(path string, schema map[string]any, value map[string]any, issues *[]string) {
	props, _ := schema["properties"].(map[string]any)
	required := stringSlice(schema["required"])
	for _, key := range required {
		if _, exists := value[key]; !exists {
			*issues = append(*issues, prefixPath(path, key)+" 为必填项")
		}
	}
	if additional, exists := schema["additionalProperties"].(bool); exists && !additional {
		allowed := map[string]bool{}
		for key := range props {
			allowed[key] = true
		}
		keys := make([]string, 0, len(value))
		for key := range value {
			if !allowed[key] {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			*issues = append(*issues, prefixPath(path, key)+" 不是允许的参数")
		}
	}
	for key, propAny := range props {
		prop, ok := propAny.(map[string]any)
		if !ok {
			continue
		}
		val, exists := value[key]
		if !exists {
			continue
		}
		validateValue(prefixPath(path, key), prop, val, issues)
	}
}

func prefixPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func validateValue(path string, schema map[string]any, value any, issues *[]string) {
	if value == nil {
		*issues = append(*issues, path+" 不能为 null")
		return
	}
	expected, _ := schema["type"].(string)
	switch expected {
	case "string":
		text, ok := value.(string)
		if !ok {
			*issues = append(*issues, path+" 必须是字符串")
			return
		}
		if enum := stringSlice(schema["enum"]); len(enum) > 0 {
			valid := false
			for _, item := range enum {
				if item == text {
					valid = true
					break
				}
			}
			if !valid {
				*issues = append(*issues, fmt.Sprintf("%s 必须是 %s 之一", path, strings.Join(enum, "/")))
			}
		}
		if maxLen, ok := numberValue(schema["maxLength"]); ok && float64(len([]rune(text))) > maxLen {
			*issues = append(*issues, fmt.Sprintf("%s 长度不能超过 %d", path, int(maxLen)))
		}
	case "integer":
		num, ok := numberValue(value)
		if !ok || num != math.Trunc(num) {
			*issues = append(*issues, path+" 必须是整数")
			return
		}
		checkNumberRange(path, schema, num, issues)
	case "number":
		num, ok := numberValue(value)
		if !ok {
			*issues = append(*issues, path+" 必须是数字")
			return
		}
		checkNumberRange(path, schema, num, issues)
	case "boolean":
		if _, ok := value.(bool); !ok {
			*issues = append(*issues, path+" 必须是布尔值")
		}
	case "array":
		list, ok := value.([]any)
		if !ok {
			// 兼容测试中直接构造的 []string / []map[string]any
			switch typed := value.(type) {
			case []string:
				list = make([]any, 0, len(typed))
				for _, item := range typed {
					list = append(list, item)
				}
			case []map[string]any:
				list = make([]any, 0, len(typed))
				for _, item := range typed {
					list = append(list, item)
				}
			default:
				*issues = append(*issues, path+" 必须是数组")
				return
			}
		}
		if maxItems, ok := numberValue(schema["maxItems"]); ok && float64(len(list)) > maxItems {
			*issues = append(*issues, fmt.Sprintf("%s 最多 %d 项", path, int(maxItems)))
		}
		if items, ok := schema["items"].(map[string]any); ok {
			for index, item := range list {
				validateValue(fmt.Sprintf("%s[%d]", path, index), items, item, issues)
			}
		}
	case "object":
		obj, ok := value.(map[string]any)
		if !ok {
			*issues = append(*issues, path+" 必须是对象")
			return
		}
		validateObject(path, schema, obj, issues)
	case "":
		// 未声明类型：只检查 enum
		if enum := stringSlice(schema["enum"]); len(enum) > 0 {
			text, ok := value.(string)
			if !ok || !containsString(enum, text) {
				*issues = append(*issues, fmt.Sprintf("%s 必须是 %s 之一", path, strings.Join(enum, "/")))
			}
		}
	}
}

func checkNumberRange(path string, schema map[string]any, num float64, issues *[]string) {
	if min, ok := numberValue(schema["minimum"]); ok && num < min {
		*issues = append(*issues, fmt.Sprintf("%s 不能小于 %v", path, min))
	}
	if max, ok := numberValue(schema["maximum"]); ok && num > max {
		*issues = append(*issues, fmt.Sprintf("%s 不能大于 %v", path, max))
	}
}

func numberValue(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		parsed, err := v.Float64()
		return parsed, err == nil
	}
	return 0, false
}

func stringSlice(value any) []string {
	switch v := value.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

// ArgString 读取字符串参数（缺失返回空）。
func ArgString(args map[string]any, key string) (string, bool) {
	value, exists := args[key]
	if !exists {
		return "", false
	}
	text, ok := value.(string)
	return text, ok
}

// ArgInt 读取整数参数（JSON number 或 int）。
func ArgInt(args map[string]any, key string) (int, bool) {
	value, exists := args[key]
	if !exists {
		return 0, false
	}
	num, ok := numberValue(value)
	if !ok {
		return 0, false
	}
	return int(num), true
}

// ArgBool 读取布尔参数。
func ArgBool(args map[string]any, key string) (bool, bool) {
	value, exists := args[key]
	if !exists {
		return false, false
	}
	flag, ok := value.(bool)
	return flag, ok
}
