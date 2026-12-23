package tools

import "baton/internal/agent/tool"

// RegisterAll 注册首版 10 个工具：list_files/search_files/search_content/read_file/
// edit_file/apply_patch/write_file/run_command/todo/ask_user。
func RegisterAll(reg *tool.Registry) error {
	if err := RegisterFiles(reg); err != nil {
		return err
	}
	if err := registerPatch(reg); err != nil {
		return err
	}
	if err := registerCommand(reg); err != nil {
		return err
	}
	return registerMisc(reg)
}
