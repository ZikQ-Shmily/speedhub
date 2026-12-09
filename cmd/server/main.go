package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"openwrt-speedhub/internal/hub"
	"openwrt-speedhub/internal/server"
	"openwrt-speedhub/internal/store"
)

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envIntOrDefault(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func main() {
	dbPath := envOrDefault("DB_PATH", "/data/speedhub.db")
	dataDir := envOrDefault("DATA_DIR", filepath.Dir(dbPath))
	adminPass := envOrDefault("ADMIN_PASS", "admin123")
	if adminPass == "admin123" {
		log.Println("[warn] 正在使用默认管理密码 admin123，公网 VPS 部署请务必通过环境变量 ADMIN_PASS 修改为强密码！")
	}

	cfg := server.Config{
		ListenAddr:        envOrDefault("LISTEN_ADDR", ":8080"),
		DBPath:            dbPath,
		DataDir:           dataDir,
		AgentsDir:         envOrDefault("AGENTS_DIR", "/app/agents"),
		AdminUser:         envOrDefault("ADMIN_USER", "admin"),
		AdminPass:         adminPass,
		PublicURL:         os.Getenv("PUBLIC_URL"),
		SessionSecret:     os.Getenv("SESSION_SECRET"),
		DataRetentionDays: envIntOrDefault("DATA_RETENTION_DAYS", 90),
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("[fatal] open store failed: %v", err)
	}
	defer st.Close()

	if err := st.MarkAllNodesOffline(); err != nil {
		log.Printf("[warn] reset node status failed: %v", err)
	}

	h := hub.New(st)
	srv, err := server.New(cfg, st, h)
	if err != nil {
		log.Fatalf("[fatal] init server failed: %v", err)
	}

	// Background retention cleanup every 24h
	stopCleanup := make(chan struct{})
	if cfg.DataRetentionDays > 0 {
		go func() {
			ticker := time.NewTicker(24 * time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					if err := st.CleanupOldResults(cfg.DataRetentionDays); err != nil {
						log.Printf("[warn] cleanup old results failed: %v", err)
					}
				case <-stopCleanup:
					return
				}
			}
		}()
	}

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	go func() {
		log.Printf("[server] OpenWrt SpeedHub listening on %s (db=%s, agents=%s)", cfg.ListenAddr, cfg.DBPath, cfg.AgentsDir)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[fatal] http listen error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	log.Println("[server] shutting down gracefully...")
	close(stopCleanup)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}
