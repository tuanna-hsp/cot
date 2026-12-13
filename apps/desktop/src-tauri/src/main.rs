//! The Cot desktop app: a window on the web UI of a Cot server.
//!
//! The UI comes from the server, so the app treats it like a web site. It can
//! show notifications and move the window, nothing else, and other sites open
//! in the browser.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod address;

use serde::{Deserialize, Serialize};
use std::{fs, path::PathBuf, sync::Mutex, time::Duration};
use tauri::{
    ipc::CapabilityBuilder,
    menu::{Menu, MenuItem, Submenu},
    utils::config::BackgroundThrottlingPolicy,
    webview::NewWindowResponse,
    AppHandle, Manager, RunEvent, State, Url, WebviewUrl, WebviewWindow, WebviewWindowBuilder, WindowEvent,
};
use tauri_plugin_notification::NotificationExt;
use tauri_plugin_opener::OpenerExt;
use ureq::ResponseExt;

/// The saved servers, the last used one first.
#[derive(Clone, Default, Serialize, Deserialize)]
struct Servers {
    servers: Vec<String>,
}

#[derive(Default)]
struct Current(Mutex<Option<Url>>);

fn file(app: &AppHandle) -> Result<PathBuf, String> {
    let dir = app.path().app_config_dir().map_err(|e| e.to_string())?;
    fs::create_dir_all(&dir).map_err(|e| e.to_string())?;
    Ok(dir.join("servers.json"))
}

fn load(app: &AppHandle) -> Servers {
    file(app).ok().and_then(|f| fs::read(f).ok()).and_then(|b| serde_json::from_slice(&b).ok()).unwrap_or_default()
}

fn save(app: &AppHandle, s: &Servers) -> Result<(), String> {
    let b = serde_json::to_vec_pretty(s).map_err(|e| e.to_string())?;
    fs::write(file(app)?, b).map_err(|e| format!("The server could not be saved: {e}"))
}

#[tauri::command]
fn servers(app: AppHandle) -> Servers {
    load(&app)
}

#[tauri::command]
fn forget(app: AppHandle, server: String) -> Result<Servers, String> {
    let mut s = load(&app);
    s.servers.retain(|x| *x != server);
    save(&app, &s)?;
    Ok(s)
}

/// Checks that a Cot server answers at the address, and returns the address it
/// settles on: in a tailnet, http://cot goes on to https://cot.<tailnet>.ts.net.
fn check(server: &Url) -> Result<Url, String> {
    let agent: ureq::Agent = ureq::Agent::config_builder().timeout_global(Some(Duration::from_secs(8))).max_redirects(2).build().into();
    let url = server.join("ui-config.json").map_err(|e| e.to_string())?;
    let name = server.as_str().trim_end_matches('/');
    let (body, at) = agent
        .get(url.as_str())
        .call()
        .and_then(|mut r| Ok((r.body_mut().read_to_string()?, r.get_uri().to_string())))
        .map_err(|e| match e {
            ureq::Error::StatusCode(421) => format!("Cot runs at {name} but does not know that name. Add it with cotd --web-host."),
            ureq::Error::StatusCode(_) => format!("{name} answers, but it is not a Cot server."),
            e => format!("No answer from {name} ({e}). Check that Cot runs there, and that Tailscale is connected if you use it."),
        })?;
    match serde_json::from_str::<serde_json::Value>(&body) {
        Ok(v) if v.get("dev").is_some() => address::parse(&at),
        _ => Err(format!("{name} answers, but it is not a Cot server.")),
    }
}

#[tauri::command(async)]
fn connect(app: AppHandle, window: WebviewWindow, current: State<'_, Current>, server: String) -> Result<(), String> {
    let url = address::parse(&server)?;
    let url = check(&url)?;
    let mut s = load(&app);
    s.servers.retain(|x| x != url.as_str());
    s.servers.insert(0, url.to_string());
    save(&app, &s)?;
    // Only this server's pages, and only these commands.
    let origin = url.origin().ascii_serialization();
    let mut cap = CapabilityBuilder::new(format!("server-{origin}")).local(false).remote(format!("{origin}/*")).window("main").permission("allow-notify");
    for p in DRAG {
        cap = cap.permission(*p);
    }
    app.add_capability(cap).map_err(|e| e.to_string())?;
    *current.0.lock().unwrap() = Some(url.clone());
    window.navigate(url).map_err(|e| e.to_string())
}

