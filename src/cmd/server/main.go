// Godoo server — Odoo-shaped startup:
//
//	go run ./cmd/server -c console.conf -d godoo_backend
//
// The -d database is created at boot if missing (Odoo init process),
// then the HTTP server listens on http_port (default 8070).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	_ "godoo/addons/crm"         // compiled-in addon: init registers the module + seed
	_ "godoo/addons/product"     // compiled-in addon: init registers the module + seed
	_ "godoo/addons/simple_task" // compiled-in addon: init registers the module + seed
	_ "godoo/addons/uom"         // compiled-in addon: init registers the module + seed
	"godoo/internal/addons/base"
	"godoo/internal/addons/manual"
	"godoo/internal/addons/web"
	"godoo/internal/assets"
	"godoo/internal/config"
	"godoo/internal/orm"
	"godoo/internal/session"
	"godoo/internal/store"
	"godoo/internal/webroutes"

	"github.com/redis/go-redis/v9"
)

// loggingWriter captures status/byte counts for request logging.
type loggingWriter struct {
	http.ResponseWriter
	status      int
	bytes       int
	wroteHeader bool
}

func (w *loggingWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *loggingWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

// loggingHandler logs every request (method, path, status, bytes,
// duration; DEBUG normally, WARN/ERROR for failures) and recovers
// handler panics into a logged 500 JSON-RPC error instead of a dropped
// connection (which the OWL client surfaces as "Connection lost").
func loggingHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		lw := &loggingWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("panic recovered", "method", r.Method, "path", r.URL.Path,
					"panic", fmt.Sprint(rec), "stack", string(debug.Stack()))
				if !lw.wroteHeader {
					lw.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(lw).Encode(map[string]any{
						"jsonrpc": "2.0", "id": nil,
						"error": map[string]any{"code": 0, "message": "Odoo Server Error",
							"data": map[string]any{"name": "builtins.PanicError", "message": fmt.Sprint(rec)}},
					})
				}
			}
			level := slog.LevelDebug
			if lw.status >= 500 {
				level = slog.LevelError
			} else if lw.status >= 400 {
				level = slog.LevelWarn
			}
			slog.Log(r.Context(), level, "request", "method", r.Method, "path", r.URL.Path,
				"status", lw.status, "bytes", lw.bytes, "duration", time.Since(start).String())
		}()
		next.ServeHTTP(lw, r)
	})
}

