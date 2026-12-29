// Package apitest starts the real API on a throwaway database for tests.
package apitest

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"meown/server/internal/api"
	"meown/server/internal/blob"
	"meown/server/internal/hub"
	"meown/server/internal/store"
)

// New starts the API on a fresh database created from MEOWN_TEST_DATABASE_URL
// (e.g. the `make db` URL), skipping the test if that isn't set. Tests sign up many users
// from one address, so sign-in rate limits are effectively off.
func New(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	return NewWith(t, api.Options{AllowPrivateWebhooks: true, AuthPerMinute: 100000, AuthBurst: 100000})
}

// NewWith is New with specific options.
func NewWith(t *testing.T, opts api.Options) (*httptest.Server, *store.Store) {
	t.Helper()
	admin := os.Getenv("MEOWN_TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("MEOWN_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("meown_test_%d", rand.Uint32())
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	st, err := store.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := blob.NewDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	a := api.New(st, hub.New(), blobs, []byte("test-secret"), slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
	a.Routes(mux)
	saving, stop := context.WithCancel(ctx)
	saved := make(chan struct{})
	go func() { a.SaveSessions(saving); close(saved) }()
	srv := httptest.NewServer(api.CORS(mux))
	t.Cleanup(func() {
		stop()
		<-saved
		srv.Close()
		st.Close()
		conn.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		conn.Close(ctx)
	})
	return srv, st
}
