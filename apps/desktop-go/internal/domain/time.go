package domain

import "time"

// ISOFromMS 把毫秒时间戳格式化成 JS `toISOString()` 的同款字符串。
//
// 必须固定成毫秒精度 + Z：三个 adapter 与前端都按这个形态比较时间，
// 用 RFC3339Nano 会输出变长小数（.1Z / .123Z），排序与去重立刻出错。
func ISOFromMS(ms int64) string {
	if ms <= 0 {
		ms = time.Now().UnixMilli()
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}
