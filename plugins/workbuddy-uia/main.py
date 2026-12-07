#!/usr/bin/env python
"""Baton WorkBuddy UIA 适配器。

协议见 docs/20-spec/ADAPTER-PROTOCOL.md：stdin 每行一个 JSON 请求，
stdout 每行一个 JSON 响应。只做「探测」与「写入」，不解析业务。
"""
import json
import sys
import time

import uiautomation as auto

PROTOCOL = 1
VERSION = "0.1.0"
TARGET_WINDOW = "WorkBuddy"

auto.SetGlobalSearchTimeout(3)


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


def find_window():
    root = auto.GetRootControl()
    for win in root.GetChildren():
        if win.ControlTypeName == "PaneControl" and TARGET_WINDOW in (win.Name or ""):
            return win
    return None


MIN_WIDTH = 400
MIN_HEIGHT = 40


def find_input(win):
    """页面有多个 EditControl（搜索框、设置项等），按面积取最大的那个，
    并排除尺寸为 0 的隐藏节点——它们是 WebView 内部的不可见 input。"""
    doc = next(
        (c for c in win.GetChildren() if c.ControlTypeName == "DocumentControl"), None
    )
    if doc is None:
        return None

    best = [None, 0]

    def walk(control, depth=0):
        if depth > 24:
            return
        try:
            kids = control.GetChildren()
        except Exception:
            return
        for child in kids:
            if child.ControlTypeName == "EditControl":
                try:
                    r = child.BoundingRectangle
                    area = r.width() * r.height()
                    if r.width() >= MIN_WIDTH and r.height() >= MIN_HEIGHT and area > best[1]:
                        best[0] = child
                        best[1] = area
                except Exception:
                    pass
            walk(child, depth + 1)

    walk(doc)
    return best[0]


def handle_probe(_params):
    win = find_window()
    if win is None:
        return ok(
            {
                "available": False,
                "protocol": PROTOCOL,
                "version": VERSION,
                "capabilities": {"write": False, "focus": False},
                "reason": "未找到 WorkBuddy 窗口",
            }
        )
    edit = find_input(win)
    available = edit is not None
    return ok(
        {
            "available": available,
            "protocol": PROTOCOL,
            "version": VERSION,
            "capabilities": {"write": available, "focus": True},
            "targetWindow": win.Name,
            "reason": None if available else "未找到对话输入框",
        }
    )


def submit_message(edit, value_pattern):
    """提交：优先点发送按钮，退化为 SendKeys 回车。返回是否成功清空。"""
    try:
        edit.SendKeys("{Enter}", waitTime=0.05)
    except Exception:
        pass
    for _ in range(12):
        time.sleep(0.15)
        try:
            if value_pattern.Value == "":
                return True
        except Exception:
            pass
    return False


def handle_write(params):
    text = params.get("text", "")
    submit = bool(params.get("submit", False))
    if not text:
        return err("ADAPTER_BAD_REQUEST", "text 不能为空")

    win = find_window()
    if win is None:
        return err("ADAPTER_UNAVAILABLE", "WorkBuddy 未运行")
    edit = find_input(win)
    if edit is None:
        return err("ADAPTER_TARGET_NOT_FOUND", "未找到对话输入框")

    try:
        vp = edit.GetValuePattern()
        vp.SetValue(text)
    except Exception as exc:
        return err("ADAPTER_WRITE_FAILED", "写入失败", {"reason": str(exc)})

    if not submit:
        return ok({"submitted": False, "chars": len(text)})

    if submit_message(edit, vp):
        return ok({"submitted": True, "chars": len(text)})
    return err("ADAPTER_WRITE_FAILED", "已写入但未能提交（输入框未清空）")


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
