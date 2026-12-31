package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"modemlab/internal/apply"
	"modemlab/internal/collector"
	"modemlab/internal/config"
	"modemlab/internal/server"
)

var appVersion = "0.3.3"

func autoDetectWebDir() string {
	assets := filepath.Join("web", "dist")
	candidates := []string{assets}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, assets), filepath.Join(dir, "..", assets))
	}
	for _, c := range candidates {
		if info, err := os.Stat(filepath.Join(c, "index.html")); err == nil && !info.IsDir() {
			if abs, err := filepath.Abs(c); err == nil {
				return abs
			}
			return c
		}
	}
	return ""
}

func main() {
	listenAddr := flag.String("listen", ":8080", "HTTP listen address")
	showVersion := flag.Bool("version", false, "Print version and exit")
	mockMode := flag.Bool("mock", runtime.GOOS != "linux", "Use simulated telemetry and in-memory config")
	readOnly := flag.Bool("readonly", true, "Disable real system writes (dry-run only)")
	noAuth := flag.Bool("no-auth", false, "Disable login authentication (debug only)")
	authPass := flag.String("auth-pass", "", "Override root login password instead of reading /etc/shadow")
	webDir := flag.String("web-dir", "", "Serve web assets directly from disk for live reload")
	flag.Parse()

	if *showVersion {
		fmt.Printf("Modemlab %s\n", appVersion)
		return
	}

	resolvedWebDir := *webDir
	if resolvedWebDir == "" && *mockMode {
		resolvedWebDir = autoDetectWebDir()
	}

	col := collector.New(*mockMode, appVersion)
	sampleCtx, stopSampling := context.WithCancel(context.Background())
	defer stopSampling()
	go col.RunHistory(sampleCtx)
	go col.RunTraffic(sampleCtx)
	store := config.NewStore(*mockMode)
	if !*mockMode && !*readOnly {
		if errs := store.RestorePersistedHardware(); len(errs) > 0 {
			for _, err := range errs {
				log.Printf("boot restore warning: %v", err)
			}
		}
	}
	rb := apply.NewManager(*mockMode, *readOnly)
	srv := server.New(col, store, rb, *mockMode, *readOnly)
	if !*noAuth {
		pass := *authPass
		if pass == "" && *mockMode && runtime.GOOS != "linux" {
			pass = "admin"
			log.Printf("Demo auth enabled with default password 'admin' (override with --auth-pass or --no-auth)")
		}
		srv.SetAuth(server.AuthConfig{
			Enabled:    true,
			StaticPass: pass,
		})
	}
	if resolvedWebDir != "" {
		srv.SetWebDir(resolvedWebDir)
		log.Printf("Live web reload enabled from: %s", resolvedWebDir)
	}

	httpSrv := &http.Server{
		Addr:              *listenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.SetOutput(os.Stdout)
	go func() {
		log.Printf("Modemlab %s listening on %s (mock=%v, readonly=%v, auth=%v)", appVersion, *listenAddr, *mockMode, *readOnly, !*noAuth)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "server error: %v\n", err)
			os.Exit(1)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	stopSampling()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
}
