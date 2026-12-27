// Meown desktop: a thin native shell around the same Rust/WASM UI as the web app.
// It adds a tray icon with an unread badge, meown://invite/<code> links, a single running
// instance, and opens links in the system browser.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::sync::Mutex;

use tauri::image::Image;
use tauri::menu::{MenuBuilder, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIcon, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager, State, WindowEvent};
use tauri_plugin_deep_link::DeepLinkExt;
use tauri_plugin_notification::NotificationExt;
use tauri_plugin_updater::UpdaterExt;

/// The invite code from the last meown://invite/<code> link, until the UI takes it.
#[derive(Default)]
struct PendingInvite(Mutex<Option<String>>);

/// The tray icon (if the desktop has a tray) and its two looks.
struct Tray {
    icon: Option<TrayIcon>,
    plain: Image<'static>,
    badged: Image<'static>,
}

fn show(app: &AppHandle) {
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.unminimize();
        let _ = w.show();
        let _ = w.set_focus();
    }
}

/// The code in a meown://invite/<code> link, if it is one.
fn invite_code(url: &str) -> Option<&str> {
    let code = url.strip_prefix("meown://invite/")?.trim_end_matches('/');
    let ok = !code.is_empty() && code.len() <= 64 && code.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_');
    ok.then_some(code)
}

/// Accepts meown://invite/<code> and tells the UI to look for it.
fn open_urls(app: &AppHandle, urls: impl IntoIterator<Item = String>) {
    for url in urls {
        let Some(code) = invite_code(&url) else { continue };
        *app.state::<PendingInvite>().0.lock().unwrap() = Some(code.to_string());
        show(app);
        if let Some(w) = app.get_webview_window("main") {
            // If the UI is still loading it asks with take_invite on startup instead.
            let _ = w.eval("window.__meownInvite && window.__meownInvite()");
        }
    }
}

#[tauri::command]
fn take_invite(pending: State<PendingInvite>) -> Option<String> {
    pending.0.lock().unwrap().take()
}

/// The UI reports its unread count: shown on the tray icon, its tooltip and (where the
/// desktop supports it) the launcher badge.
#[tauri::command]
fn set_unread(app: AppHandle, tray: State<Tray>, count: u32) {
    if let Some(t) = &tray.icon {
        let _ = t.set_icon(Some(if count > 0 { tray.badged.clone() } else { tray.plain.clone() }));
        let _ = t.set_tooltip(Some(if count > 0 { format!("Meown · {count} unread") } else { "Meown".into() }));
    }
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.set_badge_count((count > 0).then_some(count as i64));
    }
}

#[tauri::command]
fn quit(app: AppHandle) {
    app.exit(0);
}

/// The version of a newer release, if there is one. Being offline counts as none.
#[tauri::command]
async fn check_update(app: AppHandle) -> Option<String> {
    if cfg!(debug_assertions) {
        return None;
    }
    let update = app.updater().ok()?.check().await.ok()??;
    Some(update.version)
}

/// Downloads the newest release, checks its signature, installs it and restarts. For a .deb, the
/// system asks for the password.
#[tauri::command]
async fn install_update(app: AppHandle) -> Result<(), String> {
    let update = app.updater().map_err(|e| e.to_string())?.check().await.map_err(|e| e.to_string())?;
    let Some(update) = update else { return Ok(()) };
    update.download_and_install(|_, _| {}, || {}).await.map_err(|e| e.to_string())?;
    app.restart();
}

/// The app icon with a red dot in the top-right corner.
fn with_dot(icon: &Image) -> Image<'static> {
    let (w, h) = (icon.width(), icon.height());
    let mut rgba = icon.rgba().to_vec();
    let r = w as f32 * 0.22;
    let (cx, cy) = (w as f32 - r - 1.0, r + 1.0);
    for y in 0..h {
        for x in 0..w {
            let d = ((x as f32 + 0.5 - cx).powi(2) + (y as f32 + 0.5 - cy).powi(2)).sqrt();
            let i = ((y * w + x) * 4) as usize;
            if d <= r {
                rgba[i..i + 4].copy_from_slice(&[0xe5, 0x39, 0x35, 0xff]);
            } else if d <= r + w as f32 * 0.05 {
                rgba[i + 3] = 0; // a thin gap so the dot stands out from the icon
            }
        }
    }
    Image::new_owned(rgba, w, h)
}

/// Whether a system tray can be used. On Linux the tray library is loaded at runtime and its
/// absence would abort the app, so check for it first.
fn tray_available() -> bool {
    #[cfg(target_os = "linux")]
    {
        ["libayatana-appindicator3.so.1", "libappindicator3.so.1", "libayatana-appindicator3.so", "libappindicator3.so"]
            .iter()
            .any(|name| unsafe { libloading::Library::new(*name) }.is_ok())
    }
    #[cfg(not(target_os = "linux"))]
    true
}

