#!/usr/bin/env python
"""Baton WorkBuddy UIA 适配器。

协议见 docs/20-spec/ADAPTER-PROTOCOL.md：stdin 每行一个 JSON 请求，
stdout 每行一个 JSON 响应。只做「探测」与「写入」，不解析业务。
"""
import ctypes
import ctypes.wintypes as wt
import json
import sys
import time

import uiautomation as auto

PROTOCOL = 1
VERSION = "0.2.0"
APP_EXE = "WorkBuddy-app.exe"
WINDOW_HINT = "WorkBuddy"

# 内嵌在 WorkBuddy 里的 Baton 控制台预览本身也是 DocumentControl，
# 它的输入框会被误当成交互框，必须按文档名排除。
EXCLUDED_DOC_NAMES = ("Baton 控制台",)

MIN_WIDTH = 400
MIN_HEIGHT = 40
MAX_DEPTH = 24
FIND_RETRIES = 3
RETRY_INTERVAL = 0.35

auto.SetGlobalSearchTimeout(3)

PROCESS_QUERY_LIMITED_INFORMATION = 0x1000


def emit(obj):
    sys.stdout.write(json.dumps(obj, ensure_ascii=False) + "\n")
    sys.stdout.flush()


def ok(result):
    return {"ok": True, "result": result}


def err(code, message, detail=None):
    e = {"code": code, "message": message}
    if detail is not None:
        e["detail"] = detail
    return {"ok": False, "error": e}


def exe_name(pid):
    """按进程号取可执行文件名。用于区分同名窗口（浏览器标题里也可能含 WorkBuddy）。"""
    kernel32 = ctypes.windll.kernel32
    handle = kernel32.OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, False, pid)
    if not handle:
        return ""
    try:
        buffer = ctypes.create_unicode_buffer(260)
        size = wt.DWORD(260)
        if kernel32.QueryFullProcessImageNameW(handle, 0, buffer, ctypes.byref(size)):
            return buffer.value.rsplit("\\", 1)[-1]
        return ""
    finally:
        kernel32.CloseHandle(handle)


def candidate_windows():
    """按进程名优先、窗口名兜底，返回所有可能的 WorkBuddy 主窗口。"""
    root = auto.GetRootControl()
    by_exe, by_name = [], []
    for win in root.GetChildren():
        if not (win.Name or ""):
            continue
        name = win.Name
        if exe_name(win.ProcessId).lower() == APP_EXE.lower():
            by_exe.append(win)
        elif WINDOW_HINT in name and win.ClassName == "Chrome_WidgetWin_1":
            # 浏览器标签页标题里也可能出现 WorkBuddy，排除掉浏览器进程
            if exe_name(win.ProcessId).lower().endswith(".exe") and "chrome" not in exe_name(win.ProcessId).lower() and "msedge" not in exe_name(win.ProcessId).lower():
                by_name.append(win)
    return by_exe if by_exe else by_name


def collect_composer(win):
    """遍历窗口内所有编辑控件，跳过被排除文档下的节点，取面积最大的可见输入框。

    返回 (edit, detail)；找不到时 edit 为 None，detail 带诊断信息。
    """
    window_rect = win.BoundingRectangle
    candidates = []
    stats = {"documents": [], "edits": 0, "excluded": 0}

    def walk(control, depth=0, doc_name=""):
        if depth > MAX_DEPTH:
            return
        try:
            children = control.GetChildren()
        except Exception:
            return
        for child in children:
            kind = child.ControlTypeName
            current_doc = child.Name if kind == "DocumentControl" else doc_name
            if kind == "DocumentControl":
                stats["documents"].append(current_doc)
            if kind == "EditControl":
                stats["edits"] += 1
                try:
                    rect = child.BoundingRectangle
                except Exception:
                    continue
                excluded = any(
                    current_doc.startswith(name) for name in EXCLUDED_DOC_NAMES
                )
                if excluded:
                    stats["excluded"] += 1
                    continue
                if rect.width() < MIN_WIDTH or rect.height() < MIN_HEIGHT:
                    continue
                if child.IsOffscreen:
                    continue
                candidates.append((rect.width() * rect.height(), child, rect))
            walk(child, depth + 1, current_doc)

    walk(win)
    if not candidates:
        return None, stats
    candidates.sort(key=lambda item: item[0], reverse=True)
    return candidates[0][1], stats


def resolve_target():
    """带重试地定位窗口与输入框。Chromium 的无障碍树是懒构建的，首次可能为空。"""
    detail = {"windows": 0, "documents": [], "edits": 0, "excluded": 0}
    for attempt in range(FIND_RETRIES):
        windows = candidate_windows()
        detail["windows"] = len(windows)
        for win in windows:
            edit, stats = collect_composer(win)
            detail["documents"] = stats["documents"]
            detail["edits"] = stats["edits"]
            detail["excluded"] = stats["excluded"]
            if edit is not None:
                return win, edit, detail
        if attempt < FIND_RETRIES - 1:
            time.sleep(RETRY_INTERVAL)
    return None, None, detail


