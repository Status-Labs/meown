package main

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"
)

type bot struct {
	user
	WorkspaceID int64   `json:"workspace_id"`
	WebhookURL  *string `json:"webhook_url"`
	Commands    []struct {
		Command     string `json:"command"`
		Description string `json:"description"`
	} `json:"commands"`
}

// workspace resolves a workspace by id or name.
func (a *app) workspace(ref string) (workspace, error) {
	if _, err := a.conversations(); err != nil {
		return workspace{}, err
	}
	for _, w := range a.wss {
		if strconv.FormatInt(w.ID, 10) == ref || strings.EqualFold(w.Name, ref) {
			return w, nil
		}
	}
	return workspace{}, fmt.Errorf("no workspace %q", ref)
}

func (a *app) bot(args []string) error {
	const use = "usage: meown bot list <workspace> | create <workspace> <username> [-name N] [-webhook URL] [-command name:desc]...\n" +
		"       | update <id> [-name N] [-webhook URL] [-command name:desc]... | add <username> <channel>... | delete <id> | reset <id>"
	if len(args) == 0 {
		return errors.New(use)
	}
	switch args[0] {
	case "list":
		pos, err := a.flags("bot list", args[1:], nil)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return errors.New(use)
		}
		ws, err := a.workspace(pos[0])
		if err != nil {
			return err
		}
		var res struct {
			Bots []bot `json:"bots"`
		}
		if err := a.call("GET", fmt.Sprintf("/workspaces/%d/bots", ws.ID), nil, &res); err != nil {
			return err
		}
		if a.json {
			a.emit(res)
			return nil
		}
		for _, b := range res.Bots {
			hook := "no webhook"
			if b.WebhookURL != nil {
				hook = *b.WebhookURL
			}
			var cmds []string
			for _, c := range b.Commands {
				cmds = append(cmds, "/"+c.Command)
			}
			fmt.Fprintf(a.out, "%6d  @%-16s %s  %s\n", b.ID, b.Username, hook, strings.Join(cmds, " "))
		}
	case "create":
		var name, webhook string
		var cmds multi
		pos, err := a.flags("bot create", args[1:], func(fs *flag.FlagSet) {
			fs.StringVar(&name, "name", "", "display name")
			fs.StringVar(&webhook, "webhook", "", "URL that receives messages and commands")
			fs.Var(&cmds, "command", "slash command as name:description (repeatable)")
		})
		if err != nil {
			return err
		}
		if len(pos) != 2 {
			return errors.New(use)
		}
		ws, err := a.workspace(pos[0])
		if err != nil {
			return err
		}
		req := map[string]any{"username": pos[1], "display_name": name}
		if webhook != "" {
			req["webhook_url"] = webhook
		}
		req["commands"] = commandList(cmds)
		var res struct {
			bot
			Token         string `json:"token"`
			WebhookSecret string `json:"webhook_secret"`
		}
		if err := a.call("POST", fmt.Sprintf("/workspaces/%d/bots", ws.ID), req, &res); err != nil {
			return err
		}
		if a.json {
			a.emit(res)
			return nil
		}
		fmt.Fprintf(a.out, "Created @%s in %s. Add it to channels to let it read and post there.\n"+
			"These are shown once:\n  token:          %s\n  webhook secret: %s\n", res.Username, ws.Name, res.Token, res.WebhookSecret)
	case "update":
		var name, webhook string
		var cmds multi
		var clear bool
		pos, err := a.flags("bot update", args[1:], func(fs *flag.FlagSet) {
			fs.StringVar(&name, "name", "", "new display name")
			fs.StringVar(&webhook, "webhook", "", "new webhook URL")
			fs.Var(&cmds, "command", "replace the slash commands with these, as name:description (repeatable)")
			fs.BoolVar(&clear, "no-commands", false, "remove all slash commands")
		})
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return errors.New(use)
		}
		req := map[string]any{}
		if name != "" {
			req["display_name"] = name
		}
		if webhook != "" {
			req["webhook_url"] = webhook
		}
		if len(cmds) > 0 || clear {
			req["commands"] = commandList(cmds)
		}
		var res bot
		if err := a.call("PATCH", "/bots/"+pos[0], req, &res); err != nil {
			return err
		}
		if a.json {
			a.emit(res)
		} else {
			fmt.Fprintf(a.out, "Updated @%s.\n", res.Username)
		}
	case "add":
		pos, err := a.flags("bot add", args[1:], nil)
		if err != nil {
			return err
		}
		if len(pos) < 2 {
			return errors.New(use)
		}
		username := strings.TrimPrefix(pos[0], "@")
		for _, ref := range pos[1:] {
			c, err := a.resolve(ref)
			if err != nil {
				return err
			}
			if err := a.call("POST", fmt.Sprintf("/conversations/%d/members", c.ID), map[string]string{"username": username}, nil); err != nil {
				return err
			}
			if !a.json {
				fmt.Fprintf(a.out, "Added @%s to %s.\n", username, ref)
			}
		}
	case "delete", "reset":
		pos, err := a.flags("bot "+args[0], args[1:], nil)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return errors.New(use)
		}
		if args[0] == "delete" {
			if err := a.call("DELETE", "/bots/"+pos[0], nil, nil); err != nil {
				return err
			}
			if !a.json {
				fmt.Fprintln(a.out, "Deleted.")
			}
			return nil
		}
		var res struct {
			Token         string `json:"token"`
			WebhookSecret string `json:"webhook_secret"`
		}
		if err := a.call("POST", "/bots/"+pos[0]+"/credentials", nil, &res); err != nil {
			return err
		}
		if a.json {
			a.emit(res)
		} else {
			fmt.Fprintf(a.out, "Old token revoked. New credentials (shown once):\n  token:          %s\n  webhook secret: %s\n", res.Token, res.WebhookSecret)
		}
	default:
		return errors.New(use)
	}
	return nil
}

// commandList turns name:description flags into the API's command objects.
func commandList(cmds []string) []map[string]string {
	list := []map[string]string{}
	for _, c := range cmds {
		n, d, _ := strings.Cut(c, ":")
		list = append(list, map[string]string{"command": strings.TrimSpace(n), "description": strings.TrimSpace(d)})
	}
	return list
}