fn tray(app: &AppHandle) -> tauri::Result<Option<TrayIcon>> {
    if !tray_available() {
        return Ok(None);
    }
    let open = MenuItem::with_id(app, "open", "Open Meown", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "quit", "Quit", true, None::<&str>)?;
    let menu = MenuBuilder::new(app).items(&[&open, &quit]).build()?;
    let icon = TrayIconBuilder::with_id("main")
        .icon(app.default_window_icon().cloned().expect("app icon"))
        .tooltip("Meown")
        .menu(&menu)
        .show_menu_on_left_click(false)
        .on_menu_event(|app, e| match e.id().as_ref() {
            "open" => show(app),
            "quit" => app.exit(0),
            _ => {}
        })
        .on_tray_icon_event(|t, e| {
            if let TrayIconEvent::Click { button: MouseButton::Left, button_state: MouseButtonState::Up, .. } = e {
                show(t.app_handle());
            }
        })
        .build(app)?;
    Ok(Some(icon))
}

fn main() {
    tauri::Builder::default()
        // Must be first: a second launch (or a meown:// link) goes to the running app.
        .plugin(tauri_plugin_single_instance::init(|app, args, _cwd| {
            show(app);
            open_urls(app, args.into_iter().filter(|a| a.starts_with("meown://")));
        }))
        .plugin(tauri_plugin_deep_link::init())
        // Remembers window size and position between launches.
        .plugin(tauri_plugin_window_state::Builder::default().build())
        // Native notifications; the UI uses the standard web Notification API.
        .plugin(tauri_plugin_notification::init())
        // Opens links and downloads in the system browser.
        .plugin(tauri_plugin_opener::init())
        .plugin(tauri_plugin_updater::Builder::new().build())
        // The desktop glue in the page: invite links, external links, Ctrl+Q, unread badge.
        .plugin(tauri::plugin::Builder::<tauri::Wry, ()>::new("meown").js_init_script(include_str!("desktop.js")).build())
        .manage(PendingInvite::default())
        .invoke_handler(tauri::generate_handler![take_invite, set_unread, quit, check_update, install_update])
        .setup(|app| {
            let handle = app.handle().clone();
            // Installed packages register meown:// through their .desktop file; an AppImage
            // registers itself when run. (Dev builds don't, to leave the desktop alone; pass the
            // link as an argument instead: a second launch hands it to the running app.)
            #[cfg(target_os = "linux")]
            if std::env::var_os("APPIMAGE").is_some() {
                let _ = app.deep_link().register_all();
            }
            if let Ok(Some(urls)) = app.deep_link().get_current() {
                open_urls(&handle, urls.into_iter().map(|u| u.to_string()));
            }
            let h = handle.clone();
            app.deep_link().on_open_url(move |e| open_urls(&h, e.urls().into_iter().map(|u| u.to_string())));

            // Clicking a notification shows the window and opens its conversation.
            let h = handle.clone();
            app.notification().on_action(move |a| {
                let Some(n) = a.notification() else { return };
                show(&h);
                if let Some(w) = h.get_webview_window("main") {
                    let _ = w.eval(format!("window.__meownNotificationClick && window.__meownNotificationClick({})", n.id()));
                }
            })?;

            let plain = app.default_window_icon().cloned().expect("app icon").to_owned();
            let badged = with_dot(&plain);
            let icon = tray(&handle)?;
            app.manage(Tray { icon, plain, badged });
            Ok(())
        })
        .on_window_event(|window, event| {
            // With a tray, closing the window keeps Meown running (for notifications);
            // quit from the tray menu or with Ctrl+Q. Without one, closing quits.
            if let WindowEvent::CloseRequested { api, .. } = event {
                if window.state::<Tray>().icon.is_some() {
                    api.prevent_close();
                    let _ = window.hide();
                }
            }
        })
        .run(tauri::generate_context!())
        .expect("error while running Meown");
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn invite_links() {
        assert_eq!(invite_code("meown://invite/AbC-12_x"), Some("AbC-12_x"));
        assert_eq!(invite_code("meown://invite/AbC/"), Some("AbC"));
        for bad in ["meown://invite/", "meown://invite/a'b", "meown://invite/a/b", "https://x/invite/abc", "meown://other/abc"] {
            assert_eq!(invite_code(bad), None, "{bad}");
        }
        assert_eq!(invite_code(&format!("meown://invite/{}", "a".repeat(65))), None);
    }

    #[test]
    fn badge_dot() {
        let icon = Image::new_owned(vec![0x20; 32 * 32 * 4], 32, 32);
        let b = with_dot(&icon);
        let px = |x: u32, y: u32| b.rgba()[((y * 32 + x) * 4) as usize..][..4].to_vec();
        assert_eq!(px(25, 6), vec![0xe5, 0x39, 0x35, 0xff], "dot in the top-right corner");
        assert_eq!(px(4, 28), vec![0x20; 4], "rest of the icon untouched");
    }
}
