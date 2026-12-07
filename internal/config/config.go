// Package config は EMLauncher の設定ファイル (TOML) を読む.
//
// 設定例は config.sample.toml. PHP 版の設定からは tools/export_php_config.php で作れる.
package config

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// 保存先の種類 (storage.type).
const (
	StorageS3    = "s3"
	StorageLocal = "local"
)

type Config struct {
	// Timezone は DB の DATETIME を読み書きするときの TZ. 空なら実行環境の TZ.
	Timezone string `toml:"timezone"`

	Server   Server   `toml:"server"`
	Database Database `toml:"database"`
	Memcache Memcache `toml:"memcache"`
	Session  Session  `toml:"session"`
	Login    Login    `toml:"login"`
	API      API      `toml:"api"`
	Mail     Mail     `toml:"mail"`
	Storage  Storage  `toml:"storage"`
	Package  Package  `toml:"package"`
	Android  Android  `toml:"android"`

	// Location は timezone を読み込んだもの. DB の DATETIME はこの TZ のローカル時刻.
	Location *time.Location `toml:"-"`
}

type Server struct {
	Listen string `toml:"listen"`
	// BaseURL はブラウザから見たサイトの URL ("https://emlauncher.example.com"). 指定すると, メールや
	// リダイレクト, API の応答などの絶対 URL をこれで作る (Host / X-Forwarded-Host ヘッダを使わない).
	BaseURL string `toml:"base_url"`
	// ForceHTTPS ならログイン画面などを HTTPS にリダイレクトする.
	ForceHTTPS  bool   `toml:"force_https"`
	TitlePrefix string `toml:"title_prefix"`
	// PIDFile は PID ファイル. 無停止の再起動で新しいプロセスの PID に書き換わる.
	// 省略すると DefaultPIDFile. "" と書けば書かない. systemd のユニットの PIDFile と同じにする.
	PIDFile string `toml:"pid_file"`
	// DrainTimeout は終了・再起動のときに処理中のリクエストを待つ時間.
	DrainTimeout Duration `toml:"drain_timeout"`
}

type Database struct {
	Host     string `toml:"host"`
	Port     int    `toml:"port"`
	Name     string `toml:"name"`
	User     string `toml:"user"`
	Password string `toml:"password"`
	// AuthFile は "user:password" が書かれたファイル (PHP 版の authfile と同じ). 指定すると user / password より優先する.
	AuthFile string `toml:"authfile"`
	// UploadLockWaitTimeout はアップロード時の DB のロック待ちのタイムアウト. 0 なら DB の設定のまま.
	UploadLockWaitTimeout Duration `toml:"upload_lock_wait_timeout"`
}

type Memcache struct {
	Host string `toml:"host"`
	Port int    `toml:"port"`
	// KeyPrefix はキーの接頭辞. PHP 版とインストールトークンを共有するには PHP 版と同じにする.
	KeyPrefix string `toml:"key_prefix"`
}

// Addr は memcached の "host:port".
func (m Memcache) Addr() string { return fmt.Sprintf("%s:%d", m.Host, m.Port) }

type Session struct {
	Secret string `toml:"secret"`
}

type Login struct {
	// AllowedMailPattern は外部の認証 (Google / AzureAD) でログインできるメールアドレス (Go の正規表現).
	AllowedMailPattern string       `toml:"allowed_mail_pattern"`
	Password           PasswordAuth `toml:"password"`
	Google             OAuth        `toml:"google"`
	AzureAD            OAuth        `toml:"azuread"`

	// AllowedMail は AllowedMailPattern をコンパイルしたもの. 未設定なら nil.
	AllowedMail *regexp.Regexp `toml:"-"`
}

type PasswordAuth struct {
	Enabled bool `toml:"enabled"`
}

type OAuth struct {
	Enabled      bool   `toml:"enabled"`
	ClientID     string `toml:"client_id"`
	ClientSecret string `toml:"client_secret"`
}

type API struct {
	// KeyParamEnabled が false なら, API キーをリクエストパラメータ api_key では受け付けない
	// (Authorization: Bearer ヘッダだけ). クエリの api_key はアクセスログに残るため.
	KeyParamEnabled bool `toml:"key_param_enabled"`
}

