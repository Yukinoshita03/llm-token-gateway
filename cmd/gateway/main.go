package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Yukinoshita03/llm-token-gateway/internal/breaker"
	"github.com/Yukinoshita03/llm-token-gateway/internal/handler"
	"github.com/Yukinoshita03/llm-token-gateway/internal/ledger"
	"github.com/Yukinoshita03/llm-token-gateway/internal/middleware"
	"github.com/Yukinoshita03/llm-token-gateway/internal/proxy"
	"github.com/Yukinoshita03/llm-token-gateway/internal/quota"
	"github.com/Yukinoshita03/llm-token-gateway/internal/store"
	"github.com/gin-gonic/gin"
)

func getenv(key string, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
func main() {
	dsn := getenv("MYSQL_DSN", "root:root@tcp(127.0.0.1:3306)/llm_gateway?charset=utf8mb4&parseTime=True&loc=Local")
	addr := getenv("GATEWAY_ADDR", ":8080")
	upstreamURL := getenv("UPSTREAM_URL", "http://127.0.0.1:9000/v1/chat/completions")
	upstreamURLsRaw := getenv("UPSTREAM_URLS", upstreamURL)
	upstreamURLs := strings.Split(upstreamURLsRaw, ",")
	if pprofAddr := getenv("PPROF_ADDR", ""); pprofAddr != "" {
		go func() {
			slog.Info("pprof listening", "addr", pprofAddr)
			if err := http.ListenAndServe(pprofAddr, nil); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Warn("pprof server failed", "err", err)
			}
		}()
	}
	db, err := store.OpenMysql(context.Background(), dsn)
	if err != nil {
		slog.Error("open mysql failed", "err", err)
		os.Exit(1)
	}
	sqlDB, err := db.DB()
	if err != nil {
		slog.Error("unwrap sql.DB failed", "err", err)
		os.Exit(1)
	}
	defer sqlDB.Close()
	repo := store.NewApiKeyRepository(db)
	adminHandler := handler.NewAdminHandler(repo)
	cb := breaker.New(breaker.Config{
		FailureThreshold:  3,
		Cooldown:          15 * time.Second,
		HalfOpenMaxProbes: 1,
	})
	sseProxy := proxy.NewFailoverSSEProxy(upstreamURLs, cb)
	redisAddr := getenv("REDIS_ADDR", "127.0.0.1:6379")
	rdb, err := store.OpenRedis(context.Background(), redisAddr)
	if err != nil {
		slog.Error("open redis failed", "err", err)
		os.Exit(1)
	}
	defer rdb.Close()
	limiter := quota.NewRateLimiter(rdb)
	quotaSvc := quota.NewQuotaService(rdb)
	pricing := quota.Pricing{
		PromptMicroPerToken:     2,
		CompletionMicroPerToken: 5,
	}
	ledgerWorker := ledger.NewWorker(repo, ledger.Config{})
	chatHandler := handler.NewChatHandler(sseProxy, limiter, quotaSvc, pricing, ledgerWorker)

	engine := gin.New()
	engine.Use(middleware.RequestID(), middleware.AccessLog(), middleware.Recovery())
	engine.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	admin := engine.Group("/v1/admin")
	admin.POST("/keys", adminHandler.CreateKey)
	admin.POST("/keys/:id/topup", adminHandler.TopUp)
	admin.PATCH("/keys/:id/status", adminHandler.UpdateStatus)
	admin.GET("/keys/:id/ledger", adminHandler.ListLedger)

	engine.POST("/v1/chat/completions", middleware.APIKeyAuth(repo), chatHandler.ChatCompletions)

	srv := &http.Server{
		Addr:              addr,
		Handler:           engine,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		slog.Info("gateway listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server failed", "err", err)
			os.Exit(1)
		}
	}()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()

	slog.Info("shutting down gateway...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("graceful shutdown failed", "err", err)
	}
	// 等所有 HTTP 请求收尾后，再刷空异步账本队列，最后才由 defer 关闭 MySQL。
	if err := ledgerWorker.Close(shutdownCtx); err != nil {
		slog.Error("ledger worker shutdown failed", "err", err)
	}
}
