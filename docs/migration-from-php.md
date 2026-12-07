# PHP 版から Go 版への移行手順

EC2 + Apache + ALB の構成で, PHP 版を Go 版に切り替える手順. DB とストレージは変更しない.

切替後は Apache を使わない. Go 版が Apache の代わりに 80 番で待ち受け, ALB から直接受ける（ALB とターゲットグループの設定は変えない）. Apache を止めてから Go 版が起動するまでの数秒間はサービスが止まる.

この手順は移行リハーサル（`e2e/migration/rehearse.sh <local|s3> go`）で検証している. リハーサルは PHP 版で中間状態を作り, 下記 1〜2 の手順で Go 版に切り替え, 状態が引き継がれていること, さらに PHP 版へ切り戻せることを確認する（[e2e/README.md](../e2e/README.md)）. ただしリハーサルは Docker で動かすため, 2-3 の Apache と systemd の操作はコンテナの入れ替えで代えている.

## 0. 準備（ビルド）

この手順と移行リハーサルは, PHP 版の [KLab/emlauncher](https://github.com/KLab/emlauncher) の `26ea3e5` を基準にしている. `4124ca6`（2023 年の master）以降の版は DB のスキーマが同じなので, そのまま移行できる. それより古い PHP 版の DB は, `sql/alter_*.sql` のうち未適用のものを日付順に流してスキーマを最新にする.

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o dist/ ./cmd/emlauncher ./cmd/delete-old-packages
```

配置するもの:

- `emlauncher`（HTTP サーバ）, `delete-old-packages`（バッチ）
- 設定ファイル（1. で作る）
- Java（bundletool / keytool 用. PHP 版で使っていたものをそのまま使う）

PHP, composer, memcached の PHP 拡張は Go 版には不要.

## 1. 設定を作る（PHP 版のサーバで行う）

### 1-1. PHP 版の設定から書き出す

このリポジトリの `tools/export_php_config.php` を PHP 版のサーバにコピーして実行する.

```sh
php export_php_config.php /path/to/emlauncher <MFW_ENV> > /etc/emlauncher/config.toml
```

`/path/to/emlauncher` は PHP 版を置いたディレクトリ（`initialize.php` があるところ）. Go 版の設定（TOML. 項目の説明は `config.sample.toml`）に変換し, 次の値を PHP 版と同じにして書き出す. 変換できない設定（下記）があればエラーで止まり, 何も書き出さない.

| 項目 | 書き出し元 | 注意 |
|---|---|---|
| `timezone` | PHP の実行時の TZ（`date_default_timezone_get()`） | CLI と Apache で php.ini が違う場合がある. Apache 側の `date.timezone`（php.ini, Apache の設定, `.htaccess` の `php_value`）と一致しているか確認する. 違うと日時が数時間ずれて記録される |
| `memcache.key_prefix` | `{application_identifier}_{MFW_ENV}_{ディレクトリ名}_` | 違うと移行前に発行したインストールトークンが使えなくなる |
| `database` | `mfw_serverenv_config.php` の DSN と authfile | unix_socket の DSN は未対応（警告が出るので host / port を手で設定する） |
| `mail.sendmail` | php.ini の `sendmail_path` | コマンドと引数の配列にする. シェルの記号（パイプ, `$` など）を含む場合は変換できない |
| `login.allowed_mail_pattern` | `login.allowed_mailaddr_pattern` | PHP の preg 形式を Go の正規表現にする（区切り文字を外し, フラグ `i` `m` `s` `U` は `(?i)` などに, `u` `D` は無視）. Go に無い機能（後方参照, 先読み・後読みなど）や意味の違う構文（`\h` などのエスケープ, `x` などのフラグ）を使っていると変換できない. 見落としがあっても, Go 版は起動時に正規表現を検証して止まる. 変換の規則のテストは `php tools/export_php_config_test.php` |
| `android.java` | `apkfile.java` | コマンドと引数の配列にする |
| `android.keystore_password` / `key_password` | `apkfile.kspass` / `keypass` | `pass:...` はパスワードに, `file:...` は `*_password_file` にする |
| その他 | `emlauncher_config.php` | 名前は変わる（例: `storage_class` → `storage.type`, `aws.*` → `storage.s3.*`, `local_file.*` → `storage.local.*`, `enable_https` → `server.force_https`）. 秒で書いていた時間は `"30s"` のような文字列になる |

### 1-2. 環境に合わせて直す

- `server.listen`: `":80"` にする（Apache の代わりに ALB から受ける. ターゲットグループのポートに合わせる）. 書き出した値は `"127.0.0.1:8080"`.
- `server.pid_file`: ユニットの `PIDFile` と必ず同じにする（書き出した値と既定値は `"/run/emlauncher/emlauncher.pid"`. 違うと, 無停止の再起動の後に systemd が古いプロセスの PID を追う）.
- `session.secret`: 書き出すたびにランダムに作られる. **複数台構成では全台で同じ値にする**（違うとサーバをまたぐたびにログアウトされる）.
- `storage.local.serve`: `true` のままにする（Apache を使わないので, Go 版が `/files` を配信する）.
- `server.base_url`: ブラウザから見たサイトの URL（例: `https://emlauncher.example.com`）を設定する（推奨. 未設定なら `Host` ヘッダから URL を作る）.
- 書き出し時に警告が出たら対応する.
  - PHP 版の設定に `http_proxy` がある: Go 版は外部（Google / AzureAD）への接続に環境変数 `HTTPS_PROXY` を使うので, ユニットに `Environment=HTTPS_PROXY=...` を足す.
  - DB のホストが `localhost`（unix_socket の指定なし）: PHP 版（PDO）は Unix ソケットで繋いでいたが, Go 版は TCP（`localhost:3306`）で繋ぐ. MySQL が TCP を受け付けること, ユーザの権限（`'user'@'127.0.0.1'` など）が TCP の接続を許していることを確かめる.

## 2. 切替

### 2-1. ファイルの権限を確認する

Go 版は **Apache と同じユーザ**（例: `apache`, `www-data`）で動かす. リハーサルも Apache と同じユーザで動かして確認している.

- `database.authfile` が, そのユーザで読めること.
- LocalFile の場合, 保存先（`storage.local.path`）以下に, そのユーザで書き込めること（既存のファイルは Apache が作ったもの）.
- 一時ディレクトリ（`TMPDIR`, 既定は `/tmp`）に, 最大のパッケージを置ける空きがあること（Go 版はアップロードの大きさに上限を設けない. PHP 版の基準の版は 10GB まで. 同時に受けるアップロードの合計が置ける大きさにする）. アップロードされたファイルはいったんここに書かれる.

### 2-2. Go 版のユニットを置く

ここではまだ起動しない（80 番は Apache が使っている）. systemd のユニットの例（`/etc/systemd/system/emlauncher.service`）:

```ini
[Unit]
Description=EMLauncher
Wants=network-online.target
After=network-online.target
# 起動時に DB に繋がらなくても, 諦めずに再起動し続ける
StartLimitIntervalSec=0

[Service]
User=apache
RuntimeDirectory=emlauncher
PIDFile=/run/emlauncher/emlauncher.pid
# PIDFile は設定の server.pid_file (既定 /run/emlauncher/emlauncher.pid) と必ず同じにする
ExecStart=/opt/emlauncher/emlauncher -config /etc/emlauncher/config.toml
ExecReload=/bin/sh -c 'kill -HUP $MAINPID'
# apache ユーザのまま 80 番で待ち受けるため
AmbientCapabilities=CAP_NET_BIND_SERVICE
# 停止時は処理中のリクエスト (大きなアップロード) を待つ. 設定の server.drain_timeout (既定 1h) 以上にする
TimeoutStopSec=1h
Restart=always
RestartSec=5s
# timezone を空にした場合は, ここで TZ を指定してもよい
# Environment=TZ=Asia/Tokyo

[Install]
WantedBy=multi-user.target
```

```sh
systemctl daemon-reload
```

### 2-3. Apache を止めて Go 版を起動する（ここでサービスが止まる）

```sh
# Apache は処理中のリクエストを終えてから終了する. 待ち受けはすぐに閉じるので, Go 版を起動できる
apachectl graceful-stop
systemctl disable httpd
systemctl enable --now emlauncher
curl -s http://127.0.0.1/health        # OK
journalctl -u emlauncher | head        # 起動時に timezone / storage / memcache_key_prefix を出力する
```

- ALB, ターゲットグループ（80 番, ヘルスチェックは `/health`）は変えない.
- URL は設定 `server.base_url`（例: `https://emlauncher.example.com`）で組み立てる. 未設定なら `X-Forwarded-Proto` と `Host`（`X-Forwarded-Host` があればそれ）から組み立てるが, ALB は `X-Forwarded-Host` を付けず, `Host` はクライアントが決められるので, `server.base_url` を設定することを勧める.
- PHP 版の `DocumentRoot`（`web/`）, `.htaccess`, Apache の設定は使わなくなる. アクセスログは Apache ではなく Go 版のログ（journald）に出る.
- 以後の更新（バイナリや設定の差し替え）は `systemctl reload emlauncher` で行う（無停止. README 参照）.

### 2-4. バッチを差し替える

cron の `batch/delete_old_packages.php -e <env> -k <keep>` を次に置き換える.

```sh
/opt/emlauncher/delete-old-packages -config /etc/emlauncher/config.toml -k <keep>
```

## 3. 切替後

- 利用者は再ログインする（セッションは引き継がない）.
- 移行前に発行したインストールトークン, ゲストパスの URL はそのまま使える.
- DB のスキーマ変更・データ移行は無い.
- Apache と PHP 版は, 切り戻しに備えて止めたまま残しておき, 不要になったら削除する.

### 切替で変わる挙動

PHP 版の不具合を直したもの:

- API `delete` で最新のパッケージを消すと, PHP 版は**1 つ前のパッケージのファイルを消し, 削除対象のファイルを残していた**（レスポンスも 1 つ前のパッケージになる）. このため, PHP 版で運用していた環境には「DB に行があるのにファイルが無い」パッケージと, DB に行の無いファイルがありうる. Go 版はファイルが無いパッケージがあっても動く.
- API `delete` で最後のパッケージを消すと, PHP 版は 500 を返していた（DB からは消えている）.
- API `delete` で, PHP 版は添付ファイルの実体を消していなかった（ストレージに残る）. Go 版は消す.
- app / package モジュールのエラーページ（Not Found, Permission Denied など）が, PHP 版はステータス 200 で返っていた. Go 版は 403 / 404 などを返す.
- ダウンロード時のファイル名で, PHP 版は空白を `+` にしていた. Go 版は `%20` にする.
- 30 日を超える有効期限のインストールトークンが, PHP 版では発行直後に失効していた.
- 画面のアップロードで, PHP 版は一時ファイル名を検証しておらず, 任意のキーのファイルを移動できた. Go 版は一時ファイルとして作った名前だけを受け付ける.
- 添付ファイルの追加（画面・API）で, PHP 版はパッケージをロックしておらず, 同時に削除されたパッケージに添付ファイルの行とファイルが残ることがあった. Go 版はパッケージをロックし直して確かめる.
- 古いパッケージの削除バッチで, PHP 版は対象を選んだ後に保護されたパッケージも消していた. Go 版はロックを取った後に確かめ直し, 消さない（`skipped`）.
- ログインしていない画面へのアップロードや, API キーが無効なアップロードも, PHP 版は一時ファイルに書いていた（PHP が本文を読んでから認証していた）. Go 版はログインと `Authorization: Bearer` の API キーを本文を読む前に確かめる. API キーを本文（`api_key`）で送る場合は, ファイルより前に送られたキーが無効なら, そこで読むのをやめる. ファイルを受け付けない URL（ログイン画面, QR コード, インストールなど）に送られたファイルは書かずに 400 を返す.
- パッケージのタグの変更で, PHP 版はパッケージのタグをいったんすべて消して付け直していた. 最新のパッケージだと索引の末尾の隙間までロックし, 他のアプリのタグ付きのアップロードを待たせることがあった. Go 版は変わるタグの行だけを消し・足す.
- 状態を変える画面の操作（パッケージの編集 `/package/edit_commit`, コメント `/app/comment_post`, アプリの情報の更新 `/app/preferences_update`, タグの削除 `/app/preferences_delete_tags`）を, PHP 版は GET のパラメータでも受け付けていた（別のサイトのリンクで変えられた）. Go 版は POST の本文の値だけを使う. ゲストパスの発行・失効, インストール済みの一覧からの削除, 通知の設定は, 画面が GET で呼ぶので GET のまま.
- パスワードログインを無効にしても（PHP 版の `login.enable_password`, Go 版の `login.password.enabled`）, PHP 版はパスワードリセット（メールの送信とパスワードの設定）ができた. Go 版は 404 を返す.
- API `create_token` の `expire_hour` を PHP 版は検証しておらず, 数値でない値や極端に大きい値では有効期限がおかしくなった. Go 版は 10 年を上限とし, それを超える値や正の数でない値は 400 を返す.
- 画面のアップロードで, 一時ファイルを正式なキーにコピーした後に一時ファイルを消せないと, PHP 版はアップロードを失敗にしてコピー先のファイルを残していた. Go 版は移動を成功として扱い, 消せなかった一時ファイルはログに出す.
- AAB の変換（bundletool）とキーストアの表示（keytool）で, PHP 版はキーストアのパスワードをコマンドラインに出し, 時間の上限も無かった. Go 版はパスワードをファイル（0600）や環境変数で渡す. keytool には 1 分の時間の上限を設ける. bundletool の時間の上限（`android.timeout`）と Java の同時に動かす数の上限（`android.max_concurrency`）は設定で指定でき, 既定は上限なし（PHP 版と同じ）.
- PHP 版はメールやリダイレクト, API の応答の URL を `Host` / `X-Forwarded-Host` ヘッダ（クライアントが決められる）から作っていた. Go 版は設定 `server.base_url` があればそれを使う.
- オーナーの変更（`/app/preferences_update_owners`）を, PHP 版は GET でも受け付けていた（別のサイトのリンクで変えられた）. Go 版は POST の本文だけを受け付ける.
- QR コード（`/qr/code`）の `q` に `@host` などを渡すと, PHP 版は別のサイトを指す QR コードを作っていた. Go 版はサイトの中のパス（`/` で始まるもの）だけを受け付け, それ以外は 400.

その他:

- ファイル名・API キー・トークンのランダム文字列は, 形式は同じで, 暗号論的乱数で作るようにした.
- 設定ファイルは TOML で, 項目の名前と構成は PHP 版と違う（`tools/export_php_config.php` で変換する. 項目は `config.sample.toml` を参照）. ログインを許すメールアドレスの正規表現（`login.allowed_mail_pattern`）は Go の正規表現で書く（PHP 版の preg 形式の区切り文字とフラグは書かない）. 起動時に検証し, 誤りがあれば起動しない.
- 設定ファイルは知らないキーがあると起動しない. `session.secret`（16 文字以上）, `storage.type`（`"s3"` / `"local"`）と保存先（S3 なら `storage.s3.bucket` と `storage.s3.region`, ローカルディスクなら `storage.local.path`）, `database.user`（または authfile）が必須. 省略時の既定値は `server.listen = "127.0.0.1:8080"`, `server.drain_timeout = "1h"`, `mail.sendmail = ["/usr/sbin/sendmail", "-t", "-i"]`, DB は `localhost:3306` の `emlauncher`, memcached は `localhost:11211`, `storage.local.url_prefix = "/files"`. 設定例の仮の値のままでは起動しない.
- コマンドの引数は `-config` だけで, 既定値は `/etc/emlauncher/config.toml`（PID ファイルと, 処理中のリクエストを待つ時間は設定の `server.pid_file`, `server.drain_timeout`）. ログ（アクセスログを含む）は標準エラー出力に slog のテキスト形式（`key=value`）で出る.
- 画面の 400（タイトルが空など）は, PHP 版は本文が空だった. Go 版はエラーページにメッセージを出す.
- 壊れたパッケージ（Info.plist や AndroidManifest.xml が読めない IPA / APK）のアップロードは, PHP 版は 500, Go 版は 400.
- 極端に大きい入力でメモリを使い切らないよう, PHP 版に無かった上限を設けた: アイコンの画像は 8192×8192 画素まで, IPA の Info.plist と APK の AndroidManifest.xml は 16MB まで, 1 リクエストのファイル以外のフォームの値は合計 32MB まで. 超えると 400.
- 無効なインストールトークンの応答（403）は, PHP 版はプレーンテキスト, Go 版はエラーページ（HTML）.
- ログインのセッション（Cookie）は, ログインから 30 日で無効になる.
- ログイン後の戻り先が別のホストの URL なら, トップ（`/`）に戻る.
- 無効にしたログイン方法（パスワード, Google, AzureAD）の URL は 404 を返す.
- パスワードログインの失敗は 401, パスワードリセットの無効なキー（`password_reset`, `password_commit`）は 400 を返す（PHP 版はどれも 200 のエラーページ）.
- コメントは本文が空なら受け付けない（400）. 対象のパッケージ（`package_id`）が別のアプリのものなら NULL にする.
- 画面のアップロード（`/app/upload_post`）のファイルサイズは, フォームの値ではなくストレージに置いた一時ファイルの実際の大きさにする. `platform` と添付ファイルの `type` も検証する.
- API `package_list` の `limit` / `offset` が負の数なら 0 として扱う（PHP 版は SQL のエラーで 500）.
- 古いパッケージ削除バッチは, 対象を選んだ後に他の処理で消された・保護されたパッケージを消さず, `skipped` と出力する.
- メールを送るコマンド（`mail.sendmail`）は 1 分で打ち切る（止まったままにならないための安全策）.
- DB への接続は 1 プロセスあたり最大 50.
- S3 へのアップロードはマルチパートのパートを 64MB にする（PHP 版は aws-sdk-php の既定の 5MB）. 5GB を超えるオブジェクトの移動（一時ファイルから正式なキーへ）は 512MB ずつのコピーで行う.

### Go 版で確認できていないこと

- 実際の Google / AzureAD でのログイン
- iOS / Android 実機でのインストール

## 4. 切り戻し

Go 版を止めて Apache を起動し, cron も戻す. 切替と同じく数秒間止まる.

```sh
# Go 版は待ち受けをすぐに閉じ, 処理中のリクエストを終えてから終了する.
# 終了を待つと大きなアップロードの間ずっと止まるので, 待たずに Apache を起動する
systemctl disable emlauncher
systemctl stop --no-block emlauncher
systemctl enable httpd
until systemctl start httpd; do sleep 1; done   # 80 番が空くまで再試行する
curl -s http://127.0.0.1/health
```

Go 版で作ったデータ（パッケージ, インストールトークン, パスワード）はそのまま PHP 版で使える（リハーサルで確認している）. 利用者は再ログインが必要.