type Mail struct {
	Sender string `toml:"sender"`
	// BccTo は Bcc で送るメールの To. 空なら Sender.
	BccTo string `toml:"bcc_to"`
	// Sendmail はメッセージを標準入力に渡すコマンドとその引数 (sendmail -t 形式).
	Sendmail []string `toml:"sendmail"`
}

type Storage struct {
	Type  string       `toml:"type"` // "s3" / "local"
	S3    S3Storage    `toml:"s3"`
	Local LocalStorage `toml:"local"`
}

type S3Storage struct {
	Region string `toml:"region"`
	Bucket string `toml:"bucket"`
	// AccessKeyID / SecretAccessKey が空なら, IAM ロールなど既定の認証情報を使う.
	AccessKeyID     string `toml:"access_key_id"`
	SecretAccessKey string `toml:"secret_access_key"`
	// Endpoint は S3 互換ストレージのエンドポイント. 指定すると path-style になる.
	Endpoint string `toml:"endpoint"`
	// ExternalURL は返す URL の Endpoint の部分を置き換えるもの (ブラウザから見たエンドポイント).
	ExternalURL string `toml:"external_url"`
}

type LocalStorage struct {
	Path      string `toml:"path"`
	URLPrefix string `toml:"url_prefix"`
	// Serve が true なら URLPrefix 以下を EMLauncher が配信する.
	Serve bool `toml:"serve"`
}

type Package struct {
	SizeWarningMB SizeWarning `toml:"size_warning_mb"`
}

// SizeWarning はプラットフォームごとのストアの制限サイズ (MB). 0 なら警告しない.
type SizeWarning struct {
	IOS     int `toml:"ios"`
	Android int `toml:"android"`
}

type Android struct {
	// Java は java のコマンドとオプション (例: ["java", "-Xmx2048m"]).
	Java       []string `toml:"java"`
	Bundletool string   `toml:"bundletool"`
	Keystore   string   `toml:"keystore"`
	// KeystorePassword / KeyPassword はパスワード. 代わりに *_file でパスワードを書いたファイルを指定できる.
	KeystorePassword     string `toml:"keystore_password"`
	KeystorePasswordFile string `toml:"keystore_password_file"`
	KeyAlias             string `toml:"key_alias"`
	KeyPassword          string `toml:"key_password"`
	KeyPasswordFile      string `toml:"key_password_file"`
	// AAPT2 は bundletool に渡す aapt2. 空なら bundletool 内蔵のもの.
	AAPT2 string `toml:"aapt2"`
	// MaxConcurrency は同時に動かす Java (bundletool, keytool) の数の上限. 0 なら上限なし.
	MaxConcurrency int `toml:"max_concurrency"`
	// Timeout は bundletool の実行時間の上限. 0 なら上限なし.
	Timeout Duration `toml:"timeout"`
}

// Duration は Go の time.ParseDuration の形式 ("1h", "10m", "30s") で書く時間.
type Duration struct {
	time.Duration
}

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

func (d Duration) MarshalText() ([]byte, error) {
	return []byte(d.Duration.String()), nil
}

// DefaultPIDFile は server.pid_file の既定値 (README の systemd のユニットの PIDFile と同じ).
const DefaultPIDFile = "/run/emlauncher/emlauncher.pid"

// defaults は省略したときの値. 省略したキーはこの値のまま, 書いたキーは (空の値でも) その値になる.
func defaults() *Config {
	return &Config{
		Server:   Server{Listen: "127.0.0.1:8080", PIDFile: DefaultPIDFile, DrainTimeout: Duration{time.Hour}},
		Database: Database{Host: "localhost", Port: 3306, Name: "emlauncher"},
		Memcache: Memcache{Host: "localhost", Port: 11211},
		API:      API{KeyParamEnabled: true},
		Mail:     Mail{Sendmail: []string{"/usr/sbin/sendmail", "-t", "-i"}},
		Storage:  Storage{Local: LocalStorage{URLPrefix: "/files", Serve: true}},
		Android:  Android{Java: []string{"java"}},
	}
}