/// What `data-tauri-drag-region` needs: with the title bar hidden, the page's
/// header is where the window is moved and zoomed from.
const DRAG: &[&str] = &["core:window:allow-start-dragging", "core:window:allow-internal-toggle-maximize"];

/// On a Mac the page runs under the title bar, and the UI puts its header
/// beside the window buttons. The UI reads the attribute; old servers ignore it.
#[cfg(target_os = "macos")]
const TITLE_BAR: &str = r#"(function mark() {
  // The script can run before <html> exists.
  if (document.documentElement) document.documentElement.dataset.titlebar = "overlay";
  else new MutationObserver((_, o) => { o.disconnect(); mark(); }).observe(document, { childList: true });
})();"#;
#[cfg(not(target_os = "macos"))]
const TITLE_BAR: &str = "";

#[tauri::command]
fn notify(app: AppHandle, title: String, body: String) -> Result<(), String> {
    let cut = |s: String| s.chars().take(300).collect::<String>();
    app.notification().builder().title(cut(title)).body(cut(body)).show().map_err(|e| e.to_string())
}

/// The app's own page. `#choose` keeps it from connecting by itself.
fn own_page(hash: &str) -> Url {
    let base = if cfg!(any(windows, target_os = "android")) { "http://tauri.localhost/" } else { "tauri://localhost/" };
    Url::parse(&format!("{base}{hash}")).expect("valid URL")
}

fn is_own_page(url: &Url) -> bool {
    let own = own_page("");
    url.scheme() == own.scheme() && url.host() == own.host()
}

fn open_outside(app: &AppHandle, url: &Url) {
    if matches!(url.scheme(), "http" | "https" | "mailto") {
        if let Err(e) = app.opener().open_url(url.as_str(), None::<&str>) {
            eprintln!("open {url}: {e}");
        }
    }
}

fn open_window(app: &AppHandle) -> tauri::Result<()> {
    let (nav, new) = (app.clone(), app.clone());
    let builder = WebviewWindowBuilder::new(app, "main", WebviewUrl::App("index.html".into()));
    #[cfg(target_os = "macos")]
    let builder = builder
        .title_bar_style(tauri::TitleBarStyle::Overlay)
        .hidden_title(true)
        .traffic_light_position(tauri::LogicalPosition::new(LIGHTS.0, LIGHTS.1));
    builder
        .title("Cot")
        .inner_size(1280.0, 840.0)
        .min_inner_size(380.0, 480.0)
        .initialization_script(include_str!("notification.js"))
        .initialization_script(TITLE_BAR)
        // Keep following the sessions while the window is hidden.
        .background_throttling(BackgroundThrottlingPolicy::Disabled)
        .on_navigation(move |url| {
            let current = nav.state::<Current>().0.lock().unwrap().clone();
            if is_own_page(url) || url.scheme() == "about" || current.is_some_and(|c| c.origin() == url.origin()) {
                return true;
            }
            open_outside(&nav, url);
            false
        })
        .on_new_window(move |url, _| {
            open_outside(&new, &url);
            NewWindowResponse::Deny
        })
        .on_document_title_changed(|window, title| {
            // The UI starts its title with the number of sessions that need you.
            let count = title.strip_prefix('(').and_then(|t| t.split_once(')')).and_then(|(n, _)| n.parse::<i64>().ok());
            let _ = window.set_badge_count(count);
            let _ = window.set_title(&title);
            #[cfg(target_os = "macos")]
            place_lights(window.as_ref().window());
        })
        .build()?;
    Ok(())
}

/// Where the window buttons go: centred on the UI's 52px header row, inside
/// its floating sidebar and beside its sidebar and search buttons.
#[cfg(target_os = "macos")]
const LIGHTS: (f64, f64) = (20.0, 19.0);

