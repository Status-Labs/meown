# NixOS module for Meown: the server as a sandboxed systemd service, its Postgres database
# (local, or hosted elsewhere such as PlanetScale), and optionally a Caddy site with HTTPS.
self:
{ config, lib, pkgs, ... }:
let
  cfg = config.services.meown;
  inherit (lib) mkOption mkEnableOption mkIf types;
  pkgsFor = self.packages.${pkgs.stdenv.hostPlatform.system};
  local = cfg.database.createLocally;

  env = {
    MEOWN_ADDR = "${cfg.listenAddress}:${toString cfg.port}";
    MEOWN_DATA_DIR = "/var/lib/meown";
    MEOWN_WEB_DIR = "${cfg.webPackage}";
    MEOWN_SIGNUP = cfg.signup;
    MEOWN_TRUST_PROXY = if cfg.domain != null then "1" else "0";
  } // lib.optionalAttrs local {
    MEOWN_DATABASE_URL = "postgres:///${cfg.database.name}?host=/run/postgresql";
  } // lib.optionalAttrs (cfg.s3.bucket != null) {
    MEOWN_S3_BUCKET = cfg.s3.bucket;
    MEOWN_S3_ENDPOINT = cfg.s3.endpoint;
    MEOWN_S3_PREFIX = cfg.s3.prefix;
  } // cfg.extraEnvironment;

  # Run meown-server's admin commands as the service user, with the service's settings:
  #   sudo meown-admin adduser ben "Ben"
  admin = pkgs.writeShellScriptBin "meown-admin" ''
    set -a
    ${lib.concatStringsSep "\n" (lib.mapAttrsToList (k: v: "${k}=${lib.escapeShellArg v}") env)}
    ${lib.optionalString (cfg.environmentFile != null) ". ${cfg.environmentFile}"}
    set +a
    exec ${pkgs.util-linux}/bin/runuser -u meown -- ${cfg.package}/bin/meown-server "$@"
  '';
in
{
  options.services.meown = {
    enable = mkEnableOption "the Meown chat server";
    package = mkOption {
      type = types.package;
      default = pkgsFor.meown-server;
      description = "Package with the meown-server binary.";
    };
    webPackage = mkOption {
      type = types.package;
      default = pkgsFor.meown-web;
      description = "Built web client served at /.";
    };
    domain = mkOption {
      type = types.nullOr types.str;
      default = null;
      example = "chat.example.com";
      description = "Serve Meown on this domain through Caddy with automatic HTTPS. Null: no proxy.";
    };
    listenAddress = mkOption { type = types.str; default = "127.0.0.1"; };
    port = mkOption { type = types.port; default = 8080; };
    signup = mkOption {
      type = types.enum [ "open" "invite" "closed" ];
      default = "invite";
      description = "Who may create accounts. The first account: `sudo meown-admin adduser <name>`.";
    };
    database.createLocally = mkOption {
      type = types.bool;
      default = true;
      description = ''
        Run Postgres on this host. False: MEOWN_DATABASE_URL comes from environmentFile, e.g. a
        PlanetScale direct connection (port 5432, sslmode=verify-full).
      '';
    };
    database.name = mkOption { type = types.str; default = "meown"; };
    s3 = {
      bucket = mkOption {
        type = types.nullOr types.str;
        default = null;
        description = "Store files in this S3-compatible bucket instead of /var/lib/meown/files. Keys go in environmentFile.";
      };
      endpoint = mkOption { type = types.str; default = "https://t3.storage.dev"; };
      prefix = mkOption { type = types.str; default = ""; };
    };
    environmentFile = mkOption {
      type = types.nullOr types.path;
      default = null;
      description = ''
        Secrets as KEY=value lines, read at start and never copied to the Nix store, e.g. from
        sops-nix: MEOWN_SECRET, MEOWN_S3_ACCESS_KEY_ID, MEOWN_S3_SECRET_ACCESS_KEY.
      '';
    };
    extraEnvironment = mkOption {
      type = types.attrsOf types.str;
      default = { };
      description = "More MEOWN_* settings.";
    };
  };

  config = mkIf cfg.enable {
    users.users.meown = { isSystemUser = true; group = "meown"; };
    users.groups.meown = { };
    environment.systemPackages = [ admin ];

    services.postgresql = mkIf local {
      enable = true;
      ensureDatabases = [ cfg.database.name ];
      ensureUsers = [{ name = "meown"; ensureDBOwnership = true; }];
    };
    assertions = [{
      assertion = cfg.database.name == "meown";
      message = "services.meown.database.name must match the meown user for ensureDBOwnership";
    } {
      assertion = local || cfg.environmentFile != null;
      message = "services.meown: without a local database, environmentFile must set MEOWN_DATABASE_URL";
    }];

    systemd.services.meown = {
      description = "Meown chat server";
      wantedBy = [ "multi-user.target" ];
      after = [ "network-online.target" ] ++ lib.optionals local [ "postgresql.service" "postgresql-setup.service" ];
      wants = [ "network-online.target" ];
      requires = lib.optionals local [ "postgresql.service" ];
      environment = env;
      serviceConfig = {
        ExecStart = "${cfg.package}/bin/meown-server";
        User = "meown";
        Group = "meown";
        EnvironmentFile = lib.optional (cfg.environmentFile != null) cfg.environmentFile;
        StateDirectory = "meown";
        StateDirectoryMode = "0750";
        Restart = "on-failure";
        RestartSec = 2;
        # Sandboxing: the server only needs its state directory, the network and Postgres.
        UMask = "0077";
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectKernelLogs = true;
        ProtectControlGroups = true;
        ProtectClock = true;
        ProtectHostname = true;
        ProtectProc = "invisible";
        ProcSubset = "pid";
        RestrictAddressFamilies = [ "AF_INET" "AF_INET6" "AF_UNIX" ];
        RestrictNamespaces = true;
        RestrictRealtime = true;
        RestrictSUIDSGID = true;
        LockPersonality = true;
        MemoryDenyWriteExecute = true;
        SystemCallArchitectures = "native";
        SystemCallFilter = [ "@system-service" "~@privileged" "~@resources" ];
        CapabilityBoundingSet = "";
        AmbientCapabilities = "";
      };
    };

    services.caddy = mkIf (cfg.domain != null) {
      enable = true;
      virtualHosts.${cfg.domain}.extraConfig = ''
        reverse_proxy ${cfg.listenAddress}:${toString cfg.port} {
          # Hold requests while the server restarts, instead of answering 502.
          lb_try_duration 20s
          lb_try_interval 250ms
        }
      '';
    };
    networking.firewall.allowedTCPPorts = lib.optionals (cfg.domain != null) [ 80 443 ];
  };
}
