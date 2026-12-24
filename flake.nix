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

        default = meown-server;
      });

      nixosModules.meown = import ./nix/module.nix self;
      nixosModules.default = self.nixosModules.meown;

      # `nix flake check`: a VM test of a whole Meown server.
      checks = forAll (pkgs: {
        vm = import ./nix/vm-test.nix { inherit self pkgs; };
      });
    };
}
