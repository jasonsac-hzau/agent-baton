// Windows 下不弹控制台窗口
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::io::{BufRead, BufReader};
use std::process::{Child, Command, Stdio};
use std::sync::Mutex;
use std::time::{SystemTime, UNIX_EPOCH};

use tauri::{
    menu::{Menu, MenuItem},
    tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent},
    Manager, RunEvent,
};
use tauri_plugin_global_shortcut::{Code, GlobalShortcutExt, Modifiers, Shortcut, ShortcutState};

/// 端口 0 表示交给系统分配：每个实例用独立端口，避免「端口被占 + token 不匹配」
const AUTO_PORT: &str = "0";
/// sidecar 就绪时打印的机器可读行，格式由 `serve.ts` 保证
const READY_PREFIX: &str = "BATON_READY port=";

struct Sidecar(Mutex<Option<Child>>);

fn project_root() -> std::path::PathBuf {
    if let Ok(root) = std::env::var("BATON_ROOT") {
        return std::path::PathBuf::from(root);
    }
    // 开发态：CARGO_MANIFEST_DIR = <repo>/apps/desktop
    std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("..")
        .join("..")
}

fn make_token() -> String {
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    format!("{:x}{:x}", std::process::id(), nanos)
}

/// 拉起本地控制台；失败不阻塞窗口（前端会显示连接失败）
fn spawn_server(token: &str) -> Option<Child> {
    let root = project_root();
    let script = root.join("bin").join("baton.mjs");
    if !script.exists() {
        eprintln!("[baton] 未找到 sidecar: {}", script.display());
        return None;
    }
    Command::new("node")
        .arg(&script)
        .arg("serve")
        .arg("--port")
        .arg(AUTO_PORT)
        .current_dir(&root)
        .env("BATON_TOKEN", token)
        .env("BATON_ENABLE_DISPATCH", "0")
        .stdout(Stdio::piped())
        .spawn()
        .map_err(|error| eprintln!("[baton] sidecar 启动失败: {error}"))
        .ok()
}

/// 从 sidecar 的 stdout 里读实际端口，就绪后再导航。
/// 不能用「端口能连上」判断就绪——那个端口可能属于另一个实例，token 对不上就是 401。
fn navigate_when_ready(app: tauri::AppHandle, stdout: Option<std::process::ChildStdout>, token: String) {
    let Some(out) = stdout else {
        eprintln!("[baton] 无法读取 sidecar 输出，跳过自动导航");
        return;
    };
    std::thread::spawn(move || {
        for line in BufReader::new(out).lines().map_while(Result::ok) {
            let Some(raw) = line.trim().strip_prefix(READY_PREFIX) else {
                continue;
            };
            let Ok(port) = raw.parse::<u16>() else {
                eprintln!("[baton] 端口解析失败: {raw}");
                return;
            };
            if let Some(window) = app.get_webview_window("main") {
                let url = format!("http://127.0.0.1:{port}/?token={token}");
                match url.parse() {
                    Ok(parsed) => {
                        let _ = window.navigate(parsed);
                    }
                    Err(error) => eprintln!("[baton] 地址无效: {error}"),
                }
            }
            return;
        }
        eprintln!("[baton] sidecar 未就绪即退出，请检查 Node 是否可用");
    });
}

fn toggle_window(app: &tauri::AppHandle) {
    let Some(window) = app.get_webview_window("main") else {
        return;
    };
    match window.is_visible() {
        Ok(true) => {
            let _ = window.hide();
        }
        _ => {
            let _ = window.show();
            let _ = window.set_focus();
        }
    }
}

fn build_tray(app: &tauri::AppHandle) -> tauri::Result<()> {
    let show = MenuItem::with_id(app, "show", "显示窗口", true, None::<&str>)?;
    let hide = MenuItem::with_id(app, "hide", "隐藏窗口", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "quit", "退出 Baton", true, None::<&str>)?;
    let menu = Menu::with_items(app, &[&show, &hide, &quit])?;

    let mut builder = TrayIconBuilder::with_id("baton-tray")
        .menu(&menu)
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| match event.id.as_ref() {
            "show" => {
                if let Some(window) = app.get_webview_window("main") {
                    let _ = window.show();
                    let _ = window.set_focus();
                }
            }
            "hide" => {
                if let Some(window) = app.get_webview_window("main") {
                    let _ = window.hide();
                }
            }
            "quit" => app.exit(0),
            _ => {}
        })
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                toggle_window(tray.app_handle());
            }
        });

    if let Some(icon) = app.default_window_icon() {
        builder = builder.icon(icon.clone());
    }
    builder.build(app)?;
    Ok(())
}

fn register_shortcut(app: &tauri::AppHandle) -> tauri::Result<()> {
    // Ctrl+Shift+B：唤出/隐藏。快捷键可能被其它应用占用，失败只告警、不阻断启动
    let shortcut = Shortcut::new(Some(Modifiers::CONTROL | Modifiers::SHIFT), Code::KeyB);
    if let Err(error) = app.global_shortcut().register(shortcut) {
        eprintln!("[baton] 全局快捷键注册失败（可能被占用）: {error}");
    }
    Ok(())
}

fn main() {
    let token = make_token();
    let nav_token = token.clone();

    let app = tauri::Builder::default()
        .plugin(
            tauri_plugin_global_shortcut::Builder::new()
                .with_handler(|app, _shortcut, event| {
                    if event.state() == ShortcutState::Pressed {
                        toggle_window(app);
                    }
                })
                .build(),
        )
        .setup(move |app| {
            let handle = app.handle().clone();
            let mut child = spawn_server(&token);
            let stdout = child.as_mut().and_then(|process| process.stdout.take());
            app.manage(Sidecar(Mutex::new(child)));
            build_tray(&handle)?;
            register_shortcut(&handle)?;
            navigate_when_ready(handle, stdout, nav_token.clone());
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("Baton 桌面壳启动失败");

    app.run(|app, event| {
        if let RunEvent::ExitRequested { .. } | RunEvent::Exit = event {
            if let Some(state) = app.try_state::<Sidecar>() {
                if let Ok(mut guard) = state.0.lock() {
                    if let Some(child) = guard.as_mut() {
                        let _ = child.kill();
                    }
                }
            }
        }
    });
}
