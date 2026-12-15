package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/1984vc/1984-stache/internal/auth"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/history"
	"github.com/1984vc/1984-stache/internal/server"
	"github.com/1984vc/1984-stache/internal/state"
	"github.com/1984vc/1984-stache/internal/store"
)

func main() {
	cfg, err := config.FromEnv()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	args := os.Args[1:]
	if len(args) > 0 && args[0] == "token" {
		runTokenCmd(cfg, args[1:])
		return
	}
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}

	fs := flag.NewFlagSet("stache", flag.ExitOnError)
	fs.StringVar(&cfg.Listen, "listen", cfg.Listen, "HTTP listen address (default loopback)")
	contentListen := os.Getenv("STACHE_CONTENT_LISTEN")
	fs.StringVar(&contentListen, "content-listen", contentListen, "optional separate HTTP listen address for content host")
	fs.StringVar(&cfg.DataDir, "data", cfg.DataDir, "root data directory")
	fs.StringVar(&cfg.PublicOrigin, "public-origin", cfg.PublicOrigin, "shell public origin")
	fs.StringVar(&cfg.ContentOrigin, "content-origin", cfg.ContentOrigin, "content public origin")
	fs.BoolVar(&cfg.DevMode, "dev", cfg.DevMode, "enable development mode (/dev/login)")
	fs.StringVar(&cfg.AdminToken, "admin-token", cfg.AdminToken, "static bearer token granting admin access (local testing only; env STACHE_ADMIN_TOKEN)")
	_ = fs.Parse(args)

	if err := cfg.Validate(); err != nil {
		log.Fatalf("config: %v", err)
	}
	if cfg.AdminToken != "" {
		log.Printf("WARNING: static admin bearer token enabled (testing only; unset STACHE_ADMIN_TOKEN / -admin-token in production)")
	}

	st, err := store.New(cfg.DataDir)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	authStore, err := auth.Open(filepath.Join(st.Root(), ".stache", "app.db"), cfg.SessionSecret)
	if err != nil {
		log.Fatalf("auth db: %v", err)
	}
	defer authStore.Close()

	stateCache := state.NewCache()
	srv := server.New(cfg, st, stateCache, auth.NewHandler(cfg, authStore))
	defer srv.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if os.Getenv("STACHE_GIT_HISTORY") != "0" {
		if hist, err := history.Open(st.Root()); err != nil {
			log.Printf("git history init warning: %v", err)
		} else if hist.Enabled() {
			srv.SetHistory(hist)
			hist.StartAutoCommit(ctx, 60*time.Second)
		}
	}

	var handler http.Handler = srv
	if contentListen != "" {
		handler = srv.ShellHandler()
	}
	httpServer := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	var contentServer *http.Server
	if contentListen != "" {
		contentServer = &http.Server{
			Addr:              contentListen,
			Handler:           srv.ContentHandler(),
			ReadHeaderTimeout: 10 * time.Second,
		}
	}

	go func() {
		log.Printf("stache listening on http://%s (public=%s content=%s data=%s)",
			cfg.Listen, cfg.PublicOrigin, cfg.ContentOrigin, st.Root())
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()
	if contentServer != nil {
		go func() {
			log.Printf("stache content listener on http://%s", contentListen)
			if err := contentServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Fatalf("content listen: %v", err)
			}
		}()
	}

	<-ctx.Done()
	log.Printf("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown error: %v", err)
	}
	if contentServer != nil {
		if err := contentServer.Shutdown(shutdownCtx); err != nil {
			log.Printf("content shutdown error: %v", err)
		}
	}
}

func runTokenCmd(cfg config.Config, args []string) {
	if len(args) == 0 || args[0] != "create" {
		log.Fatalf("usage: stache token create --email <email> [--name <name>] [--data <dir>]")
	}
	fs := flag.NewFlagSet("token create", flag.ExitOnError)
	email := fs.String("email", "", "token owner email")
	name := fs.String("name", "bootstrap", "token label")
	dataDir := fs.String("data", cfg.DataDir, "root data directory")
	_ = fs.Parse(args[1:])
	if *email == "" {
		log.Fatalf("--email is required")
	}
	abs, err := filepath.Abs(*dataDir)
	if err != nil {
		log.Fatalf("data dir: %v", err)
	}
	authStore, err := auth.Open(filepath.Join(abs, ".stache", "app.db"), cfg.SessionSecret)
	if err != nil {
		log.Fatalf("auth db: %v", err)
	}
	defer authStore.Close()
	raw, _, err := authStore.CreateToken(context.Background(), *name, auth.Principal{
		Email: *email,
		Name:  *email,
		Sub:   "cli:" + *email,
	}, "full", 0)
	if err != nil {
		log.Fatalf("create token: %v", err)
	}
	fmt.Println(raw)
}