func logLevel(s string) slog.Level {
	switch s {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func run() error {
	cfg, err := config.Load(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "godoo:", err)
		fmt.Fprintln(os.Stderr, "usage: godoo -c console.conf -d <dbname> [-p http_port]")
		os.Exit(2)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel(cfg.LogLevel)}))
	slog.SetDefault(logger)
	for _, w := range cfg.Warnings {
		slog.Warn(w)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Mirror Odoo init: ensure the -d database exists, then init schema.
	if err := store.EnsureDatabase(ctx, cfg); err != nil {
		return err
	}
	pool, err := store.InitSchema(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()

	discovered, manifests, err := orm.DiscoverModulesFromRoots(
		[]string{"./addons", "./internal/addons"})
	if err != nil {
		return fmt.Errorf("discover modules: %w", err)
	}
	for _, manifest := range manifests {
		slog.Info("discovered addon", "name", manifest.Name,
			"depends", manifest.Depends, "modules", manifest.Modules)
	}
	pgStore := store.NewPGStore(pool)

	// On-demand enablement: every addon is compiled in, but only the modules
	// recorded as enabled in ir.module.module are composed into the registry.
	// Bootstrap with base alone to reconcile that persisted state, then load
	// the dependency-closed active set.
	bootstrap, err := orm.LoadRegistry(discovered, []string{"base"})
	if err != nil {
		return fmt.Errorf("load bootstrap registry: %w", err)
	}
	enablement, err := orm.ResolveEnablement(orm.NewEnvironmentWithStore(bootstrap, pgStore), discovered)
	if err != nil {
		return fmt.Errorf("resolve module enablement: %w", err)
	}
	for _, name := range enablement.Applied {
		slog.Info("module enabled", "name", name)
	}
	for _, name := range enablement.Removed {
		slog.Info("module disabled", "name", name)
	}
	for _, name := range enablement.Unknown {
		slog.Warn("module recorded in database is not compiled into this build; ignored", "name", name)
	}
	reg, err := orm.LoadRegistry(discovered, enablement.Active)
	if err != nil {
		return fmt.Errorf("load registry: %w", err)
	}
	slog.Info("modules active", "modules", reg.Loaded)
	newEnv := func() *orm.Env { return orm.NewEnvironmentWithStore(reg, pgStore) }
	// Merge persisted manual models/fields into the registry before serving;
	// definitions saved through the UI take effect on the next boot. Skipped
	// while the manual module is disabled: its metadata models are absent then.
	if reg.Models["ir.model.fields"] != nil {
		if n, err := manual.Apply(newEnv()); err != nil {
			return fmt.Errorf("apply manual metadata: %w", err)
		} else if n > 0 {
			slog.Info("manual metadata applied", "definitions", n)
		}
	}
	if err := webroutes.SeedAdmin(newEnv()); err != nil {
		return err
	}
	if err := webroutes.SeedMetadata(newEnv()); err != nil {
		return err
	}
	for _, name := range reg.Loaded {
		seed := orm.SeedFor(name)
		if seed == nil {
			continue
		}
		if err := seed(newEnv()); err != nil {
			return fmt.Errorf("seed module %s: %w", name, err)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":   "ok",
			"database": cfg.DBName,
			"port":     cfg.HTTPPort,
		})
	})

	// Sessions live in Redis (survive server restarts); fail fast if
	// Redis is unreachable rather than silently losing sessions.
	rdb := redis.NewClient(&redis.Options{
		Addr:     fmt.Sprintf("%s:%d", cfg.RedisHost, cfg.RedisPort),
		Password: cfg.RedisPassword,
		DB:       0,
	})
	defer rdb.Close()
	pingCtx, pingCancel := context.WithTimeout(ctx, 5*time.Second)
	pingErr := rdb.Ping(pingCtx).Err()
	pingCancel()
	if pingErr != nil {
		return fmt.Errorf("redis session store unreachable at %s:%d: %w", cfg.RedisHost, cfg.RedisPort, pingErr)
	}
	sessions := session.NewRedisStore(rdb, session.DefaultTTL)

	webSrv, err := webroutes.New(cfg, reg, sessions, newEnv)
	if err != nil {
		return err
	}
	webStaticFS, err := fs.Sub(web.Static, "static")
	if err != nil {
		return err
	}
	baseStaticFS, err := fs.Sub(base.Static, "static")
	if err != nil {
		return err
	}
	realWebDir, realBaseDir := assets.DefaultRealDirs()
	assetProvider, err := assets.NewProviderWithDirs(webStaticFS, baseStaticFS, realWebDir, realBaseDir)
	if err != nil {
		return err
	}
	webSrv.Assets = assetProvider
	for _, bundle := range []struct{ name, kind string }{
		{"web.assets_web", "js"}, {"web.assets_web", "css"},
		{"web.assets_web_print", "css"}, {"web.assets_backend", "js"},
	} {
		start := time.Now()
		var size int
		if bundle.kind == "js" {
			content, err := assetProvider.BundleJS(bundle.name)
			if err != nil {
				return fmt.Errorf("generate bundle %s.js: %w", bundle.name, err)
			}
			size = len(content)
		} else {
			content, err := assetProvider.BundleCSS(bundle.name)
			if err != nil {
				return fmt.Errorf("generate bundle %s.css: %w", bundle.name, err)
			}
			size = len(content)
		}
		slog.Info("asset bundle generated", "bundle", bundle.name+"."+bundle.kind, "bytes", size, "duration", time.Since(start).String())
	}
	webSrv.BeginTx = func() (*orm.Env, func() error, func() error, error) {
		txStore, commit, rollback, err := pgStore.BeginTx(context.Background())
		if err != nil {
			return nil, nil, nil, err
		}
		return orm.NewEnvironmentWithStore(reg, txStore), commit, rollback, nil
	}
	webSrv.Register(mux)

	srv := &http.Server{
		Addr:    fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler: loggingHandler(mux),
	}
	errCh := make(chan error, 1)
	go func() {
		slog.Info("godoo listening", "addr", srv.Addr, "db", cfg.DBName, "config", cfg.ConfigPath)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		slog.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "godoo:", err)
		os.Exit(1)
	}
}
