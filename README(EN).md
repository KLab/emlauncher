EMLauncher
==========

An in-house app distribution service. Upload iOS (ipa) / Android (apk, aab) packages and install them on devices.

This is a Go rewrite of [KLab/emlauncher](https://github.com/KLab/emlauncher) (the PHP version). The DB schema, storage layout and URLs are the same as the PHP version, and the initial version supports migrating from the PHP version (it uses the PHP version's DB and storage as they are, and you can roll back to the PHP version). See [docs/migration-from-php.md](docs/migration-from-php.md) (in Japanese) for the migration procedure.

## Requirements

- MySQL 5.7 (`grant ... identified by` in `sql/database.sql` does not work on MySQL 8.0; support for 8.0 is planned)
- memcached
- Storage: Amazon S3 (or S3 compatible storage), or local disk
- Java (for bundletool and keytool, to build apk from Android App Bundle (aab))
- A sendmail compatible command (notification and password reset mails)
- Go 1.26+ to build

## Setup

### 1. Build

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o dist/ ./cmd/emlauncher ./cmd/delete-old-packages
```

Deploy `dist/emlauncher` (HTTP server) and `dist/delete-old-packages` (batch to delete old packages) to the server. Templates and CSS are embedded in the binary.

### 2. Database

Edit the password in [sql/database.sql](sql/database.sql), then create the database and tables.

```sh
mysql -uroot < sql/database.sql
mysql -uroot emlauncher < sql/tables.sql
```

EMLauncher connects to MySQL over TCP (`localhost:3306` even if `database.host` is `localhost`, not a Unix socket). Make sure MySQL accepts TCP connections and the user is allowed to connect from 127.0.0.1 (to use grants for `'emlauncher'@'localhost'` over TCP, keep `skip_name_resolve` disabled, for example).

### 3. bundletool (for Android App Bundle)

```sh
curl -sLO https://github.com/google/bundletool/releases/download/1.17.2/bundletool-all-1.17.2.jar
keytool -genkeypair -keystore emlauncher-keystore.jks -keyalg RSA -keysize 2048 -validity 10000 -alias emlauncherkey
```

Set the keystore password, file name and alias in `[android]` of the config file.
On ARM64 servers, the aapt2 bundled in bundletool does not work. Prepare an ARM64 aapt2 and set it to `android.aapt2`.
bundletool extracts its aapt2 into the Java temporary directory (default `/tmp`) and executes it. If `/tmp` is mounted with noexec, add `-Djava.io.tmpdir=<an executable directory>` to `android.java` (e.g. `java = ["java", "-Xmx2048m", "-Djava.io.tmpdir=/var/tmp"]`).

### 4. Configuration

The config file is TOML. Copy [config.sample.toml](config.sample.toml) and edit it for your environment (e.g. `/etc/emlauncher/config.toml`; each item is explained in the comments of the sample). Unknown keys are an error. Durations are written in the Go format (`"30s"`, `"10m"`, `"1h"`). Main items:

- `timezone`: time zone of datetimes in the DB (empty: the environment's time zone)
- `[server]`: the listen address (`listen`), the site URL (`base_url`), the PID file (`pid_file`), and how long to wait for in-flight requests on stop / restart (`drain_timeout`). `pid_file` defaults to `/run/emlauncher/emlauncher.pid` and must be the same as `PIDFile` of the systemd unit (otherwise systemd tracks the old PID after a zero-downtime restart). EMLauncher does not start if it cannot write the PID file. To run it without systemd (e.g. locally), set `pid_file = ""` to write no PID file
- `[database]`, `[memcache]`
- `[storage]`: `type` is `"s3"` / `"local"`. Create the S3 bucket in advance
- `secret` in `[session]`: a long random string. Use the same value on all servers
- `[login]`: password login, Google / AzureAD login. `allowed_mail_pattern` is a Go regular expression
- `key_param_enabled` in `[api]`: whether to accept the API key as the `api_key` request parameter (default `true`). The API key can also be sent in the `Authorization: Bearer` header. Since an API key in a query string is recorded in access logs, setting this to `false` is recommended once clients have moved to the header
- `[android]`: bundletool (creates an apk from an Android App Bundle) and keytool

EMLauncher does not start with the placeholder values of the sample (`change-me-...`, `xxxxxxxx`).

### 5. Run

Example systemd unit:

```ini
[Unit]
Description=EMLauncher
Wants=network-online.target
After=network-online.target
# Keep retrying even if the DB is unreachable at boot
StartLimitIntervalSec=0

[Service]
User=emlauncher
RuntimeDirectory=emlauncher
PIDFile=/run/emlauncher/emlauncher.pid
# PIDFile must be the same as server.pid_file in the config (default /run/emlauncher/emlauncher.pid)
ExecStart=/opt/emlauncher/emlauncher -config /etc/emlauncher/config.toml
ExecReload=/bin/sh -c 'kill -HUP $MAINPID'
# Wait for in-flight requests (large uploads) on stop. Set this to server.drain_timeout in the config (default 1h) or longer
TimeoutStopSec=1h
Restart=always
RestartSec=5s

[Install]
WantedBy=multi-user.target
```

EMLauncher listens on `server.listen` (default `127.0.0.1:8080`). Put it behind a reverse proxy (Apache / nginx) or an ALB. The health check path is `/health`.

Absolute URLs in mails, redirects and API responses are built from the config `server.base_url` (e.g. `https://emlauncher.example.com`) if set. Otherwise they are built from `X-Forwarded-Proto` / `X-Forwarded-Host` (or `Host`). Since clients can set these headers freely, setting `server.base_url` is recommended (an ALB does not add `X-Forwarded-Host`).

To receive requests from an ALB directly on port 80 without a reverse proxy, set `server.listen` to `":80"` and add the following line to `[Service]` of the unit (a non-root user cannot listen on ports below 1024). The zero-downtime restart hands the listening socket over to the new process, so it works as is.

```ini
AmbientCapabilities=CAP_NET_BIND_SERVICE
```

#### Update (zero-downtime restart)

Replace the binary or the config file and run `systemctl reload emlauncher`. A new process takes over the listening socket, and the old process exits after finishing in-flight requests (including long uploads). If the new process fails to start (e.g. a config error or an unreachable DB), the old process keeps running (`upgrade failed` in the log).

- Another `reload` while the old process is still finishing in-flight requests does nothing (`upgrade failed err=already upgraded` in the log). Reload again after the old process exits.
- If the new process dies before the old process finishes its in-flight requests, new requests cannot be accepted until the old process exits and systemd restarts the service (a limitation of handing over the listening socket).
- `systemctl stop` also terminates child processes started by in-flight requests (e.g. bundletool converting an AAB).

`systemctl restart` stops the service first, so it waits for in-flight uploads and the service is down meanwhile. Use `reload` to update.

Uploaded files are written to the temporary directory (`TMPDIR`, default `/tmp`) first. Make sure it has enough space for the largest package.

### 6. Add users

For password login, register only the mail address in the `user_pass` table, and let the user set the password via "forgot password" on the login page.

```sql
INSERT INTO user_pass (mail) VALUES ('your-name@example.com');
```

For Google / AzureAD login, accounts matching `login.allowed_mail_pattern` or registered in `user_pass` can log in.

### 7. Delete old packages (optional)

Deletes unprotected packages, keeping the specified number of newest packages per application. Run it from cron etc.

```sh
/opt/emlauncher/delete-old-packages -config /etc/emlauncher/config.toml -k 100
```

## Development

- Tests: `go test ./...`. Tests using the DB or S3 run only when the E2E environment is up and `EML_TEST_DB_HOST` etc. are set.
- E2E tests and migration rehearsal: [e2e/README.md](e2e/README.md) (in Japanese)
- Design notes: [docs/design.md](docs/design.md) (in Japanese)
