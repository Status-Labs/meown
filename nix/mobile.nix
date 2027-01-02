# The mobile app's tools: the Android SDK (unfree; using these accepts its license), an
# emulator, and `try-mobile`, which runs a whole local Meown with the app in an emulator.
{ nixpkgs, pkgs }:
let
  inherit (pkgs) lib;
  androidenv = (import nixpkgs {
    inherit (pkgs.stdenv.hostPlatform) system;
    config = { allowUnfree = true; android_sdk.accept_license = true; };
  }).androidenv;
  abi = if pkgs.stdenv.hostPlatform.isAarch64 then "arm64-v8a" else "x86_64";

  sdkWith = { emulator }: (androidenv.composeAndroidPackages ({
    # 37.2 to build against; the emulator's phone runs 37.0, which has a plain Google APIs image.
    platformVersions = [ "37.2" ] ++ lib.optional emulator "37.0";
    buildToolsVersions = [ "36.0.0" ]; # what AGP 9.5 uses by default
    includeEmulator = emulator;
    includeNDK = false;
  } // lib.optionalAttrs emulator {
    includeSystemImages = true;
    systemImageTypes = [ "google_apis" ];
    abiVersions = [ abi ];
  })).androidsdk;

  env = sdk: rec {
    JAVA_HOME = pkgs.jdk21.home;
    ANDROID_HOME = "${sdk}/libexec/android-sdk";
    # The Nix SDK's aapt2 runs on NixOS; the one Gradle downloads may not.
    GRADLE_OPTS = "-Dorg.gradle.project.android.aapt2FromMavenOverride=${ANDROID_HOME}/build-tools/36.0.0/aapt2";
  };
  exports = sdk: lib.concatStringsSep "\n" (lib.mapAttrsToList (k: v: "export ${k}='${v}'") (env sdk));

  emuSdk = sdkWith { emulator = true; };

  # Starts the virtual phone 'meown' (made the first time), points its localhost:8080 at this
  # computer's, and installs and opens the app if it has been built. Ends when the phone is closed.
  meown-emulator = pkgs.writeShellApplication {
    name = "meown-emulator";
    runtimeInputs = [ emuSdk pkgs.jdk21 pkgs.git ];
    text = ''
      ${exports emuSdk}
      export ANDROID_SDK_ROOT="$ANDROID_HOME"
      if ! avdmanager list avd -c 2>/dev/null | grep -qx meown; then
        echo "Making the virtual phone 'meown'..."
        echo no | avdmanager create avd -n meown -k "system-images;android-37.0;google_apis;${abi}" -d pixel_7 >/dev/null
      fi
      log="''${TMPDIR:-/tmp}/meown-emulator.log"
      echo "Starting the emulator (log: $log)..."
      emulator -avd meown -no-boot-anim -no-audio "$@" >"$log" 2>&1 &
      emu=$!
      # Give up if the emulator dies before it boots, and say why.
      until [ "$(adb shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" = 1 ]; do
        if ! kill -0 "$emu" 2>/dev/null; then
          echo "The emulator stopped while starting. The end of its log:" >&2
          tail -n 20 "$log" >&2
          exit 1
        fi
        sleep 1
      done
      adb reverse tcp:8080 tcp:8080 >/dev/null
      apk="$(git rev-parse --show-toplevel 2>/dev/null || pwd)/mobile/androidApp/build/outputs/apk/debug/androidApp-debug.apk"
      if [ -f "$apk" ]; then
        adb install -r "$apk" >/dev/null
        adb shell am start -n io.meown.app/.MainActivity >/dev/null
        echo "Meown is open. Sign in to http://localhost:8080 (this computer's server)."
      else
        echo "Ready. Build the app (cd mobile && ./gradlew :androidApp:installDebug), then sign in to http://localhost:8080."
      fi
      wait "$emu"
    '';
  };

  # Everything at once, from a checkout: database, server, app build and emulator.
  # Stops the server it started when the phone is closed (or on Ctrl+C).
  try-mobile = pkgs.writeShellApplication {
    name = "try-mobile";
    # The server builds with the Go in nixpkgs (GOTOOLCHAIN=local): this is for trying it locally.
    runtimeInputs = [ meown-emulator pkgs.go pkgs.curl pkgs.git pkgs.jdk21 ];
    text = ''
      ${exports emuSdk}
      root="$(git rev-parse --show-toplevel 2>/dev/null)" || { echo "Run this inside the meown checkout." >&2; exit 1; }
      cd "$root"
      container="$(command -v podman || command -v docker)" || { echo "Needs podman or docker for the database." >&2; exit 1; }

      echo "Database..."
      "$container" start meown-db >/dev/null 2>&1 || "$container" run -d --name meown-db \
        -e POSTGRES_USER=meown -e POSTGRES_PASSWORD=meown -e POSTGRES_DB=meown \
        -p 127.0.0.1:55440:5432 docker.io/library/postgres:17-alpine >/dev/null
      until "$container" exec meown-db pg_isready -q -U meown; do sleep 0.5; done

      server_pid=""
      cleanup() { if [ -n "$server_pid" ]; then kill "$server_pid" 2>/dev/null || true; fi; }
      trap cleanup EXIT INT TERM
      if curl -fs -o /dev/null http://localhost:8080/healthz; then
        echo "Server: already running on :8080."
      else
        log="''${TMPDIR:-/tmp}/meown-server.log"
        echo "Server (log: $log)..."
        (cd server && CGO_ENABLED=0 GOTOOLCHAIN=local \
          MEOWN_DATABASE_URL='postgres://meown:meown@localhost:55440/meown?sslmode=disable' \
          MEOWN_WEBHOOK_ALLOW_PRIVATE=1 MEOWN_AUTH_PER_MINUTE=1000 \
          exec go run ./cmd/meown-server) >"$log" 2>&1 &
        server_pid=$!
        until curl -fs -o /dev/null http://localhost:8080/healthz; do
          if ! kill -0 "$server_pid" 2>/dev/null; then
            echo "The server stopped. The end of its log:" >&2
            tail -n 20 "$log" >&2
            exit 1
          fi
          sleep 0.5
        done
      fi

      echo "Building the app..."
      (cd mobile && ./gradlew -q --console=plain :androidApp:assembleDebug)

      meown-emulator "$@"
    '';
  };
in
{
  shell = pkgs.mkShell ({ packages = [ pkgs.jdk21 (sdkWith { emulator = false; }) ]; } // env (sdkWith { emulator = false; }));
  emulatorShell = pkgs.mkShell ({ packages = [ pkgs.jdk21 emuSdk meown-emulator ]; } // env emuSdk);
  inherit meown-emulator try-mobile;
}
