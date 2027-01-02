# Meown mobile

Android and iOS apps from one Kotlin Multiplatform codebase, with the UI in Compose Multiplatform.
Early: it covers the everyday chat loop, not everything the web client does yet.

## What it does
- Sign in or make an account on any Meown server (the address is remembered, the session kept)
- Home shows one workspace at a time, like its part of the web sidebar: channels, projects, then
  direct messages, with unread counts. Tap the workspace name to switch; pull to refresh
- Messages live over the event socket, grouped like the web client, with a line between days;
  older ones load as you scroll up
- Send right away, with a retry when sending fails (`client_id`, so retries never duplicate)
- Long-press a message: quick reactions, reply, copy, edit and delete your own
- Typing indicators both ways, online dots, read state shared with your other devices
- Images inline (thumbnails), other files and link previews open in the browser
- Reconnects with backoff, and re-syncs open conversations after a reconnect or when the app returns
- Projects: a board with a tab per status, a "Mine" filter, long-press to move a task, new tasks.
  A task opens as its discussion, with status, assignee and priority at the top
- AI agents: give a task to one (or mention it) to start it. Under its progress message, Stop it, or
  follow its thoughts, tool calls and their output live

Not yet: push notifications (the server has nothing to send them with yet), uploads, search,
slash commands, managing workspaces, channels, projects and agents, the light theme.

## Layout
- `shared/`: everything but the app shells
  - `api/`: HTTP client, JSON models (the shapes in `server/internal/store`), live events
  - `state/AppStore.kt`: the app's state and actions; the same model as `web/src/state.rs`
  - `ui/`: Compose screens and the theme (the tokens from the top of `web/style.css`, and Geist)
- `androidApp/`: the Android app (`MainActivity`)
- `iosApp/`: the iOS app, a SwiftUI shell around the shared UI, as an [XcodeGen](https://github.com/yonaskolb/XcodeGen) spec

## Build
With Nix, `nix develop .#mobile` (from the repo root) has JDK 21 and the Android SDK; it accepts
the Android SDK license. Otherwise use JDK 17+ and an Android SDK with platform 37.2 in `ANDROID_HOME`.

```sh
cd mobile
./gradlew :androidApp:assembleDebug     # androidApp/build/outputs/apk/debug/androidApp-debug.apk
./gradlew :androidApp:installDebug      # onto a connected phone or emulator
./gradlew :shared:testAndroidHostTest   # tests (JVM)
./gradlew :shared:compileKotlinIosArm64 # check the iOS code compiles; works on Linux too
```

iOS needs a Mac with Xcode: `cd mobile/iosApp && xcodegen`, open `Meown.xcodeproj` and run.
The Xcode build runs Gradle to build the shared framework.

## Try it in an emulator
No phone needed. One command, from the repo root, starts the database (podman or docker), the
server, builds the app and opens it in an emulator; closing the emulator stops the server:
```sh
nix run .#try-mobile
```
Sign in to `http://localhost:8080`. The first run downloads the emulator (about 2 GB).

Or step by step, with the server already running (`make db`, `make server`):
```sh
nix develop .#mobile-emulator   # from the repo root; adds an emulator (about 2 GB)
(cd mobile && ./gradlew :androidApp:assembleDebug)
meown-emulator                  # opens a virtual phone with Meown on it
```
Sign in to `http://localhost:8080`: `meown-emulator` points the phone's port 8080 at this
computer's (`adb reverse`). Leave out that step with another emulator and `10.0.2.2` won't
reach the host from apps on recent images. After a rebuild, `./gradlew :androidApp:installDebug`
updates the app on the running phone.

The iOS Simulator only runs on macOS.

## Against a local server
A phone on the same
network can use the computer's address, e.g. `http://192.168.1.20:8080`; release builds should
only talk to `https://` servers, and plain HTTP is allowed for now to make that easy.

## Notes
- The session token is kept in the app's private storage (SharedPreferences / NSUserDefaults) and
  left out of backups. The Android Keystore and iOS Keychain are the next step.