// Load は設定ファイルを読む (Parse を参照).
func Load(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse は設定ファイル (TOML) を読み, 省略した項目に既定値を補って検証する.
// 知らないキーがあればエラーにする (書き間違いに気付けるように).
func Parse(r io.Reader) (*Config, error) {
	c := defaults()
	md, err := toml.NewDecoder(r).Decode(c)
	if err != nil {
		return nil, err
	}
	// toml は構造体のフィールドを大文字小文字を区別せずに対応させるので, キーの綴りを確かめる
	if err := checkKeyCase(md.Keys()); err != nil {
		return nil, err
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("unknown keys: %s", strings.Join(keys, ", "))
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// validate は設定を検証し, 使う形に整える (TZ と正規表現を読み込み, authfile を読み, base_url を正規化する).
func (c *Config) validate() error {
	var errs []error
	add := func(key string, err error) { errs = append(errs, fmt.Errorf("%s: %w", key, err)) }

	if c.Server.BaseURL != "" {
		if err := c.normalizeBaseURL(); err != nil {
			add("server.base_url", err)
		}
	}
	if c.Server.DrainTimeout.Duration < 0 {
		add("server.drain_timeout", errors.New("must not be negative"))
	}

	if c.Timezone == "" {
		c.Location = time.Local
	} else {
		loc, err := time.LoadLocation(c.Timezone)
		if err != nil {
			add("timezone", err)
		}
		c.Location = loc
	}

	if c.Login.AllowedMailPattern != "" {
		re, err := regexp.Compile(c.Login.AllowedMailPattern)
		if err != nil {
			add("login.allowed_mail_pattern", err)
		}
		c.Login.AllowedMail = re
	}

	if len(c.Session.Secret) < 16 {
		add("session.secret", errors.New("must be at least 16 characters"))
	}
	errs = append(errs, c.checkPlaceholders()...)

	switch c.Storage.Type {
	case StorageS3:
		if c.Storage.S3.Bucket == "" {
			add("storage.s3.bucket", errors.New(`required for storage.type "s3"`))
		}
		// 無いと起動はできてもアップロードなどがすべて失敗するので, 起動時に止める
		if c.Storage.S3.Region == "" {
			add("storage.s3.region", errors.New(`required for storage.type "s3"`))
		}
	case StorageLocal:
		if c.Storage.Local.Path == "" {
			add("storage.local.path", errors.New(`required for storage.type "local"`))
		}
		if c.Storage.Local.URLPrefix == "" {
			add("storage.local.url_prefix", errors.New(`required for storage.type "local"`))
		}
	default:
		add("storage.type", fmt.Errorf(`must be "s3" or "local" (got %q)`, c.Storage.Type))
	}

	if len(c.Mail.Sendmail) == 0 || slices.Contains(c.Mail.Sendmail, "") {
		add("mail.sendmail", errors.New("required (a command and its arguments, none of them empty)"))
	}
	if c.Database.UploadLockWaitTimeout.Duration < 0 {
		add("database.upload_lock_wait_timeout", errors.New("must not be negative"))
	}

	if c.Database.AuthFile != "" {
		user, pass, err := readAuthFile(c.Database.AuthFile)
		if err != nil {
			add("database.authfile", err)
		}
		c.Database.User, c.Database.Password = user, pass
	}
	if c.Database.User == "" {
		add("database.user", errors.New("required (or database.authfile)"))
	}

	if len(c.Android.Java) == 0 || c.Android.Java[0] == "" {
		add("android.java", errors.New("required"))
	}
	if c.Android.KeystorePassword != "" && c.Android.KeystorePasswordFile != "" {
		add("android.keystore_password", errors.New("set either keystore_password or keystore_password_file"))
	}
	if c.Android.KeyPassword != "" && c.Android.KeyPasswordFile != "" {
		add("android.key_password", errors.New("set either key_password or key_password_file"))
	}
	if c.Android.MaxConcurrency < 0 {
		add("android.max_concurrency", errors.New("must not be negative"))
	}
	if c.Android.Timeout.Duration < 0 {
		add("android.timeout", errors.New("must not be negative"))
	}

	return errors.Join(errs...)
}

// readAuthFile は PHP 版 (mfwServerEnv) と同じく authfile を読む. 内容全体の前後の空白を除いて
// ":" で分け, 1 つ目をユーザ, 2 つ目をパスワード (無ければ空) にする.
func readAuthFile(path string) (user, password string, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	parts := strings.Split(strings.TrimSpace(string(b)), ":")
	user = parts[0]
	if len(parts) > 1 {
		password = parts[1]
	}
	return user, password, nil
}

// MailBccRecipient は Bcc で送るメールの To. 未設定なら送信元.
func (c *Config) MailBccRecipient() string {
	if c.Mail.BccTo != "" {
		return c.Mail.BccTo
	}
	return c.Mail.Sender
}

// FileSizeWarningMB はプラットフォームごとのストアの制限サイズ (MB). 0 なら警告しない.
func (c *Config) FileSizeWarningMB(platform string) int {
	switch platform {
	case "iOS":
		return c.Package.SizeWarningMB.IOS
	case "Android":
		return c.Package.SizeWarningMB.Android
	}
	return 0
}

// normalizeBaseURL は base_url を検証し, "scheme://host[:port]" にする (末尾の "/" を除く).
func (c *Config) normalizeBaseURL() error {
	u, err := url.Parse(c.Server.BaseURL)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return errors.New(`must be "http(s)://host[:port]"`)
	}
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return errors.New("must not have a path, query, fragment or user info")
	}
	if c.Server.ForceHTTPS && u.Scheme != "https" {
		return errors.New("must be https when server.force_https is true")
	}
	c.Server.BaseURL = u.Scheme + "://" + u.Host
	return nil
}

// config.sample.toml の秘密の値の仮の値. そのまま使うと誰でも推測できるので起動しない.
const (
	sampleSessionSecret = "change-me-to-a-long-random-string"
	samplePassword      = "xxxxxxxx"
)

// checkPlaceholders は設定例の仮の値が残っていないか確かめる.
func (c *Config) checkPlaceholders() []error {
	var errs []error
	placeholder := func(key, v string) {
		errs = append(errs, fmt.Errorf("%s: the sample value %q must be replaced", key, v))
	}
	if c.Session.Secret == sampleSessionSecret || strings.HasPrefix(c.Session.Secret, "change-me") {
		placeholder("session.secret", c.Session.Secret)
	}
	if c.Database.AuthFile == "" && c.Database.Password == samplePassword {
		placeholder("database.password", c.Database.Password)
	}
	if c.Login.Google.Enabled && c.Login.Google.ClientSecret == samplePassword {
		placeholder("login.google.client_secret", c.Login.Google.ClientSecret)
	}
	if c.Login.AzureAD.Enabled && c.Login.AzureAD.ClientSecret == samplePassword {
		placeholder("login.azuread.client_secret", c.Login.AzureAD.ClientSecret)
	}
	for _, kv := range [][2]string{
		{"android.keystore_password", c.Android.KeystorePassword},
		{"android.key_password", c.Android.KeyPassword},
	} {
		if kv[1] == samplePassword {
			placeholder(kv[0], kv[1])
		}
	}
	return errs
}

// knownKeys は設定のキー (表を含む) の, "." で繋いだパスの集合. Config の toml タグから作る.
var knownKeys = func() map[string]bool {
	m := map[string]bool{}
	var walk func(t reflect.Type, prefix string)
	walk = func(t reflect.Type, prefix string) {
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
			if name == "" || name == "-" {
				continue
			}
			key := prefix + name
			m[key] = true
			if f.Type.Kind() == reflect.Struct && f.Type != reflect.TypeOf(Duration{}) {
				walk(f.Type, key+".")
			}
		}
	}
	walk(reflect.TypeOf(Config{}), "")
	return m
}()

// checkKeyCase は, 書かれたキーが大文字小文字まで設定のキーと同じか確かめる.
// ("Listen" や "PID_FILE" のように綴りの違うキーと, 大文字小文字だけが違う重複を拒む.)
func checkKeyCase(keys []toml.Key) error {
	var bad []string
	for _, k := range keys {
		path := strings.Join(k, ".")
		if !knownKeys[path] && !slices.Contains(bad, path) {
			bad = append(bad, path)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("unknown keys: %s", strings.Join(bad, ", "))
	}
	return nil
}
