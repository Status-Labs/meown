// Command meown-runner runs AI agents for Meown, each in its own container.
//
//	MEOWN_URL=https://chat.example.com MEOWN_RUNNER_TOKEN=... meown-runner serve
//	MEOWN_AGENT_KEY=... meown-runner run -agent opencode -provider openrouter -model <model> "Do this"
//
// serve runs the tasks people give agents in Meown. Run one per machine.
//
// run does one task from the command line. Lines typed afterwards are follow-ups.
// Ctrl+C stops what the agent is doing; Ctrl+C again (or when it's idle) ends the task.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"meown/agents/internal/runner"
	"meown/agents/internal/serve"
)

func main() {
	commands := map[string]func([]string) error{"run": run, "serve": serveTasks}
	if len(os.Args) < 2 || commands[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, "usage: meown-runner serve [options]   or   meown-runner run [options] \"the task\"   (-h for options)")
		os.Exit(2)
	}
	if err := commands[os.Args[1]](os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "meown-runner:", err)
		os.Exit(1)
	}
}

func serveTasks(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	o := serve.Options{URL: os.Getenv("MEOWN_URL"), Token: os.Getenv("MEOWN_RUNNER_TOKEN")}
	os.Unsetenv("MEOWN_RUNNER_TOKEN")
	fs.StringVar(&o.Dir, "dir", "tasks", "folder for the tasks' files")
	fs.IntVar(&o.Max, "max", 2, "tasks to run at once")
	fs.StringVar(&o.Agent.Runtime, "runtime", os.Getenv("MEOWN_AGENT_RUNTIME"), "container runtime, such as a path to gVisor's runsc")
	fs.StringVar(&o.Agent.Memory, "memory", "1500m", "memory limit for each task")
	fs.StringVar(&o.Agent.CPUs, "cpus", "1", "CPU limit for each task")
	fs.BoolVar(&o.Agent.Cgroups, "cgroups", false, "enforce the limits for rootless gVisor; needs a systemd service with Delegate=yes")
	fs.StringVar(&o.Agent.BaseURL, "base-url", "", "use this address for every provider (testing)")
	disk := fs.String("disk", "2g", "how much an agent's files can take in each conversation")
	fs.DurationVar(&o.Keep, "keep", 30*24*time.Hour, "remove an agent's files after this long unused; its notes stay for a year")
	fs.Parse(args)
	var err error
	if o.Disk, err = runner.ParseBytes(*disk); err != nil {
		return err
	}
	if o.Max < 1 {
		return fmt.Errorf("-max must be at least 1")
	}
	o.Agent.Log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runner.RemoveLeftovers(ctx, "", "serve"); err != nil {
		return err
	}
	if o.Agent.Runtime == "" {
		o.Agent.Log.Warn("no -runtime: agents run without gVisor")
	}
	return serve.Run(ctx, o)
}

func run(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	var cfg runner.Config
	fs.StringVar(&cfg.Agent, "agent", "opencode", "opencode, claude or codex")
	fs.StringVar(&cfg.Provider, "provider", "openrouter", "openrouter, anthropic or openai; the key is read from MEOWN_AGENT_KEY")
	fs.StringVar(&cfg.Model, "model", "", "the provider's name for the model")
	fs.StringVar(&cfg.Instructions, "instructions", "", "standing instructions for the agent")
	fs.StringVar(&cfg.Dir, "dir", "", "folder for the task's files, kept afterwards (default: a new one in ./tasks)")
	fs.StringVar(&cfg.Runtime, "runtime", os.Getenv("MEOWN_AGENT_RUNTIME"), "container runtime, such as a path to gVisor's runsc")
	fs.StringVar(&cfg.Memory, "memory", "2g", "memory limit")
	fs.StringVar(&cfg.CPUs, "cpus", "1", "CPU limit")
	fs.BoolVar(&cfg.Cgroups, "cgroups", false, "enforce the limits for rootless gVisor; needs a systemd service with Delegate=yes")
	fs.StringVar(&cfg.BaseURL, "base-url", "", "use this address for the provider (testing)")
	limit := fs.Duration("time", time.Hour, "longest the task may run")
	verbose := fs.Bool("v", false, "log what the gateway refuses")
	fs.Parse(args)
	prompt := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if prompt == "" {
		return fmt.Errorf("say what the task is")
	}
	cfg.Key = os.Getenv("MEOWN_AGENT_KEY")
	os.Unsetenv("MEOWN_AGENT_KEY")
	if cfg.Dir == "" {
		cfg.Dir = "tasks/" + time.Now().Format("20060102-150405")
	}
	if *verbose {
		cfg.Log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	cfg.OnEvent = printer()

	ctx, cancel := context.WithTimeout(context.Background(), *limit)
	defer cancel()
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)

	began := time.Now()
	type opened struct {
		t   *runner.Task
		err error
	}
	ready := make(chan opened, 1)
	startCtx, stopStart := context.WithCancel(ctx)
	defer stopStart()
	go func() { t, err := runner.Start(startCtx, cfg); ready <- opened{t, err} }()
	var o opened
	select {
	case o = <-ready:
	case <-sigs:
		stopStart()
		o = <-ready
		if o.err == nil {
			o.t.Close()
		}
		return fmt.Errorf("stopped before the agent was ready")
	}
	if o.err != nil {
		return o.err
	}
	defer o.t.Close()
	fmt.Fprintf(os.Stderr, "[%s ready in %.1fs; files in %s]\n", cfg.Agent, time.Since(began).Seconds(), cfg.Dir)

	lines := make(chan string)
	go func() {
		defer close(lines)
		for sc := bufio.NewScanner(os.Stdin); sc.Scan(); {
			if s := strings.TrimSpace(sc.Text()); s != "" {
				lines <- s
			}
		}
	}()
	for {
		again, err := turn(ctx, o.t, prompt, sigs)
		if err != nil || !again {
			return err
		}
		select {
		case s, ok := <-lines:
			if !ok {
				return nil
			}
			prompt = s
		case <-sigs:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("the task reached its time limit of %s", *limit)
		}
	}
}

// turn sends one prompt and waits for the end of it; again reports whether the task can go on.
func turn(ctx context.Context, t *runner.Task, prompt string, sigs <-chan os.Signal) (again bool, err error) {
	done := make(chan struct{})
	var reason string
	go func() {
		// Not ctx: at the time limit the agent is asked to stop, rather than cut off.
		reason, err = t.Prompt(context.Background(), prompt)
		close(done)
	}()
	again = true
	select {
	case <-done:
	case <-sigs:
		t.Stop(done, 10*time.Second)
	case <-ctx.Done():
		fmt.Fprintln(os.Stderr, "\n[time limit reached]")
		t.Stop(done, 10*time.Second)
		again = false
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		return false, fmt.Errorf("the agent didn't stop, so it was ended")
	}
	if err != nil {
		return false, err
	}
	fmt.Fprintf(os.Stderr, "\n[%s]\n", reason)
	return again, nil
}

func printer() func(runner.Event) {
	last := ""
	titles := map[string]string{}
	return func(e runner.Event) {
		if e.Kind != last && last != "" {
			fmt.Println()
		}
		last = e.Kind
		switch e.Kind {
		case "text":
			fmt.Print(e.Text)
		case "tool":
			if e.Text != "" {
				titles[e.ID] = e.Text
			}
			fmt.Printf("  · %s (%s)", titles[e.ID], e.Status)
		case "plan":
			fmt.Printf("  - %s (%s)", e.Text, e.Status)
		}
		if e.Kind == "tool" || e.Kind == "plan" {
			last = e.Kind + e.ID + e.Status
		}
	}
}
