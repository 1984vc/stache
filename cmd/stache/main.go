package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/1984vc/1984-stache/internal/config"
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
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}
	fs := flag.NewFlagSet("stache", flag.ExitOnError)
	fs.StringVar(&cfg.Listen, "listen", cfg.Listen, "HTTP listen address (default loopback)")
	fs.StringVar(&cfg.DataDir, "data", cfg.DataDir, "root data directory")
	fs.StringVar(&cfg.PublicOrigin, "public-origin", cfg.PublicOrigin, "shell public origin")
	fs.StringVar(&cfg.ContentOrigin, "content-origin", cfg.ContentOrigin, "content public origin")
	fs.BoolVar(&cfg.DevMode, "dev", cfg.DevMode, "enable development mode (/dev/login)")
	_ = fs.Parse(args)

	if err := cfg.Validate(); err != nil {
		log.Fatalf("config: %v", err)
	}

	st, err := store.New(cfg.DataDir)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	stateCache := state.NewCache()
	srv := server.New(cfg, st, stateCache)
	defer srv.Close()

	httpServer := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("stache listening on http://%s (public=%s content=%s data=%s)",
			cfg.Listen, cfg.PublicOrigin, cfg.ContentOrigin, st.Root())
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown error: %v", err)
	}
}
