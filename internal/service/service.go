// Package service は EMLauncher の業務処理 (アプリ, パッケージ, アップロード, インストール,
// コメント, ゲストパス, ユーザ) をまとめたもの. HTTP には依存しない.
//
// DB の行は sqlc が生成した型 (internal/db) のまま扱う. 複数の行を変更する処理はトランザクションで行い,
// アプリのパッケージ・タグ・コメント・オーナーを変更するときはアプリの行をロック (SELECT ... FOR UPDATE)
// して直列化する (PHP 版と同じ).
package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/KLab/emlauncher-go/internal/cache"
	"github.com/KLab/emlauncher-go/internal/config"
	"github.com/KLab/emlauncher-go/internal/db"
	"github.com/KLab/emlauncher-go/internal/mailer"
	"github.com/KLab/emlauncher-go/internal/pkgfile"
	"github.com/KLab/emlauncher-go/internal/storage"
)

// 処理の結果を表すエラー. 呼び出し側 (HTTP) はこれを見てステータスを決める.
var (
	ErrNotFound  = errors.New("not found")
	ErrForbidden = errors.New("forbidden")
)

// InvalidError は入力の誤り (アップロードされたファイルが壊れているなど).
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

func invalidf(format string, args ...any) error {
	return &InvalidError{Msg: fmt.Sprintf(format, args...)}
}

// Mailer はメールの送信. 実装は mailer.Sendmail.
type Mailer interface {
	Send(ctx context.Context, m mailer.Message) error
}

type Service struct {
	db         *sql.DB
	q          *db.Queries
	storage    storage.Storage
	cache      *cache.Cache
	mailer     Mailer
	bundletool *pkgfile.Bundletool
	cfg        *config.Config
	log        *slog.Logger
	now        func() time.Time
}

// New は Service を作る. db は Close で閉じる.
func New(sqlDB *sql.DB, st storage.Storage, c *cache.Cache, m Mailer, bt *pkgfile.Bundletool, cfg *config.Config, log *slog.Logger) *Service {
	return &Service{
		db:         sqlDB,
		q:          db.New(sqlDB),
		storage:    st,
		cache:      c,
		mailer:     m,
		bundletool: bt,
		cfg:        cfg,
		log:        log,
		now:        time.Now,
	}
}

// Close は DB の接続を閉じる.
func (s *Service) Close() error { return s.db.Close() }

// Ping は DB に繋がるか確かめる.
func (s *Service) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// LocalStorage は保存先がローカルディスクならそれを返す (EMLauncher が配信する場合に使う).
func (s *Service) LocalStorage() (*storage.Local, bool) {
	l, ok := s.storage.(*storage.Local)
	return l, ok
}

// KeystoreInfo は AAB の署名に使うキーストアの情報 (keytool -list -v の出力).
func (s *Service) KeystoreInfo(ctx context.Context) (string, error) {
	return s.bundletool.KeystoreInfo(ctx)
}

// Now は DB に書く現在時刻 (設定の TZ, 秒単位).
// DATETIME は小数部を丸めて保存するので, あらかじめ切り捨てておく.
func (s *Service) Now() time.Time {
	return s.now().In(s.cfg.Location).Truncate(time.Second)
}

// TimeFormat は DB の DATETIME と同じ表記 (API の JSON や画面に出す).
const TimeFormat = "2006-01-02 15:04:05"

// FormatTime は t を設定の TZ で TimeFormat にする.
func (s *Service) FormatTime(t time.Time) string {
	return t.In(s.cfg.Location).Format(TimeFormat)
}

// ParseTime は設定の TZ の TimeFormat の文字列を読む.
func (s *Service) ParseTime(v string) (time.Time, error) {
	return time.ParseInLocation(TimeFormat, v, s.cfg.Location)
}

// Queries は読み取り用のクエリ. 変更は Service のメソッドで行う.
func (s *Service) Queries() *db.Queries { return s.q }

// inTx は fn をトランザクションの中で実行する. fn がエラーを返したらロールバックする.
func (s *Service) inTx(ctx context.Context, fn func(q *db.Queries) error) error {
	return s.inTxWithLockTimeout(ctx, 0, fn)
}

// inUploadTx はアップロード用のトランザクション. 設定 upload_lock_wait_timeout があれば,
// その間だけロック待ちのタイムアウトを変える (大きなファイルを並列にアップロードする場合).
func (s *Service) inUploadTx(ctx context.Context, fn func(q *db.Queries) error) error {
	return s.inTxWithLockTimeout(ctx, lockWaitSeconds(s.cfg.Database.UploadLockWaitTimeout.Duration), fn)
}

func (s *Service) inTxWithLockTimeout(ctx context.Context, lockWaitTimeout int, fn func(q *db.Queries) error) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if lockWaitTimeout > 0 {
		if _, err := conn.ExecContext(ctx, "SET SESSION innodb_lock_wait_timeout = ?", lockWaitTimeout); err != nil {
			return err
		}
		defer func() {
			// 接続はプールに戻るので元に戻す. 戻せなければ接続を捨てる
			if _, rerr := conn.ExecContext(context.WithoutCancel(ctx), "SET SESSION innodb_lock_wait_timeout = DEFAULT"); rerr != nil {
				conn.Raw(func(any) error { return driver.ErrBadConn })
			}
		}()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// Commit の後の Rollback は何もしない (sql.ErrTxDone). fn が panic しても行ロックと接続を残さない
	defer tx.Rollback()
	if err := fn(db.New(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

// notFound は sql.ErrNoRows を ErrNotFound にする.
func notFound(err error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return err
}

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

// optionalString は nil なら NULL.
func optionalString(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *s, Valid: true}
}

func boolInt(b bool) int8 {
	if b {
		return 1
	}
	return 0
}

// lockWaitSeconds は innodb_lock_wait_timeout に渡す秒数 (切り上げ). 0 なら変えない.
func lockWaitSeconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int((d + time.Second - 1) / time.Second)
}
