// emlauncher は EMLauncher の HTTP サーバ.
//
//	emlauncher -config /etc/emlauncher/config.toml
//
// SIGHUP で無停止の再起動を行う. 新しいプロセス (設定を読み直す) に待ち受けソケットを引き継ぎ,
// 古いプロセスは処理中のリクエスト (長いアップロードを含む) を終えてから終了する. 新しいプロセスが
// 起動できなければ古いプロセスが動き続ける. SIGTERM / SIGINT では処理中のリクエストを終えてから終了する.
// PID ファイルと, 処理中のリクエストを待つ時間は設定 (server.pid_file, server.drain_timeout) で指定する.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata" // TZ のデータが無い環境でも timezone を読めるように

	"github.com/cloudflare/tableflip"

	"github.com/KLab/emlauncher-go/internal/bootstrap"
	"github.com/KLab/emlauncher-go/internal/config"
	"github.com/KLab/emlauncher-go/internal/service"
	"github.com/KLab/emlauncher-go/internal/web"
)

func main() {
	configPath := flag.String("config", "/etc/emlauncher/config.toml", "設定ファイル")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(*configPath, log); err != nil {
		log.Error("exit", "err", err)
		os.Exit(1)
	}
}

func run(configPath string, log *slog.Logger) error {
	// ここで失敗すると (設定の誤りなど), 再起動を指示した古いプロセスが動き続ける.
	// PID ファイルの場所は設定にあるので, 設定を読んでから再起動の準備をする
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if err := checkPIDFileDir(cfg.Server.PIDFile); err != nil {
		return err
	}
	upg, err := tableflip.New(tableflip.Options{PIDFile: cfg.Server.PIDFile})
	if err != nil {
		return err
	}
	defer upg.Stop()
	go handleSignals(upg, log)

	svc, err := bootstrap.NewService(context.Background(), cfg, log)
	if err != nil {
		return err
	}
	defer svc.Close()
	srv, err := newServer(svc, cfg, log)
	if err != nil {
		return err
	}

	ln, err := upg.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.Server.Listen, err)
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	if err := upg.Ready(); err != nil {
		return err
	}
	log.Info("ready", "listen", cfg.Server.Listen, "pid", os.Getpid(), "timezone", cfg.Location.String(),
		"storage", cfg.Storage.Type, "memcache_key_prefix", cfg.Memcache.KeyPrefix)

	select {
	case <-upg.Exit():
	case err := <-serveErr:
		return err
	}

	// 待ち受けを閉じ (新しいプロセスが同じソケットで受け続ける), 処理中のリクエストを待つ
	drain := cfg.Server.DrainTimeout.Duration
	log.Info("shutting down", "pid", os.Getpid(), "drain_timeout", drain)
	ctx := context.Background()
	if drain > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, drain)
		defer cancel()
	}
	if err := srv.Shutdown(ctx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	log.Info("exited", "pid", os.Getpid())
	return nil
}

// handleSignals は SIGHUP で再起動し, SIGTERM / SIGINT で終了の処理を始める.
func handleSignals(upg *tableflip.Upgrader, log *slog.Logger) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	for s := range sig {
		if s != syscall.SIGHUP {
			log.Info("signal received, draining", "signal", s.String())
			upg.Stop()
			return
		}
		log.Info("upgrade requested", "pid", os.Getpid())
		if err := upg.Upgrade(); err != nil {
			log.Error("upgrade failed", "err", err)
			continue
		}
		log.Info("upgrade succeeded, draining", "pid", os.Getpid())
	}
}

func newServer(svc *service.Service, cfg *config.Config, log *slog.Logger) (*http.Server, error) {
	h, err := web.New(svc, cfg, log)
	if err != nil {
		return nil, err
	}
	// DB に繋がらなければ起動しない. 設定の誤りで無停止の再起動をしても, 古いプロセスが動き続ける
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := svc.Ping(ctx); err != nil {
		return nil, fmt.Errorf("database is not reachable: %w", err)
	}
	return &http.Server{
		Handler:           h.Handler(),
		ReadHeaderTimeout: time.Minute,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}, nil
}

// checkPIDFileDir は PID ファイルを書けるか起動時に確かめる (書けないと, 起動の処理の最後
// (待ち受けを始めた後) で失敗するので, その前に分かりやすく止める).
func checkPIDFileDir(path string) error {
	if path == "" {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".emlauncher-pid-check-")
	if err != nil {
		return fmt.Errorf("server.pid_file: cannot write %s (%w). create the directory (systemd: RuntimeDirectory=emlauncher) "+
			"or set pid_file = \"\" in [server] to run without a PID file", path, err)
	}
	f.Close()
	os.Remove(f.Name())
	return nil
}