/// Puts the window buttons back where `LIGHTS` says. AppKit moves them back to
/// its default place when the window resizes, gains or loses focus, or changes
/// its title or theme, and the web view keeps tao from noticing every time.
#[cfg(target_os = "macos")]
fn place_lights(window: tauri::Window) {
    use objc2_app_kit::{NSView, NSWindow, NSWindowButton};
    let Ok(ptr) = window.ns_window() else { return };
    let ptr = ptr as usize;
    // Queued, so that it runs after AppKit has laid out the title bar.
    let _ = window.run_on_main_thread(move || unsafe {
        let w: &NSWindow = &*(ptr as *const NSWindow);
        let buttons = [NSWindowButton::CloseButton, NSWindowButton::MiniaturizeButton, NSWindowButton::ZoomButton]
            .map(|b| w.standardWindowButton(b));
        let [Some(close), Some(mini), Some(zoom)] = buttons else { return };
        let Some(bar) = close.superview().and_then(|v| v.superview()) else { return };
        let (x, y) = LIGHTS;
        let height = NSView::frame(&close).size.height + y;
        let mut frame = NSView::frame(&bar);
        frame.size.height = height;
        frame.origin.y = w.frame().size.height - height;
        bar.setFrame(frame);
        let gap = NSView::frame(&mini).origin.x - NSView::frame(&close).origin.x;
        for (i, b) in [close, mini, zoom].iter().enumerate() {
            // The bar is just tall enough, so `y` from the top is 0 from the bottom.
            b.setFrameOrigin(objc2_foundation::NSPoint::new(x + i as f64 * gap, 0.0));
        }
    });
}

fn show(app: &AppHandle) {
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.show();
        let _ = w.unminimize();
        let _ = w.set_focus();
    }
}

fn menu(app: &AppHandle) -> tauri::Result<Menu<tauri::Wry>> {
    let menu = Menu::default(app)?;
    menu.insert(
        &Submenu::with_items(app, "Server", true, &[
            &MenuItem::with_id(app, "new", "New Session", true, Some("CmdOrCtrl+N"))?,
            &MenuItem::with_id(app, "palette", "Command Palette…", true, Some("CmdOrCtrl+K"))?,
            &MenuItem::with_id(app, "settings", "Settings…", true, Some("CmdOrCtrl+,"))?,
            &MenuItem::with_id(app, "reload", "Reload", true, Some("CmdOrCtrl+R"))?,
            &MenuItem::with_id(app, "choose", "Change Server…", true, Some("CmdOrCtrl+Shift+O"))?,
        ])?,
        1,
    )?;
    Ok(menu)
}

fn on_menu(app: &AppHandle, id: &str) {
    let Some(w) = app.get_webview_window("main") else { return };
    let current = app.state::<Current>().0.lock().unwrap().clone();
    let _ = match (id, current) {
        ("new", Some(url)) => w.navigate(url),
        // The menu takes these keys before the page sees them: hand them on.
        // The page only listens; it still cannot call the app.
        ("palette" | "settings", Some(_)) => w.eval(format!("window.dispatchEvent(new CustomEvent('cot:command', {{ detail: '{id}' }}))")),
        ("reload", _) => w.reload(),
        ("choose", _) => {
            *app.state::<Current>().0.lock().unwrap() = None;
            w.navigate(own_page("#choose"))
        }
        _ => return,
    };
    show(app);
}

fn main() {
    tauri::Builder::default()
        .plugin(tauri_plugin_single_instance::init(|app, _, _| show(app)))
        .plugin(tauri_plugin_window_state::Builder::default().build())
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_opener::init())
        .manage(Current::default())
        .invoke_handler(tauri::generate_handler![servers, connect, forget, notify])
        .menu(menu)
        .on_menu_event(|app, e| on_menu(app, e.id().as_ref()))
        .on_window_event(|window, event| {
            #[cfg(target_os = "macos")]
            if matches!(event, WindowEvent::Resized(_) | WindowEvent::Focused(_) | WindowEvent::ThemeChanged(_) | WindowEvent::ScaleFactorChanged { .. }) {
                place_lights(window.clone());
            }
            // As usual on a Mac, closing the window keeps the app running, and
            // with it the notifications.
            if let (true, WindowEvent::CloseRequested { api, .. }) = (cfg!(target_os = "macos"), event) {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .setup(|app| Ok(open_window(app.handle())?))
        .build(tauri::generate_context!())
        .expect("start Cot")
        .run(|_app, _event| {
            #[cfg(target_os = "macos")]
            if let RunEvent::Reopen { .. } = _event {
                show(_app);
            }
        });
}
