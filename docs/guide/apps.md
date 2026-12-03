# Apps for Your Team

Teammates can use Shiori three ways. All of them talk to the same server, so work, sign-in and permissions are the same everywhere.

## In a browser

Open the address your administrator gave you, such as `https://shiori.example.com`. Nothing to install.

## Installed from the browser

When Shiori is served over HTTPS (or opened on `localhost`), browsers can install it as an app with its own window and Dock or taskbar icon:

- **Chrome or Edge:** choose the install icon at the right of the address bar, or the install option in the browser menu.
- **Safari on Mac:** **File › Add to Dock**.
- **iPhone or iPad:** **Share › Add to Home Screen**.
- **Android:** the browser menu's **Add to Home screen** or **Install app**.

The installed app opens quickly from a local copy of the interface and shows a clear message when the server can't be reached. Your boards, documents and files always come from the server; nothing private is kept on the device by the app shell.

Over plain `http://` on a LAN address, browsers don't offer installation. Shiori still works as a normal web page.

## Desktop app

The desktop app is a small window (about 3 MB) that asks for your server address once and then opens Shiori directly. Use **Server › Change Server…** to switch servers. Pages from the server get no access to your computer beyond what a browser allows.

Releases after v1.0.0 include installers on the [releases page](https://github.com/xiaotwu/Shiori/releases): `.dmg` for macOS (Apple silicon and Intel), `-setup.exe` for Windows, and `.deb` or `.AppImage` for Linux.

To build it yourself, use a [Shiori source checkout](https://github.com/xiaotwu/Shiori) on the system you want it for. You need [Bun](https://bun.sh), [Rust](https://rustup.rs) and the [Tauri prerequisites](https://v2.tauri.app/start/prerequisites/) for that system.

```bash
cd desktop
bun install
bun run build
```

The installers land in `desktop/src-tauri/target/release/bundle/`: a `.app` and `.dmg` on macOS, `.msi` and `.exe` on Windows, and `.deb`, `.rpm` and `.AppImage` on Linux.

The installers are not signed with a paid developer certificate. The first time you open one:

- **macOS** says the app can't be checked. Open **System Settings › Privacy & Security** and choose **Open Anyway** next to the Shiori message.
- **Windows** SmartScreen may warn about an unrecognized app. Choose **More info › Run anyway**.

On macOS the app can reach a server by IP address or local host name over plain HTTP. Servers on the internet need HTTPS.
