# One VM test of a Meown server as deployed: Postgres, the sandboxed service
# and Caddy (with a local certificate for "localhost"). Run: nix build .#checks.x86_64-linux.vm
{ self, pkgs }:
pkgs.testers.runNixOSTest {
  name = "meown-server";
  nodes.machine = { ... }: {
    imports = [ self.nixosModules.meown ];
    services.meown = { enable = true; domain = "localhost"; signup = "invite"; };
    virtualisation.memorySize = 2048;
  };
  testScript = ''
    import json
    machine.wait_for_unit("meown.service")
    machine.wait_for_open_port(8080)
    machine.wait_for_unit("caddy.service")
    machine.succeed("curl -sf http://127.0.0.1:8080/readyz | grep ok")

    # The first account comes from the admin command; strangers can't sign up without an invite.
    machine.succeed("MEOWN_PASSWORD=password1 meown-admin adduser ben Ben")
    def post(path, body):
        return machine.succeed(f"curl -sk -w '\\n%{{http_code}}' https://localhost/api/v1{path} -d '{json.dumps(body)}'").rsplit("\n", 1)

    body, code = post("/auth/login", {"username": "ben", "password": "password1"})
    assert code == "200" and json.loads(body)["token"].startswith("mw_"), (code, body)
    body, code = post("/auth/signup", {"username": "eve", "password": "password1"})
    assert code == "403" and "invite_required" in body, (code, body)

    # Caddy serves the web app.
    machine.succeed("curl -skf https://localhost/ | grep -qi '<title>Meown'")
    # The service runs sandboxed as its own user.
    machine.succeed("systemctl show meown -p User | grep -qx User=meown")
    machine.succeed("systemctl show meown -p ProtectSystem | grep -qx ProtectSystem=strict")

    # A request made while the server is down is held until it's back.
    machine.succeed("systemctl stop meown.service")
    machine.succeed("systemd-run --unit=visitor -p RemainAfterExit=yes ${pkgs.curl}/bin/curl -skf -m 30 https://localhost/readyz -o /tmp/held")
    machine.sleep(3)
    machine.succeed("test ! -s /tmp/held && systemctl is-active visitor.service")
    machine.succeed("systemctl start meown.service")
    machine.wait_until_succeeds("grep -q ok /tmp/held", timeout=30)
  '';
}
