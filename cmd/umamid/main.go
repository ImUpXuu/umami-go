// Command umamid is the umami-go server: a Go reimplementation of the umami REST
// API that speaks the same wire format as umami v3.5.0.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"net/http/pprof" //nolint:gosec // registered behind UMAMI_PPROF
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/umami-go/umami/internal/config"
	"github.com/umami-go/umami/internal/db"
	"github.com/umami-go/umami/internal/frontend"
	"github.com/umami-go/umami/internal/httpapi"
	"github.com/umami-go/umami/internal/httpx"
)

// version matches the reference release the API is compatible with.
const version = "3.5.0"

func main() {
	httpx.SetupLogging()
	_ = pprof.Index
	var (
		migrateOnly = flag.Bool("migrate", false, "apply migrations and exit")
		addr        = flag.String("addr", "", "listen address (default :$PORT or :3000)")
	)
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if os.Getenv("CLICKHOUSE_URL") != "" {
		log.Fatal("CLICKHOUSE_URL is not supported by umami-go v1: only the Postgres backend is implemented")
	}

	ctx := context.Background()
	database, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer database.Close()

	if cfg.MigrateOnStart || *migrateOnly {
		if err := database.Migrate(ctx); err != nil {
			log.Fatalf("migrate: %v", err)
		}
	}
	if *migrateOnly {
		return
	}

	openapiJSON, err := os.ReadFile(openapiPath())
	if err != nil {
		log.Printf("warning: cannot read openapi.json (%v); /openapi.json will 404", err)
		openapiJSON = nil
	}

	// Container mode: START_FRONTEND=1 makes the Go binary spawn the Next
	// standalone as a child on a loopback port, so the image needs a single
	// entrypoint (and both processes share the container's TZ).
	var frontendCmd *exec.Cmd
	if os.Getenv("START_FRONTEND") == "1" {
		port := os.Getenv("FRONTEND_PORT")
		if port == "" {
			port = "3001"
		}
		root := cfg.FrontendRoot
		if root == "" {
			root = "/app"
		}
		cmd, err := startFrontend(root, port)
		if err != nil {
			log.Fatalf("frontend: %v", err)
		}
		frontendCmd = cmd
		if cfg.FrontendURL == "" {
			cfg.FrontendURL = "http://127.0.0.1:" + port
		}
	}

	server := httpapi.NewServer(cfg, database, openapiJSON)
	if cfg.FrontendURL != "" {
		frontend, err := frontend.New(cfg.FrontendURL, cfg.FrontendRoot, cfg.BasePath)
		if err != nil {
			log.Fatalf("frontend: %v", err)
		}
		server.Frontend = frontend
		log.Printf("proxying pages to %s", cfg.FrontendURL)
	}

	listenAddr := *addr
	if listenAddr == "" {
		port := os.Getenv("PORT")
		if port == "" {
			port = "3000"
		}
		listenAddr = ":" + port
	}

	// Profiling endpoint: enabled only with UMAMI_PPROF=1 (development and
	// load-test builds). It never ships enabled in production compose.
	if os.Getenv("UMAMI_PPROF") == "1" {
		go func() {
			log.Printf("pprof listening on 127.0.0.1:6060")
			_ = http.ListenAndServe("127.0.0.1:6060", http.DefaultServeMux)
		}()
	}

	httpServer := &http.Server{
		Addr:              listenAddr,
		Handler:           server.Router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("umami-go %s listening on %s", version, listenAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	// Graceful shutdown: stop accepting, let in-flight requests (a replay
	// upload or a dashboard query can run for seconds) finish, then close the
	// pool. The timeout bounds a hung handler.
	server.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	if frontendCmd != nil && frontendCmd.Process != nil {
		_ = frontendCmd.Process.Signal(syscall.SIGTERM)
		_, _ = frontendCmd.Process.Wait()
	}
	database.Close()
	log.Printf("stopped")
}

// openapiPath resolves the vendored spec next to the repository checkout or the
// installed binary.
func openapiPath() string {
	candidates := []string{"openapi/openapi.json", "/app/openapi/openapi.json"}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return candidates[0]
}
