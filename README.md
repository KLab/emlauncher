EMLauncher
==========

社内向けのアプリ配布サービスです. iOS (ipa) / Android (apk, aab) のパッケージをアップロードし, 端末からインストールできます.

[KLab/emlauncher](https://github.com/KLab/emlauncher)（PHP 版）を Go で作り直したものです. DB スキーマ, ストレージの構成, URL は PHP 版と同じで, 初期バージョンは PHP 版からの移行をサポートします（PHP 版の DB とストレージをそのまま使い, PHP 版に切り戻すこともできます）. 移行手順は [docs/migration-from-php.md](docs/migration-from-php.md) を参照してください.

## 必要なもの

- MySQL 5.7（`sql/database.sql` の `grant ... identified by` は MySQL 8.0 では使えない. 8.0 への対応は今後行う）
- memcached
- 保存先: Amazon S3（または S3 互換ストレージ）, もしくはローカルディスク
- Java（Android App Bundle (aab) から apk を作る bundletool と keytool に使う）
- sendmail 互換のコマンド（更新通知やパスワードリセットのメール）
- ビルドに Go 1.26 以降

## Setup

### 1. ビルド

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o dist/ ./cmd/emlauncher ./cmd/delete-old-packages
```

`dist/emlauncher`（HTTP サーバ）と `dist/delete-old-packages`（古いパッケージの削除バッチ）をサーバに配置します. テンプレートや CSS はバイナリに含まれています.

### 2. Database

[sql/database.sql](sql/database.sql) のパスワードを修正してから流し, テーブルを作ります.

```sh
mysql -uroot < sql/database.sql
mysql -uroot emlauncher < sql/tables.sql
```

EMLauncher は MySQL に TCP で接続します（`database.host` が `localhost` でも Unix ソケットではなく `localhost:3306`）. MySQL が TCP の接続を受け付け, ユーザの権限が 127.0.0.1 からの接続を許していることを確かめてください（`'emlauncher'@'localhost'` の権限で TCP から繋ぐには, `skip_name_resolve` を無効にしておくなど）.

### 3. bundletool（Android App Bundle を扱う場合）

```sh
curl -sLO https://github.com/google/bundletool/releases/download/1.17.2/bundletool-all-1.17.2.jar
keytool -genkeypair -keystore emlauncher-keystore.jks -keyalg RSA -keysize 2048 -validity 10000 -alias emlauncherkey
```

キーストアのパスワード, ファイル名, エイリアス名は設定ファイルの `[android]` に書きます.
ARM64 のサーバで動かす場合は, bundletool に含まれる aapt2 が動かないので, ARM64 向けの aapt2 を用意して `android.aapt2` に指定します.
bundletool は内蔵の aapt2 を Java の一時ディレクトリ（既定は `/tmp`）に展開して実行します. `/tmp` が noexec でマウントされている場合は, `android.java` に `-Djava.io.tmpdir=<実行可能なディレクトリ>` を足してください（例: `java = ["java", "-Xmx2048m", "-Djava.io.tmpdir=/var/tmp"]`）.

### 4. 設定

設定ファイルは TOML です. [config.sample.toml](config.sample.toml) をコピーして環境に合わせて書き換えます（例: `/etc/emlauncher/config.toml`. 各項目の説明は設定例のコメントにあります）. 知らないキーがあると起動しません. 時間は Go の形式（`"30s"`, `"10m"`, `"1h"`）で書きます. 主な項目:

- `timezone`: DB の日時の TZ（空なら実行環境の TZ）
- `[server]`: 待ち受けアドレス（`listen`）, サイトの URL（`base_url`）, PID ファイル（`pid_file`）, 終了・再起動のときに処理中のリクエストを待つ時間（`drain_timeout`）. `pid_file` は省略すると `/run/emlauncher/emlauncher.pid` で, systemd のユニットの `PIDFile` と必ず同じにします（違うと, 無停止の再起動の後に systemd が古いプロセスの PID を追います）. PID ファイルを書けない場所なら起動しません. systemd を使わずに手元で動かすときなどは `pid_file = ""` にすると書きません
- `[database]`, `[memcache]`
- `[storage]`: `type` は `"s3"` / `"local"`. S3 のバケットは予め作成しておきます
- `[session]` の `secret`: 長いランダムな文字列. 複数台で動かす場合は全台で同じ値にします
- `[login]`: パスワードログイン, Google / AzureAD ログイン. `allowed_mail_pattern` は Go の正規表現です
- `[api]` の `key_param_enabled`: API キーをリクエストパラメータ `api_key` でも受け付けるか（既定 `true`）. API キーは `Authorization: Bearer` ヘッダでも渡せます. クエリの API キーはアクセスログに残るので, 呼び出し側がヘッダに移行したら `false` にすることを勧めます
- `[android]`: bundletool（Android App Bundle から apk を作る）と keytool

設定例の仮の値（`change-me-...`, `xxxxxxxx`）のままでは起動しません.

### 5. 起動

systemd のユニットの例:

```ini
[Unit]
Description=EMLauncher
Wants=network-online.target
After=network-online.target
# 起動時に DB に繋がらなくても, 諦めずに再起動し続ける
StartLimitIntervalSec=0

[Service]
User=emlauncher
RuntimeDirectory=emlauncher
PIDFile=/run/emlauncher/emlauncher.pid
# PIDFile は設定の server.pid_file (既定 /run/emlauncher/emlauncher.pid) と必ず同じにする
ExecStart=/opt/emlauncher/emlauncher -config /etc/emlauncher/config.toml
ExecReload=/bin/sh -c 'kill -HUP $MAINPID'
# 停止時は処理中のリクエスト (大きなアップロード) を待つ. 設定の server.drain_timeout (既定 1h) 以上にする
TimeoutStopSec=1h
Restart=always
RestartSec=5s

[Install]
WantedBy=multi-user.target
```

`server.listen`（既定 `127.0.0.1:8080`）で待ち受けます. Apache / nginx のリバースプロキシや ALB の裏に置いてください. ヘルスチェックは `/health` です.

メールやリダイレクト, API の応答に書く URL は, 設定 `server.base_url`（例: `https://emlauncher.example.com`）があればそれで組み立てます. 未設定なら `X-Forwarded-Proto` / `X-Forwarded-Host`（無ければ `Host`）を見ます. `Host` などのヘッダはクライアントが自由に決められるので, `server.base_url` を設定することを勧めます（ALB は `X-Forwarded-Host` を付けません）.

リバースプロキシを置かずに ALB から 80 番で直接受ける場合は, `server.listen` を `":80"` にし, ユニットの `[Service]` に次の行を足します（root 以外のユーザは 1024 未満のポートで待ち受けられないため）. 無停止の再起動では待ち受けを新しいプロセスに引き継ぐので, そのままで動きます.

```ini
AmbientCapabilities=CAP_NET_BIND_SERVICE
```

#### 更新（無停止の再起動）

バイナリや設定ファイルを置き換えて `systemctl reload emlauncher` すると, 処理中のリクエストを止めずに切り替わります. 新しいプロセスが待ち受けソケットを引き継ぎ, 古いプロセスは処理中のリクエスト（長いアップロードを含む）を終えてから終了します. 新しいプロセスが起動できなかった場合（設定の誤り, DB に繋がらないなど）は, 古いプロセスがそのまま動き続けます（ログに `upgrade failed` が出ます）.

- 古いプロセスが処理中のリクエストを終えるまでの間に, もう一度 `reload` しても何も起きません（ログに `upgrade failed err=already upgraded`）. 古いプロセスが終了してから `reload` してください.
- 古いプロセスが処理中のリクエストを終える前に新しいプロセスが異常終了すると, 古いプロセスが終了して systemd が再起動するまでの間, 新しいリクエストを受けられません（待ち受けを引き継ぐ方式の制約）.
- `systemctl stop` では, 処理中のリクエストが起動した子プロセス（AAB の変換の bundletool など）も止まります.

`systemctl restart` は一度停止するので, 処理中のアップロードが終わるまで待ち, その間はサービスが止まります. 更新には `reload` を使ってください.

アップロードされたファイルは一時ディレクトリ（`TMPDIR`, 既定は `/tmp`）にいったん書かれるので, 最大のパッケージを置ける空きを用意してください.

### 6. ユーザの追加

パスワードでログインするユーザは, `user_pass` テーブルにメールアドレスだけを登録し, ログイン画面の「forgot password」からパスワードを設定してもらいます.

```sql
INSERT INTO user_pass (mail) VALUES ('your-name@example.com');
```

Google / AzureAD ログインでは, `login.allowed_mail_pattern` に一致するか `user_pass` に登録されたアカウントがログインできます.

### 7. 古いパッケージの削除（任意）

保護されていないパッケージを, アプリごとに新しいものから指定数だけ残して削除します. cron などで実行します.

```sh
/opt/emlauncher/delete-old-packages -config /etc/emlauncher/config.toml -k 100
```

## 開発

- テスト: `go test ./...`. DB や S3 を使うテストは, E2E テストの環境を起動して `EML_TEST_DB_HOST` などを指定したときだけ実行されます.
- E2E テスト・移行リハーサル: [e2e/README.md](e2e/README.md)
- 設計メモ: [docs/design.md](docs/design.md)