def foreground_is(win):
    try:
        fg = auto.GetForegroundControl()
        return fg.ProcessId == win.ProcessId
    except Exception:
        return False


def activate(win):
    """把 WorkBuddy 拉到前台。SendKeys 是全局的，前台不是它就会敲到别的窗口。"""
    try:
        win.SetActive()
    except Exception:
        pass
    for _ in range(10):
        if foreground_is(win):
            return True
        time.sleep(0.1)
    try:
        win.SetFocus()
    except Exception:
        pass
    time.sleep(0.15)
    return foreground_is(win)


def wait_cleared(value_pattern, text, timeout=2.0):
    """提交成功的判据：输入框不再是刚才写入的内容。空输入框可能返回占位文案，故按不等比较。"""
    deadline = time.time() + timeout
    while time.time() < deadline:
        time.sleep(0.12)
        try:
            if value_pattern.Value != text:
                return True
        except Exception:
            return True
    return False


def submit_message(win, edit, value_pattern, text):
    if not activate(win):
        return False, "无法将 WorkBuddy 切到前台，已取消提交以免按键落到其它窗口"
    try:
        edit.SetFocus()
    except Exception:
        pass
    try:
        edit.SendKeys("{Enter}", waitTime=0.05)
    except Exception:
        pass
    if wait_cleared(value_pattern, text):
        return True, None
    # 退化为点击输入框中心再回车（部分焦点不可编程的控件只能这样）
    try:
        edit.Click()
        time.sleep(0.1)
        edit.SendKeys("{Enter}", waitTime=0.05)
    except Exception:
        pass
    if wait_cleared(value_pattern, text):
        return True, None
    return False, "已写入但未能提交（输入框未清空）"


def handle_probe(_params):
    win, edit, detail = resolve_target()
    if win is None:
        return ok(
            {
                "available": False,
                "protocol": PROTOCOL,
                "version": VERSION,
                "capabilities": {"write": False, "focus": False},
                "reason": "未找到 WorkBuddy 窗口",
                "detail": detail,
            }
        )
    if edit is None:
        return ok(
            {
                "available": False,
                "protocol": PROTOCOL,
                "version": VERSION,
                "capabilities": {"write": False, "focus": True},
                "targetWindow": win.Name,
                "reason": "未找到对话输入框",
                "detail": detail,
            }
        )
    rect = edit.BoundingRectangle
    return ok(
        {
            "available": True,
            "protocol": PROTOCOL,
            "version": VERSION,
            "capabilities": {"write": True, "focus": True},
            "targetWindow": win.Name,
            "composer": {
                "left": rect.left,
                "top": rect.top,
                "width": rect.width(),
                "height": rect.height(),
            },
            "detail": detail,
        }
    )


def handle_write(params):
    text = params.get("text", "")
    submit = bool(params.get("submit", False))
    if not text:
        return err("ADAPTER_BAD_REQUEST", "text 不能为空")

    win, edit, detail = resolve_target()
    if win is None:
        return err("ADAPTER_UNAVAILABLE", "WorkBuddy 未运行", detail)
    if edit is None:
        return err("ADAPTER_TARGET_NOT_FOUND", "未找到对话输入框", detail)

    try:
        value_pattern = edit.GetValuePattern()
        value_pattern.SetValue(text)
    except Exception as exc:
        return err("ADAPTER_WRITE_FAILED", "写入失败", {"reason": str(exc)})

    if not submit:
        return ok({"submitted": False, "chars": len(text)})

    submitted, reason = submit_message(win, edit, value_pattern, text)
    if submitted:
        return ok({"submitted": True, "chars": len(text)})
    return err("ADAPTER_WRITE_FAILED", reason or "提交失败")


def main():
    handlers = {"probe": handle_probe, "write": handle_write}
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
        except Exception:
            emit({"id": "", "ok": False,
                  "error": {"code": "ADAPTER_BAD_REQUEST", "message": "JSON 解析失败"}})
            continue

        rid = req.get("id", "")
        method = req.get("method", "")
        params = req.get("params") or {}

        if method == "shutdown":
            emit({"id": rid, "ok": True, "result": {}})
            break

        handler = handlers.get(method)
        if handler is None:
            resp = err("ADAPTER_BAD_REQUEST", "未知方法 %s" % method)
        else:
            try:
                resp = handler(params)
            except Exception as exc:  # 单次调用异常不得终止进程
                resp = err("ADAPTER_WRITE_FAILED", "适配器内部异常", {"reason": str(exc)})

        resp["id"] = rid
        emit(resp)


if __name__ == "__main__":
    main()
