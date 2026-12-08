// Windows 下不弹控制台窗口
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::io::{BufRead, BufReader};
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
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

/// 壳没有控制台，问题只能落盘；路径固定，便于用户回报时直接取用
fn log_line(message: &str) {
    use std::io::Write;
    eprintln!("[baton] {message}");
    let path = std::env::temp_dir().join("baton-shell.log");
    if let Ok(mut file) = std::fs::OpenOptions::new().create(true).append(true).open(path) {
        let _ = writeln!(file, "{message}");
    }
}

/// 托盘常驻需要两件事：关窗只隐藏、退出要走显式路径（托盘菜单「退出」）
struct Shell {
    sidecar: Mutex<Option<Child>>,
    /// 托盘「退出」置为 true，否则 ExitRequested 会被拦下，进程不退出
    quitting: AtomicBool,
}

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
    log_line(&format!("root={} script={} exists={}", root.display(), script.display(), script.exists()));
    if !script.exists() {
        log_line("sidecar 不存在，跳过启动");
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
        // 壳被强杀时 sidecar 会变孤儿，serve 侧据此自行退出
        .env("BATON_PARENT_PID", std::process::id().to_string())
        .stdout(Stdio::piped())
        .spawn()
        .map_err(|error| log_line(&format!("sidecar 启动失败: {error}")))
        .map(|child| {
            log_line(&format!("sidecar 已启动 pid={}", child.id()));
            child
        })
        .ok()
}

/// 从 sidecar 的 stdout 里读实际端口，就绪后再导航。
/// 不能用「端口能连上」判断就绪——那个端口可能属于另一个实例，token 对不上就是 401。
fn navigate_when_ready(app: tauri::AppHandle, stdout: Option<std::process::ChildStdout>, token: String) {
    let Some(out) = stdout else {
        log_line("无法读取 sidecar 输出，跳过自动导航");
        return;
    };
    std::thread::spawn(move || {
        for line in BufReader::new(out).lines().map_while(Result::ok) {
            let Some(raw) = line.trim().strip_prefix(READY_PREFIX) else {
                continue;
            };
            let Ok(port) = raw.parse::<u16>() else {
                log_line(&format!("端口解析失败: {raw}"));
                return;
            };
            log_line(&format!("sidecar 就绪，端口 {port}"));
            if let Some(window) = app.get_webview_window("main") {
                let url = format!("http://127.0.0.1:{port}/?token={token}");
                match url.parse() {
                    Ok(parsed) => {
                        let _ = window.navigate(parsed);
                    }
                    Err(error) => log_line(&format!("地址无效: {error}")),
                }
            }
            return;
        }
        log_line("sidecar 未就绪即退出，请检查 Node 是否可用");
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
            "quit" => {
                if let Some(state) = app.try_state::<Shell>() {
                    state.quitting.store(true, Ordering::SeqCst);
                }
                app.exit(0);
            }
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
        log_line(&format!("全局快捷键注册失败（可能被占用）: {error}"));
    }
    Ok(())
}

fn main() {
    log_line("shell 进程启动");
    let token = make_token();
    let nav_token = token.clone();

    // 先起服务再建窗口：GUI 初始化失败也不该拖累数据服务，且日志能立刻落盘
    let mut child = spawn_server(&token);
    let stdout = child.as_mut().and_then(|process| process.stdout.take());

    let app = tauri::Builder::default()
        // 关窗不退出：拦下 CloseRequested 改为隐藏，托盘图标与 sidecar 都保留
        .on_window_event(|window, event| {
            if let tauri::WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .plugin(
            tauri_plugin_global_shortcut::Builder::new()
                .with_handler(|app, _shortcut, event| {
                    if event.state() == ShortcutState::Pressed {
                        toggle_window(app);
                    }
                })
                .build(),
        )
        .build(tauri::generate_context!())
        .expect("Baton 桌面壳启动失败");

    log_line("build 完成");

    // 不依赖 Tauri 的 setup 回调：实测它在本机未被调用，托盘与导航因此全部失效。
    // build 之后 AppHandle 已可用，直接初始化即可。
    let handle = app.handle().clone();
    app.manage(Shell {
        sidecar: Mutex::new(child),
        quitting: AtomicBool::new(false),
    });
    match build_tray(&handle) {
        Ok(()) => log_line("托盘已创建"),
        Err(error) => log_line(&format!("托盘创建失败: {error}")),
    }
    if let Err(error) = register_shortcut(&handle) {
        log_line(&format!("快捷键注册失败: {error}"));
    }
    navigate_when_ready(handle, stdout, nav_token);

    log_line("进入事件循环");
    app.run(|app, event| match event {
        // 没有显式退出意图时一律拦下：否则关掉最后一个窗口进程就结束了，托盘跟着消失
        RunEvent::ExitRequested { api, .. } => {
            let quitting = app
                .try_state::<Shell>()
                .map(|state| state.quitting.load(Ordering::SeqCst))
                .unwrap_or(false);
            if !quitting {
                api.prevent_exit();
            }
        }
        // 真正退出时才回收 sidecar，避免留下孤儿 node 进程
        RunEvent::Exit => {
            if let Some(state) = app.try_state::<Shell>() {
                if let Ok(mut guard) = state.sidecar.lock() {
                    if let Some(child) = guard.as_mut() {
                        let _ = child.kill();
                    }
                }
            }
        }
        _ => {}
    });
}
