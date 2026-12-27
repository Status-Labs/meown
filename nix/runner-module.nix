# NixOS module for the AI agent runner (agents/README.md): asks a Meown server for tasks and runs
# each in a rootless gVisor container. Nothing here listens on the network. Give it a server of
# its own, apart from Meown's.
self:
{ config, lib, pkgs, ... }:
let
  cfg = config.services.meown-runner;
  inherit (lib) mkOption mkEnableOption mkIf types;
  system = pkgs.stdenv.hostPlatform.system;
  state = "/var/lib/meown-runner";
  podman = config.virtualisation.podman.package;

  # The same wrapper as scripts/agent-gvisor.sh, which says what the flags are for.
  runsc = pkgs.writeShellScriptBin "runsc" ''
    skip=
    for a do
      shift
      if [ "$skip" ]; then skip=; continue; fi
      if [ "$a" = --cgroup-manager ]; then skip=1; continue; fi
      set -- "$@" "$a"
    done
    exec ${self.packages.${system}.gvisor}/bin/runsc --ignore-cgroups --network=none --host-uds=open "$@"
  '';
  containersConf = pkgs.writeText "containers.conf" ''
    [engine]
    cgroup_manager = "cgroupfs"
    events_logger = "none"
    runtime_supports_nocgroup = ["crun", "runsc"]
    [engine.runtimes]
    runsc = ["${runsc}/bin/runsc"]
  '';

  # The images are built here, from pinned versions, when their files change.
  images = lib.fileset.toSource {
    root = ../agents;
    fileset = lib.fileset.unions [ ../agents/images ../agents/cmd/agent-bridge ../agents/go.mod ../agents/go.sum ];
  };
  start = pkgs.writeShellScript "meown-runner-start" ''
    set -eu
    if [ "$(cat ${state}/images 2>/dev/null)" != ${images} ]; then
      for a in opencode claude codex; do
        echo "building the $a image"
        # chroot: the build runs trusted files, and needs no container of its own.
        podman build --isolation=chroot --target "$a" -t "localhost/meown-agent-$a" -f ${images}/images/Containerfile ${images}
      done
      podman image prune --force
      echo ${images} >${state}/images
    fi
    exec ${cfg.package}/bin/meown-runner serve -dir ${state}/tasks -runtime runsc -cgroups \
      -max ${toString cfg.maxTasks} -memory ${cfg.memory} -cpus ${cfg.cpus} \
      -disk ${cfg.disk} -keep ${toString (cfg.keepDays * 24)}h ${lib.escapeShellArgs cfg.extraArgs}
  '';
in
{
  options.services.meown-runner = {
    enable = mkEnableOption "the Meown AI agent runner";
    package = mkOption { type = types.package; default = self.packages.${system}.meown-runner; description = "Package with the meown-runner binary."; };
    url = mkOption { type = types.str; example = "https://chat.example.com"; description = "The Meown server to work for."; };
    environmentFile = mkOption {
      type = types.path;
      description = "File with MEOWN_RUNNER_TOKEN=, the same token as the Meown server's. Never copied to the Nix store.";
    };
    maxTasks = mkOption { type = types.ints.positive; default = 2; description = "Tasks to run at once."; };
    memory = mkOption { type = types.str; default = "1500m"; description = "Memory limit for each task."; };
    cpus = mkOption { type = types.str; default = "1"; description = "CPU limit for each task."; };
    disk = mkOption { type = types.str; default = "2g"; description = "How much an agent's files can take in each conversation."; };
    keepDays = mkOption { type = types.ints.positive; default = 30; description = "Remove an agent's files after this many days unused. Its notes stay for a year."; };
    extraArgs = mkOption { type = types.listOf types.str; default = [ ]; description = "More `meown-runner serve` options."; };
  };

  config = mkIf cfg.enable {
    virtualisation.podman.enable = true;
    users.groups.meown-runner = { };
    users.users.meown-runner = {
      isSystemUser = true;
      group = "meown-runner";
      home = state;
      autoSubUidGidRange = true; # rootless containers' users
    };

    systemd.services.meown-runner = {
      description = "Meown AI agent runner";
      wantedBy = [ "multi-user.target" ];
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      path = [ podman "/run/wrappers" ]; # wrappers: newuidmap
      environment = {
        MEOWN_URL = cfg.url;
        HOME = state;
        XDG_RUNTIME_DIR = "/run/meown-runner";
        CONTAINERS_CONF_OVERRIDE = containersConf;
      };
      serviceConfig = {
        Type = "exec";
        SyslogIdentifier = "meown-runner";
        ExecStart = start;
        User = "meown-runner";
        Group = "meown-runner";
        EnvironmentFile = cfg.environmentFile;
        StateDirectory = "meown-runner";
        StateDirectoryMode = "0700";
        RuntimeDirectory = "meown-runner";
        RuntimeDirectoryMode = "0700";
        WorkingDirectory = state;
        Restart = "always";
        RestartSec = 5;
        # The runner makes a cgroup for each task, next to its own, and sets its limits.
        Delegate = "cpu memory pids";
        DelegateSubgroup = "runner";
        OOMPolicy = "continue"; # a task out of memory isn't the service's problem
        TasksMax = "infinity"; # each task has its own limit
        # Stopping tells the runner, which reports its tasks; then everything left is killed.
        KillMode = "mixed";
        TimeoutStopSec = 60;
        # Rootless podman needs newuidmap and its own mounts, which rules out most sandboxing.
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        UMask = "0077";
      };
    };
  };
}
