// Command meown-server runs the Meown API and, optionally, serves the built web client.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"meown/server/internal/api"
	"meown/server/internal/blob"
	"meown/server/internal/hub"
	"meown/server/internal/store"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if len(os.Args) > 1 {
		if err := admin(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "meown-server:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbURL := env("MEOWN_DATABASE_URL", "postgres://meown:meown@localhost:55440/meown?sslmode=disable")
	addr := env("MEOWN_ADDR", ":8080")
	webDir := os.Getenv("MEOWN_WEB_DIR")
	// Uploaded files and the link-signing secret live here.
	dataDir := env("MEOWN_DATA_DIR", "data")

	st, err := store.Open(ctx, dbURL)
	if err != nil {
		return err
	}
	defer st.Close()

	blobs, err := openBlobs(dataDir)
	if err != nil {
		return err
	}
	secret, err := loadSecret(dataDir)
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	opts := api.Options{
		AllowPrivateWebhooks: os.Getenv("MEOWN_WEBHOOK_ALLOW_PRIVATE") == "1",
		NoLinkPreviews:       os.Getenv("MEOWN_LINK_PREVIEWS") == "0",
		Signup:               env("MEOWN_SIGNUP", api.SignupOpen),
		TrustProxy:           os.Getenv("MEOWN_TRUST_PROXY") == "1",
		RunnerToken:          os.Getenv("MEOWN_RUNNER_TOKEN"),
	}
	if n := len(opts.RunnerToken); n > 0 && n < 32 {
		return errors.New("MEOWN_RUNNER_TOKEN must be at least 32 characters, e.g. from: openssl rand -hex 32")
	}
	opts.AuthPerMinute, _ = strconv.Atoi(os.Getenv("MEOWN_AUTH_PER_MINUTE"))
	opts.AuthBurst = opts.AuthPerMinute
	switch opts.Signup {
	case api.SignupOpen, api.SignupInvite, api.SignupClosed:
	default:
		return fmt.Errorf("MEOWN_SIGNUP must be open, invite or closed, not %q", opts.Signup)
	}
	a := api.New(st, hub.New(), blobs, secret, log, opts)
	a.Routes(mux)
	go a.Janitor(ctx)
	go a.WatchAgentTasks(ctx)
	go a.SaveSessions(ctx)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	// readyz also checks the database, for deploy health checks and uptime monitors.
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := st.Ping(ctx); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintf(w, "ok %s\n", version)
	})
	if webDir != "" {
		mux.Handle("/", spa(webDir))
	}

	srv := &http.Server{Addr: addr, Handler: api.CORS(mux), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	log.Info("listening", "addr", addr, "web", webDir, "data", dataDir, "version", version, "signup", opts.Signup, "files", blobKind)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

var blobKind = "disk"

// openBlobs stores files in an S3-compatible bucket (Tigris) when MEOWN_S3_BUCKET is set,
// otherwise on disk under dataDir/files.
func openBlobs(dataDir string) (blob.Store, error) {
	bucket := os.Getenv("MEOWN_S3_BUCKET")
	if bucket == "" {
		return blob.NewDisk(filepath.Join(dataDir, "files"))
	}
	blobKind = "s3:" + bucket
	return blob.NewS3(blob.S3Config{
		Endpoint:  env("MEOWN_S3_ENDPOINT", "https://t3.storage.dev"),
		Bucket:    bucket,
		Region:    env("MEOWN_S3_REGION", "auto"),
		AccessKey: firstEnv("MEOWN_S3_ACCESS_KEY_ID", "AWS_ACCESS_KEY_ID"),
		SecretKey: firstEnv("MEOWN_S3_SECRET_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY"),
		Prefix:    os.Getenv("MEOWN_S3_PREFIX"),
		PathStyle: os.Getenv("MEOWN_S3_PATH_STYLE") == "1",
	})
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// loadSecret returns MEOWN_SECRET, or a random secret kept in dataDir/secret.
// It signs file links, so it must stay the same across restarts and instances.
func loadSecret(dataDir string) ([]byte, error) {
	if v := os.Getenv("MEOWN_SECRET"); v != "" {
		return []byte(v), nil
	}
	p := filepath.Join(dataDir, "secret")
	if b, err := os.ReadFile(p); err == nil && len(b) >= 32 {
		return b, nil
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	secret := []byte(hex.EncodeToString(b))
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, err
	}
	return secret, os.WriteFile(p, secret, 0o600)
}

// spa serves static files, falling back to index.html for client-side routes.
func spa(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := filepath.Join(dir, filepath.Clean("/"+r.URL.Path))
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, filepath.Join(dir, "index.html"))
			return
		}
		// Trunk fingerprints asset names, so they can be cached forever.
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		// Serve precompressed .gz files (made by `make web`) when the browser accepts gzip.
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			if _, err := os.Stat(p + ".gz"); err == nil {
				if ct := mime.TypeByExtension(filepath.Ext(p)); ct != "" {
					w.Header().Set("Content-Type", ct)
				}
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Vary", "Accept-Encoding")
				http.ServeFile(w, r, p+".gz")
				return
			}
		}
		files.ServeHTTP(w, r)
	})
}
