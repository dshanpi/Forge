use std::sync::Mutex;

use serde::Serialize;
use tauri::{Manager, RunEvent, State};
use tauri_plugin_shell::{process::CommandChild, ShellExt};

struct AppState {
    token: String,
    child: Mutex<Option<CommandChild>>,
}

#[derive(Serialize)]
struct RuntimeConfig {
    api_url: &'static str,
    token: String,
    mode: &'static str,
}

#[tauri::command]
fn supervisor_runtime(state: State<'_, AppState>) -> RuntimeConfig {
    RuntimeConfig {
        api_url: "http://127.0.0.1:43127",
        token: state.token.clone(),
        mode: "desktop",
    }
}

fn main() {
    let token = uuid::Uuid::new_v4().simple().to_string();
    let runtime_token = token.clone();
    let app = tauri::Builder::default()
        .plugin(tauri_plugin_shell::init())
        .manage(AppState {
            token,
            child: Mutex::new(None),
        })
        .invoke_handler(tauri::generate_handler![supervisor_runtime])
        .setup(move |app| {
            let data_dir = std::env::var_os("SUPERVISOR_DATA_DIR")
                .map(std::path::PathBuf::from)
                .unwrap_or(app.path().app_data_dir()?.join("orchestrator"));
            std::fs::create_dir_all(&data_dir)?;
            let sidecar = app
                .shell()
                .sidecar("supervisor-orchestrator")?
                .env("LYNX_AI_DATA", data_dir)
                .env("LYNX_AI_TOKEN", &runtime_token)
                .env("LYNX_AI_LISTEN", "127.0.0.1:43127");
            let (mut events, child) = sidecar.spawn()?;
            app.state::<AppState>()
                .child
                .lock()
                .map_err(|_| "sidecar state lock poisoned")?
                .replace(child);
            tauri::async_runtime::spawn(async move {
                while events.recv().await.is_some() {}
            });
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("build Project Supervisor desktop application");

    app.run(|handle, event| {
        if matches!(event, RunEvent::Exit | RunEvent::ExitRequested { .. }) {
            if let Ok(mut guard) = handle.state::<AppState>().child.lock() {
                if let Some(child) = guard.take() {
                    let _ = child.kill();
                }
            }
        }
    });
}
