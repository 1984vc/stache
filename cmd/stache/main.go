package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/1984vc/1984-stache/internal/auth"
	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/server"
	"github.com/1984vc/1984-stache/internal/state"
	"github.com/1984vc/1984-stache/internal/version"
)

func main() {
	cfg, err := config.FromEnv()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "version" || args[0] == "--version" || args[0] == "-version") {
		fmt.Println(version.Version)
		return
	}
	if len(args) > 0 && args[0] == "token" {
		runTokenCmd(cfg, args[1:])
		return
	}
	if len(args) > 0 && args[0] == "bucket" {
		runBucketCmd(cfg, args[1:])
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

	historyEnabled := os.Getenv("STACHE_GIT_HISTORY") != "0"
	bm, err := buckets.New(cfg.DataDir, historyEnabled)
	if err != nil {
		log.Fatalf("buckets: %v", err)
	}
	authStore, err := auth.Open(filepath.Join(bm.Root(), ".stache", "app.db"), cfg.SessionSecret)
	if err != nil {
		log.Fatalf("auth db: %v", err)
	}
	defer authStore.Close()

	stateCache := state.NewCache()
	srv := server.New(cfg, bm, stateCache, auth.NewHandler(cfg, authStore))
	defer srv.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if historyEnabled {
		bm.StartAutoCommit(ctx, 60*time.Second)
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
			cfg.Listen, cfg.PublicOrigin, cfg.ContentOrigin, bm.Root())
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
	// Close SSE watch streams and collab/state handles before Shutdown waits for
	// active connections to drain.
	srv.Close()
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
		log.Fatalf("usage: stache token create --email <email> [--name <name>] [--scope full|read] [--bucket <slug>] [--prefix /crm] [--days <n>] [--data <dir>]")
	}
	fs := flag.NewFlagSet("token create", flag.ExitOnError)
	email := fs.String("email", "", "token owner email")
	name := fs.String("name", "bootstrap", "token label")
	scope := fs.String("scope", "full", "token scope: full or read")
	bucket := fs.String("bucket", "", "optional bucket restriction")
	prefix := fs.String("prefix", "", "optional path prefix restriction (requires --bucket), e.g. /crm")
	days := fs.Int("days", 0, "optional expiry in days (0 = no expiry)")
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
	var ttl time.Duration
	if *days > 0 {
		ttl = time.Duration(*days) * 24 * time.Hour
	}
	raw, _, err := authStore.CreateTokenScoped(context.Background(), *name, auth.Principal{
		Email: *email,
		Name:  *email,
		Sub:   "cli:" + *email,
	}, *scope, *bucket, *prefix, ttl)
	if err != nil {
		log.Fatalf("create token: %v", err)
	}
	fmt.Println(raw)
}

func runBucketCmd(cfg config.Config, args []string) {
	if len(args) == 0 {
		log.Fatalf("usage: stache bucket <create|list> ...")
	}
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("bucket create", flag.ExitOnError)
		slug := fs.String("slug", "", "bucket slug (e.g. team)")
		title := fs.String("title", "", "display title (e.g. Team)")
		description := fs.String("description", "", "description")
		admins := fs.String("admins", "", "comma-separated admin emails/globs")
		roles := fs.String("roles", "", "comma-separated admin roles")
		dataDir := fs.String("data", cfg.DataDir, "root data directory")
		_ = fs.Parse(args[1:])
		if *slug == "" {
			log.Fatalf("--slug is required")
		}
		abs, err := filepath.Abs(*dataDir)
		if err != nil {
			log.Fatalf("data dir: %v", err)
		}
		bm, err := buckets.New(abs, os.Getenv("STACHE_GIT_HISTORY") != "0")
		if err != nil {
			log.Fatalf("buckets: %v", err)
		}
		adminList := splitList(*admins)
		roleList := splitList(*roles)
		if len(adminList) == 0 && len(roleList) == 0 {
			log.Fatalf("at least one --admins or --roles value is required")
		}
		b, err := bm.Create(buckets.CreateInput{
			Slug:        *slug,
			Title:       *title,
			Description: *description,
			Admins:      &buckets.Admins{Emails: adminList, Roles: roleList},
		}, "")
		if err != nil {
			log.Fatalf("create bucket: %v", err)
		}
		raw, _ := json.MarshalIndent(b.Meta, "", "  ")
		fmt.Println(string(raw))
	case "list":
		fs := flag.NewFlagSet("bucket list", flag.ExitOnError)
		dataDir := fs.String("data", cfg.DataDir, "root data directory")
		_ = fs.Parse(args[1:])
		abs, err := filepath.Abs(*dataDir)
		if err != nil {
			log.Fatalf("data dir: %v", err)
		}
		bm, err := buckets.New(abs, false)
		if err != nil {
			log.Fatalf("buckets: %v", err)
		}
		for _, b := range bm.List() {
			fmt.Printf("%s\t%s\tadmins=%s roles=%s\n", b.Slug, b.Title, strings.Join(b.Admins.Emails, ","), strings.Join(b.Admins.Roles, ","))
		}
	default:
		log.Fatalf("usage: stache bucket <create|list> ...")
	}
}

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}
