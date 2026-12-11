// Windows 下不弹控制台窗口
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Mutex;

use tauri::{
    menu::{Menu, MenuItem},
    tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent},
    Manager, RunEvent,
};
use tauri_plugin_global_shortcut::{Code, GlobalShortcutExt, Modifiers, Shortcut, ShortcutState};

/// 桌面壳固定端口。必须与 tauri.conf.json 里窗口 url 的端口一致：
/// 窗口由配置直接加载控制台，不依赖运行时 navigate/eval（后者在本机不可靠）。
const DESKTOP_PORT: &str = "7788";
/// 固定 token。配合固定端口让窗口地址可以写死在配置里；服务只监听 127.0.0.1
/// 并校验 Host，局域网不可达，因此这里的确定性换取可接受的本地风险。
const DESKTOP_TOKEN: &str = "baton-desktop-local";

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

/// GUI 进程的 PATH 往往不含 node 目录，直接 `Command::new("node")` 会静默失败。
/// 先探常见安装位置，找不到再交回 PATH 兜底。
fn node_path() -> String {
    let candidates = [
        r"C:\Program Files\nodejs\node.exe",
        r"C:\Program Files (x86)\nodejs\node.exe",
    ];
    for path in candidates {
        if std::path::Path::new(path).exists() {
            return path.to_string();
        }
    }
    if let Ok(local) = std::env::var("LOCALAPPDATA") {
        let nvm = format!("{local}\\Programs\\nodejs\\node.exe");
        if std::path::Path::new(&nvm).exists() {
            return nvm;
        }
    }
    "node".to_string()
}

/// 拉起本地控制台；失败不阻塞窗口（前端会显示连接失败）。
/// stdout 必须丢弃：piped 但没人读时，管道写满会反过来阻塞 sidecar。
fn spawn_server(token: &str) -> Option<Child> {
    let root = project_root();
    let script = root.join("bin").join("baton.mjs");
    log_line(&format!(
        "root={} script={} exists={}",
        root.display(),
        script.display(),
        script.exists()
    ));
    if !script.exists() {
        log_line("sidecar 不存在，跳过启动");
        return None;
    }
    let node = node_path();
    log_line(&format!("node={}", node));
    Command::new(&node)
        .arg(&script)
        .arg("serve")
        .arg("--port")
        .arg(DESKTOP_PORT)
        .current_dir(&root)
        .env("BATON_TOKEN", token)
        .env("BATON_ENABLE_DISPATCH", "0")
        // 壳被强杀时 sidecar 会变孤儿，serve 侧据此自行退出
        .env("BATON_PARENT_PID", std::process::id().to_string())
        .stdout(Stdio::null())
        .spawn()
        .map_err(|error| log_line(&format!("sidecar 启动失败: {error}")))
        .map(|child| {
            log_line(&format!("sidecar 已启动 pid={}", child.id()));
            child
        })
        .ok()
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
            // 隐藏期间可能被最小化过，先还原再显示，否则只剩任务栏按钮
            let _ = window.unminimize();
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
                    let _ = window.unminimize();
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
                log_line("托盘「退出 Baton」：置退出意图并结束进程");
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
    let token = DESKTOP_TOKEN.to_string();

    // 先起服务再建窗口：GUI 初始化失败也不该拖累数据服务，且日志能立刻落盘
    let child = spawn_server(&token);

    let app = tauri::Builder::default()
        // 关窗不退出：拦下 CloseRequested 改为隐藏，托盘图标与 sidecar 都保留
        .on_window_event(|window, event| {
            if let tauri::WindowEvent::CloseRequested { api, .. } = event {
                // 托盘「退出」已置位时放行真正的关闭，避免「先隐藏再退出」的闪烁
                let quitting = window
                    .app_handle()
                    .try_state::<Shell>()
                    .map(|state| state.quitting.load(Ordering::SeqCst))
                    .unwrap_or(false);
                if quitting {
                    return;
                }
                api.prevent_close();
                log_line("窗口关闭被拦截，隐藏到托盘；托盘右键「退出 Baton」才结束进程");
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

    // 不依赖 Tauri 的 setup 回调，build 之后 AppHandle 已可用，直接初始化即可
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
                    // take 走所有权 + wait 回收句柄：只 kill 不 wait 在 Windows 上可能留僵尸
                    if let Some(mut child) = guard.take() {
                        let _ = child.kill();
                        let _ = child.wait();
                        log_line("sidecar 已回收，壳退出");
                    }
                }
            }
        }
        _ => {}
    });
}
