// Package bootstrap は設定から DB・ストレージ・memcached・メール・bundletool を用意して
// service.Service を作る. HTTP サーバとバッチで共通.
package bootstrap

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/KLab/emlauncher-go/internal/cache"
	"github.com/KLab/emlauncher-go/internal/config"
	"github.com/KLab/emlauncher-go/internal/mailer"
	"github.com/KLab/emlauncher-go/internal/pkgfile"
	"github.com/KLab/emlauncher-go/internal/service"
	"github.com/KLab/emlauncher-go/internal/storage"
)

// NewService は設定から Service を作る. 使い終わったら Service.Close で DB の接続を閉じる.
// DB には接続しない (起動時に DB へ書き込まないことは移行手順の前提. 繋がるかは Service.Ping で確かめる).
func NewService(ctx context.Context, cfg *config.Config, log *slog.Logger) (*service.Service, error) {
	st, err := newStorage(ctx, cfg, log)
	if err != nil {
		return nil, err
	}
	send, err := mailer.NewSendmail(cfg.Mail.Sendmail)
	if err != nil {
		return nil, err
	}
	db, err := openDB(cfg)
	if err != nil {
		return nil, err
	}
	return service.New(db, st, cache.New(cfg.Memcache.Addr(), cfg.Memcache.KeyPrefix), send, newBundletool(cfg.Android), cfg, log), nil
}

func newStorage(ctx context.Context, cfg *config.Config, log *slog.Logger) (storage.Storage, error) {
	switch cfg.Storage.Type {
	case config.StorageS3:
		s3 := cfg.Storage.S3
		return storage.NewS3(ctx, storage.S3Config{
			Key: s3.AccessKeyID, Secret: s3.SecretAccessKey, Region: s3.Region, Bucket: s3.Bucket,
			BaseURL: s3.Endpoint, ExternalURL: s3.ExternalURL, Logger: log,
		})
	case config.StorageLocal:
		return storage.NewLocal(cfg.Storage.Local.Path, cfg.Storage.Local.URLPrefix), nil
	}
	return nil, fmt.Errorf("unknown storage.type %q", cfg.Storage.Type)
}

func newBundletool(a config.Android) *pkgfile.Bundletool {
	return &pkgfile.Bundletool{
		Java:           a.Java,
		Jar:            a.Bundletool,
		Keystore:       a.Keystore,
		KSPass:         bundletoolPassword(a.KeystorePassword, a.KeystorePasswordFile),
		KeyAlias:       a.KeyAlias,
		KeyPass:        bundletoolPassword(a.KeyPassword, a.KeyPasswordFile),
		AAPT2:          a.AAPT2,
		MaxConcurrency: a.MaxConcurrency,
		Timeout:        a.Timeout.Duration,
	}
}

// bundletoolPassword はパスワードを bundletool の形式 ("pass:..." / "file:...") にする.
func bundletoolPassword(password, file string) string {
	if file != "" {
		return "file:" + file
	}
	return "pass:" + password
}

// openDB は MySQL への接続 (プール) を作る. DATETIME は設定の TZ のローカル時刻として読み書きする.
func openDB(cfg *config.Config) (*sql.DB, error) {
	mc := mysql.NewConfig()
	mc.Net = "tcp"
	mc.Addr = fmt.Sprintf("%s:%d", cfg.Database.Host, cfg.Database.Port)
	mc.User = cfg.Database.User
	mc.Passwd = cfg.Database.Password
	mc.DBName = cfg.Database.Name
	mc.ParseTime = true
	mc.Loc = cfg.Location
	mc.Params = map[string]string{"charset": "utf8mb4"}
	mc.Timeout = 10 * time.Second
	connector, err := mysql.NewConnector(mc)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	// 再起動中は 2 プロセス分になるので max_connections (既定 151) の半分未満にする
	db.SetMaxOpenConns(50)
	db.SetMaxIdleConns(50)                 // go-sql-driver/mysql の推奨 (MaxOpenConns と同じ)
	db.SetConnMaxLifetime(3 * time.Minute) // go-sql-driver/mysql の推奨 (5 分未満)
	return db, nil
}
