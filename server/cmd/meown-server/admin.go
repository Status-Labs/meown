package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"

	"meown/server/internal/store"
)

// admin runs one-off commands against the database in MEOWN_DATABASE_URL:
//
//	meown-server adduser <username> [display name]   password from MEOWN_PASSWORD or stdin
//	meown-server version
//
// adduser is how the first account is made on a server with MEOWN_SIGNUP=invite or closed.
func admin(args []string) error {
	switch args[0] {
	case "version":
		fmt.Println(version)
		return nil
	case "adduser":
	default:
		return fmt.Errorf("unknown command %q (commands: adduser <username> [display name], version)", args[0])
	}
	if len(args) < 2 {
		return errors.New("usage: meown-server adduser <username> [display name]")
	}
	username := strings.ToLower(args[1])
	if !regexp.MustCompile(`^[a-z0-9_]{2,32}$`).MatchString(username) {
		return errors.New("username must be 2-32 characters: a-z, 0-9, _")
	}
	display := strings.TrimSpace(strings.Join(args[2:], " "))
	if display == "" {
		display = username
	}
	password := os.Getenv("MEOWN_PASSWORD")
	if password == "" {
		fmt.Fprint(os.Stderr, "password: ")
		if term.IsTerminal(int(os.Stdin.Fd())) {
			b, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			if err != nil {
				return err
			}
			password = string(b)
		} else {
			line, err := bufio.NewReader(os.Stdin).ReadString('\n')
			if err != nil && line == "" {
				return errors.New("no password given")
			}
			password = strings.TrimRight(line, "\r\n")
		}
	}
	if n := len(password); n < 8 || n > 72 {
		return errors.New("password must be 8-72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, err := store.Open(ctx, env("MEOWN_DATABASE_URL", "postgres://meown:meown@localhost:55440/meown?sslmode=disable"))
	if err != nil {
		return err
	}
	defer st.Close()
	u, err := st.CreateUser(ctx, username, display, string(hash))
	if errors.Is(err, store.ErrConflict) {
		return fmt.Errorf("username %q is taken", username)
	}
	if err != nil {
		return err
	}
	fmt.Printf("Created @%s (id %d). Sign in, then create a workspace and invite people.\n", u.Username, u.ID)
	return nil
}
