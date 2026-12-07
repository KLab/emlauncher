package config

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const minimal = `
[session]
secret = "0123456789abcdef"

[database]
user = "u"

[storage]
type = "local"

[storage.local]
path = "/tmp/files"
`

func parse(s string) (*Config, error) { return Parse(strings.NewReader(s)) }

func TestParseDefaults(t *testing.T) {
	c, err := parse(minimal)
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Listen != "127.0.0.1:8080" || c.Server.DrainTimeout.Duration != time.Hour ||
		c.Memcache.Addr() != "localhost:11211" || c.Storage.Local.URLPrefix != "/files" || !c.Storage.Local.Serve ||
		!c.API.KeyParamEnabled || !slices.Equal(c.Mail.Sendmail, []string{"/usr/sbin/sendmail", "-t", "-i"}) ||
		!slices.Equal(c.Android.Java, []string{"java"}) {
		t.Errorf("defaults not applied: %+v", c)
	}
	if c.Location != time.Local {
		t.Errorf("Location = %v, want Local", c.Location)
	}
	if c.MailBccRecipient() != "" {
		t.Errorf("MailBccRecipient = %q", c.MailBccRecipient())
	}
}

func TestParseRejectsUnknownKey(t *testing.T) {
	for _, s := range []string{
		minimal + "\n[server]\nno_such_key = 1\n",
		"no_such_key = 1\n" + minimal,
		minimal + "\n[no_such_table]\nx = 1\n",
	} {
		if _, err := parse(s); err == nil || !strings.Contains(err.Error(), "no_such") {
			t.Errorf("unknown key accepted: err = %v", err)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, tc := range []struct{ name, toml, want string }{
		{"short secret", strings.Replace(minimal, "0123456789abcdef", "short", 1), "session.secret"},
		{"bad storage", strings.Replace(minimal, `type = "local"`, `type = "ftp"`, 1), "storage.type"},
		{"bad tz", "timezone = \"Nowhere/City\"\n" + minimal, "timezone"},
		{"bad pattern", minimal + "\n[login]\nallowed_mail_pattern = \"(\"\n", "login.allowed_mail_pattern"},
		{"s3 without bucket", strings.Replace(minimal, `type = "local"`, `type = "s3"`, 1), "storage.s3.bucket"},
		{"s3 without region", strings.Replace(minimal, `type = "local"`, `type = "s3"`, 1) + "\n[storage.s3]\nbucket = \"b\"\n", "storage.s3.region"},
		{"bad duration", minimal + "\n[server]\ndrain_timeout = \"1 hour\"\n", "drain_timeout"},
		{"seconds as number", minimal + "\n[android]\ntimeout = 600\n", "timeout"},
		{"negative duration", strings.Replace(minimal, `user = "u"`, "user = \"u\"\nupload_lock_wait_timeout = \"-1s\"", 1), "upload_lock_wait_timeout"},
		{"empty sendmail", minimal + "\n[mail]\nsendmail = []\n", "mail.sendmail"},
		{"both passwords", minimal + "\n[android]\nkeystore_password = \"a\"\nkeystore_password_file = \"/f\"\n", "android.keystore_password"},
		{"sendmail as a string", minimal + "\n[mail]\nsendmail = \"/usr/sbin/sendmail -t\"\n", "sendmail"},
	} {
		_, err := parse(tc.toml)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want containing %q", tc.name, err, tc.want)
		}
	}
}

func TestParseValues(t *testing.T) {
	dir := t.TempDir()
	auth := filepath.Join(dir, "dbauth")
	if err := os.WriteFile(auth, []byte("emlauncher:secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := `
timezone = "Asia/Tokyo"

[server]
listen = "0.0.0.0:8080"
base_url = "https://emlauncher.example.com/"
force_https = true
pid_file = "/run/emlauncher/emlauncher.pid"
drain_timeout = "30m"

[database]
host = "db"
authfile = '` + auth + `'
upload_lock_wait_timeout = "2m"

[memcache]
host = "memcached"
key_prefix = "emlauncher_e2e_local_emlauncher_"

[session]
secret = "3f2a0c9d8e7b6a5f4e3d2c1b0a9f8e7d"

[login]
allowed_mail_pattern = '@example\.com$'

[login.password]
enabled = true

[login.google]
enabled = true
client_id = "id"
client_secret = "secret"

[mail]
sender = "EMLauncher <no-reply@example.com>"
sendmail = ["/usr/local/bin/capture-mail", "-t", "-i"]

[storage]
type = "s3"

[storage.s3]
region = "ap-northeast-1"
bucket = "b"
endpoint = "http://s3:4566"

[package.size_warning_mb]
ios = 150
android = 100

[android]
java = ["java", "-Xmx1g", "-Djava.io.tmpdir=/var/tmp"]
keystore_password_file = "/etc/emlauncher/kspass"
key_password = "x"
max_concurrency = 2
timeout = "10m"
`
	c, err := parse(s)
	if err != nil {
		t.Fatal(err)
	}
	if c.Database.User != "emlauncher" || c.Database.Password != "secret" {
		t.Errorf("authfile: user=%q password=%q", c.Database.User, c.Database.Password)
	}
	if c.Location.String() != "Asia/Tokyo" || c.Server.BaseURL != "https://emlauncher.example.com" {
		t.Errorf("Location = %v, BaseURL = %q", c.Location, c.Server.BaseURL)
	}
	if c.Server.DrainTimeout.Duration != 30*time.Minute || c.Database.UploadLockWaitTimeout.Duration != 2*time.Minute ||
		c.Android.Timeout.Duration != 10*time.Minute {
		t.Errorf("durations = %v %v %v", c.Server.DrainTimeout, c.Database.UploadLockWaitTimeout, c.Android.Timeout)
	}
	if !c.Login.AllowedMail.MatchString("a@example.com") || c.Login.AllowedMail.MatchString("a@example.org") {
		t.Errorf("allowed_mail_pattern = %v", c.Login.AllowedMail)
	}
	if c.MailBccRecipient() != "EMLauncher <no-reply@example.com>" || len(c.Mail.Sendmail) != 3 || len(c.Android.Java) != 3 {
		t.Errorf("mail = %+v, java = %v", c.Mail, c.Android.Java)
	}
	if c.FileSizeWarningMB("iOS") != 150 || c.FileSizeWarningMB("unknown") != 0 {
		t.Errorf("FileSizeWarningMB")
	}
	if !c.Login.Google.Enabled || c.Login.Google.ClientID != "id" || c.Memcache.Addr() != "memcached:11211" {
		t.Errorf("login = %+v, memcache = %+v", c.Login, c.Memcache)
	}
}

// authfile は PHP 版と同じく, 前後の空白を除いて ":" で分ける.
func TestReadAuthFile(t *testing.T) {
	for content, want := range map[string][2]string{
		"user:pass\n":     {"user", "pass"},
		"  user:pass  \n": {"user", "pass"},
		"user":            {"user", ""},
		"user:pa:ss":      {"user", "pa"},
	} {
		p := filepath.Join(t.TempDir(), "auth")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		u, pw, err := readAuthFile(p)
		if err != nil || [2]string{u, pw} != want {
			t.Errorf("readAuthFile(%q) = %q, %q, %v", content, u, pw, err)
		}
	}
}

func TestBaseURL(t *testing.T) {
	for _, bad := range []string{"emlauncher.example.com", "ftp://x", "https://x/path", "https://x?q=1"} {
		if _, err := parse(minimal + "\n[server]\nbase_url = \"" + bad + "\"\n"); err == nil {
			t.Errorf("base_url %q accepted", bad)
		}
	}
	if _, err := parse(minimal + "\n[server]\nbase_url = \"http://x\"\nforce_https = true\n"); err == nil {
		t.Error("http base_url accepted with force_https")
	}
}

// 設定例の仮の値のままでは起動しない. 仮の値を書き換えれば設定例は読める.
func TestSample(t *testing.T) {
	for _, tc := range []struct{ toml, want string }{
		{strings.Replace(minimal, "0123456789abcdef", "change-me-to-a-long-random-string", 1), "session.secret"},
		{strings.Replace(minimal, `user = "u"`, "user = \"u\"\npassword = \"xxxxxxxx\"", 1), "database.password"},
		{minimal + "\n[login.google]\nenabled = true\nclient_secret = \"xxxxxxxx\"\n", "login.google.client_secret"},
		{minimal + "\n[android]\nkeystore_password = \"xxxxxxxx\"\n", "android.keystore_password"},
	} {
		if _, err := parse(tc.toml); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("err = %v, want containing %q", err, tc.want)
		}
	}

	b, err := os.ReadFile("../../config.sample.toml")
	if err != nil {
		t.Fatal(err)
	}
	sample := string(b)
	_, err = parse(sample)
	for _, key := range []string{"session.secret", "database.password", "android.keystore_password", "android.key_password"} {
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("config.sample.toml: err = %v, want containing %s", err, key)
		}
	}
	sample = strings.ReplaceAll(sample, sampleSessionSecret, "0123456789abcdef0123456789abcdef")
	sample = strings.ReplaceAll(sample, `"`+samplePassword+`"`, `"real-password"`)
	if _, err := parse(sample); err != nil {
		t.Errorf("config.sample.toml with the placeholders replaced: %v", err)
	}
}

// E2E テストの設定も読める.
func TestE2EConfigs(t *testing.T) {
	for _, name := range []string{"config.e2e_local.toml", "config.e2e_s3.toml"} {
		f, err := os.Open(filepath.Join("../../e2e/env/go", name))
		if err != nil {
			t.Fatal(err)
		}
		_, err = Parse(f)
		f.Close()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// キーは大文字小文字まで一致しなければならない.
func TestParseKeyCase(t *testing.T) {
	for _, s := range []string{
		minimal + "\n[server]\nListen = \"0.0.0.0:80\"\n",
		minimal + "\n[server]\nPID_FILE = \"/tmp/x.pid\"\n",
		minimal + "\n[server]\nlisten = \"a:1\"\nListen = \"b:2\"\n",
		strings.Replace(minimal, "[session]", "[Session]", 1),
		minimal + "\n[Login.password]\nenabled = true\n",
	} {
		if _, err := parse(s); err == nil || !strings.Contains(err.Error(), "unknown keys") {
			t.Errorf("accepted:\n%s\nerr = %v", s, err)
		}
	}
}

// pid_file は省略すると既定値, "" と書けば書かない.
func TestPIDFile(t *testing.T) {
	c, err := parse(minimal)
	if err != nil || c.Server.PIDFile != DefaultPIDFile {
		t.Fatalf("default pid_file = %q, %v", c.Server.PIDFile, err)
	}
	c, err = parse(minimal + "\n[server]\npid_file = \"\"\n")
	if err != nil || c.Server.PIDFile != "" {
		t.Fatalf("explicit empty pid_file = %q, %v", c.Server.PIDFile, err)
	}
}

// tools/export_php_config_test.php が PHP の preg 形式から変換した正規表現は, Go で使える.
func TestConvertedPregPatterns(t *testing.T) {
	for _, p := range []string{
		`@example\.com$`, `(?i)@example\.com$`, `(?sm)@example\.com$`, `^[a-z]+@(foo|bar)\.jp$`, `@example\.(com|net)$`,
		`a\/b`, `^[a-z0-9!#$%&'*+\/=?^_` + "`" + `{|}~-]+@example\.com$`, `^[(?]+$`, `^[]a]+$`, `^[^]a]+$`, `^[[:alpha:]+]+$`,
		`^[\w.+-]+@x\.com$`, `\Q(?=a++\E@x`, `\p{L}+@\x{41}+`, `\pL+`, `(?:a|b)(?<name>c)(?P<n2>d)(?i)e(?i-s:f)`,
		`a{2,3}?b*?c+?`, `\A\w+\z`,
	} {
		// 設定の検証と同じく regexp.Compile で読む (TOML の文字列にするとエスケープが要るため直接)
		if _, err := regexp.Compile(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}
