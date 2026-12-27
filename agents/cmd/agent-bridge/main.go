// Command agent-bridge is the container's entrypoint. Agent containers have no network; the
// bridge listens on 127.0.0.1 inside the container and passes each connection to the runner's
// socket, where the gateway decides what gets out. Then it runs the agent given as arguments.
package main

import (
	"errors"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("agent-bridge: ")
	if len(os.Args) < 2 {
		log.Fatal("usage: agent-bridge <command> [args...]")
	}
	l, err := net.Listen("tcp", "127.0.0.1:"+env("MEOWN_BRIDGE_PORT", "8899"))
	if err != nil {
		log.Fatal(err)
	}
	socket := env("MEOWN_GATEWAY_SOCKET", "/run/meown/gateway.sock")
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				log.Fatal(err)
			}
			go pipe(c, socket)
		}
	}()

	cmd := exec.Command(os.Args[1], os.Args[2:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		for s := range sigs {
			cmd.Process.Signal(s)
		}
	}()
	err = cmd.Wait()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		os.Exit(max(exit.ExitCode(), 1))
	}
	if err != nil {
		log.Fatal(err)
	}
}

func pipe(c net.Conn, socket string) {
	defer c.Close()
	up, err := net.Dial("unix", socket)
	if err != nil {
		log.Print(err)
		return
	}
	defer up.Close()
	done := make(chan struct{})
	go func() {
		io.Copy(up, c)
		up.(*net.UnixConn).CloseWrite()
		close(done)
	}()
	io.Copy(c, up)
	c.(*net.TCPConn).CloseWrite()
	<-done
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
