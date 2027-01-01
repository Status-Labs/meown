{
  description = "Meown: chat for friends, partners and bots";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.11";
  };

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" ];
      forAll = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      # Go 1.27.5 fixes vulnerabilities in 1.27.4; used until nixpkgs has it.
      goFor = pkgs:
        if pkgs.lib.versionAtLeast pkgs.go.version "1.27.5" then pkgs.go
        else pkgs.go.overrideAttrs (_: rec {
          version = "1.27.5";
          src = pkgs.fetchurl {
            url = "https://go.dev/dl/go${version}.src.tar.gz";
            hash = "sha256-cri6xmlmaxpycG8HA7q/iTbzFhg6/UzcR5rbKlmzR3k=";
          };
        });
      version = self.shortRev or self.dirtyShortRev or "dev";
    in
    {
      packages = forAll (pkgs: rec {
        # The Go server and the meown CLI.
        meown-server = pkgs.buildGoModule.override { go = goFor pkgs; } {
          pname = "meown-server";
          inherit version;
          src = ./server;
          vendorHash = "sha256-CUauZvM5C1qhR7vTqs2shZp5O/ZTEk+5/C3ymmobkqo=";
          subPackages = [ "cmd/meown-server" "cmd/meown" ];
          ldflags = [ "-s" "-w" "-X main.version=${version}" ];
          doCheck = false; # tests need Postgres; `make check` runs them
          meta = { mainProgram = "meown-server"; license = pkgs.lib.licenses.agpl3Only; };
        };

        # The AI agent runner, and the gVisor it's tested with (also in scripts/agent-gvisor.sh).
        meown-runner = pkgs.buildGoModule.override { go = goFor pkgs; } {
          pname = "meown-runner";
          inherit version;
          src = ./agents;
          vendorHash = "sha256-WrXjh0dQSeuQjwYHzFYscelDUE1SxrQRq+GXFNROtd0=";
          subPackages = [ "cmd/meown-runner" ];
          ldflags = [ "-s" "-w" ];
          meta = { mainProgram = "meown-runner"; license = pkgs.lib.licenses.agpl3Only; };
        };
        gvisor = pkgs.stdenvNoCC.mkDerivation rec {
          pname = "gvisor";
          version = "20261221";
          src = pkgs.fetchurl {
            url = "https://storage.googleapis.com/gvisor/releases/release/${version}/${pkgs.stdenv.hostPlatform.uname.processor}/gvisor.tar.zstd";
            sha512 = {
              x86_64-linux = "d0c91b4fc45192c864f18097fbe455f475c7841c361fa1509686769693525e5eb4f3d30e1ddebc2fa3bd49aca3b9ef954c2459c108c12a290df95ba237db116f";
              aarch64-linux = "1712f1847819f1d8c921110570d8b444f6e1e87f50637d16156eb925220f31929b14e5fd7664878c493e9a8d351e65b7d3708052d343d14ab1c05f5c5d987fea";
            }.${pkgs.stdenv.hostPlatform.system};
          };
          nativeBuildInputs = [ pkgs.zstd ];
          sourceRoot = ".";
          dontFixup = true; # static binaries
          installPhase = "mkdir -p $out/bin && cp -r runsc gvisor-bin containerd-shim-runsc-v1 $out/bin/ && chmod -R a+rX $out/bin";
          meta.license = pkgs.lib.licenses.asl20;
        };

        # The web client: static files, with precompressed .gz copies.
        meown-web = pkgs.rustPlatform.buildRustPackage {
          pname = "meown-web";
          inherit version;
          src = ./web;
          cargoLock.lockFile = ./web/Cargo.lock;
          nativeBuildInputs = with pkgs; [ trunk wasm-bindgen-cli_0_2_130 binaryen lld ];
          buildPhase = ''
            runHook preBuild
            export HOME=$TMPDIR
            trunk build --release --offline
            gzip -kf9 dist/*.wasm dist/*.js dist/*.css
            runHook postBuild
          '';
          installPhase = "cp -r dist $out";
          doCheck = false;
          meta.license = pkgs.lib.licenses.agpl3Only;
        };

        # The public site, https://meown.io: static files. /setup is setup.html.
        meown-site = pkgs.runCommand "meown-site" { } ''
          cp -r --no-preserve=mode ${./site} $out
          cp -r ${./web/fonts} $out/fonts
        '';

        default = meown-server;
      });

      # Mobile app tools (nix/mobile.nix). `nix develop .#mobile`: JDK and Android SDK.
      # `nix develop .#mobile-emulator`: also an emulator and `meown-emulator` (about 2 GB more).
      # `nix run .#try-mobile`: database, server and the app in an emulator, in one go.
      devShells = forAll (pkgs:
        let m = import ./nix/mobile.nix { inherit nixpkgs pkgs; };
        in { mobile = m.shell; mobile-emulator = m.emulatorShell; });

      apps = forAll (pkgs: {
        try-mobile = {
          type = "app";
          program = "${(import ./nix/mobile.nix { inherit nixpkgs pkgs; }).try-mobile}/bin/try-mobile";
        };
      });

      nixosModules.meown = import ./nix/module.nix self;
      nixosModules.runner = import ./nix/runner-module.nix self;
      nixosModules.default = self.nixosModules.meown;

      # `nix flake check`: a VM test of a whole Meown server.
      checks = forAll (pkgs: {
        vm = import ./nix/vm-test.nix { inherit self pkgs; };
      });
    };
}
