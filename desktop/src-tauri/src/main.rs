// Shiori desktop is a window onto a team's Shiori server. The bundled page
// asks for the server address once; after that the window opens the server
// directly, with its own sign-in. Server pages get no native access.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use tauri::menu::{Menu, MenuItem, Submenu};
use tauri::Manager;

const CHANGE_SERVER: &str = "change-server";

fn main() {
    tauri::Builder::default()
        .setup(|app| {
            let handle = app.handle();
            let window = app
                .get_webview_window("main")
                .expect("the main window is defined in tauri.conf.json");
            // The bundled connect page, before it moves on to the server.
            let mut connect_page = window.url()?;
            connect_page.set_query(Some("change=1"));

            let change = MenuItem::with_id(
                handle,
                CHANGE_SERVER,
                "Change Server…",
                true,
                Some("CmdOrCtrl+Shift+K"),
            )?;
            let menu = Menu::default(handle)?;
            menu.append(&Submenu::with_items(handle, "Server", true, &[&change])?)?;
            app.set_menu(menu)?;

            app.on_menu_event(move |app, event| {
                if event.id() == CHANGE_SERVER {
                    if let Some(window) = app.get_webview_window("main") {
                        let _ = window.navigate(connect_page.clone());
                    }
                }
            });
            Ok(())
        })
        .run(tauri::generate_context!())
        .expect("Shiori could not start");
}
