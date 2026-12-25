#!/usr/bin/env bash
# Downloads gVisor (checked against its pinned checksum) into agents/.gvisor and writes a runtime
# wrapper for rootless podman. No root needed. Prints the wrapper's path, for MEOWN_AGENT_RUNTIME.
set -euo pipefail
version=20261221
arch=$(uname -m)
case $arch in
  x86_64) sum=d0c91b4fc45192c864f18097fbe455f475c7841c361fa1509686769693525e5eb4f3d30e1ddebc2fa3bd49aca3b9ef954c2459c108c12a290df95ba237db116f ;;
  aarch64) sum=1712f1847819f1d8c921110570d8b444f6e1e87f50637d16156eb925220f31929b14e5fd7664878c493e9a8d351e65b7d3708052d343d14ab1c05f5c5d987fea ;;
  *) echo "gVisor needs x86_64 or aarch64" >&2; exit 1 ;;
esac
dir=$(cd "$(dirname "$0")/.." && pwd)/agents/.gvisor
archive=$dir/gvisor-$version-$arch.tar.zstd
if [[ ! -x $dir/$version/runsc ]]; then
  mkdir -p "$dir/$version"
  curl -fsSL -o "$archive" "https://storage.googleapis.com/gvisor/releases/release/$version/$arch/gvisor.tar.zstd"
  echo "$sum  $archive" | sha512sum -c --quiet
  tar --zstd -xf "$archive" -C "$dir/$version"
  chmod -R a+rX "$dir/$version"
fi
# --network=none: loopback only. --host-uds=open: lets the container use the gateway's socket.
# --ignore-cgroups: rootless gVisor can't set limits; `meown-runner -cgroups` does it instead, and
# then podman passes "--cgroup-manager disabled", which gVisor doesn't know, so it's dropped.
# nix/runner-module.nix has the same wrapper.
cat >"$dir/runsc-rootless" <<EOF
#!/bin/sh
skip=
for a do
  shift
  if [ "\$skip" ]; then skip=; continue; fi
  if [ "\$a" = --cgroup-manager ]; then skip=1; continue; fi
  set -- "\$@" "\$a"
done
exec "$dir/$version/runsc" --ignore-cgroups --network=none --host-uds=open "\$@"
EOF
chmod +x "$dir/runsc-rootless"
echo "$dir/runsc-rootless"
