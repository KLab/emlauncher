# E2E テスト用の Go 版イメージ. ビルドコンテキストはリポジトリ直下.
FROM golang:1.26.11-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -o /out/emlauncher ./cmd/emlauncher \
  && CGO_ENABLED=0 go build -o /out/delete-old-packages ./cmd/delete-old-packages

FROM debian:bookworm-slim
RUN set -x \
  && mkdir -p /usr/share/man/man1 \
  && apt-get update \
  && apt-get install -y --no-install-recommends default-jre-headless curl ca-certificates \
  && rm -rf /var/lib/apt/lists/* \
  && curl -sSfL -o /bundletool.jar https://github.com/google/bundletool/releases/download/1.17.2/bundletool-all-1.17.2.jar \
  && keytool -genkeypair -keystore /emlauncher.keystore -alias emlauncher -storepass emlauncher -keypass emlauncher \
       -keyalg RSA -keysize 2048 -validity 36524 -dname 'CN=EMLauncher E2E, O=KLab Inc., L=Tokyo, C=JP' \
  && chmod 644 /emlauncher.keystore \
  && printf '#!/bin/sh\n# sendmail の代わりに, 送信されたメールを /mailbox にファイルとして保存する.\ncat > "/mailbox/$(date +%%s%%N)-$$.eml"\n' > /usr/local/bin/capture-mail \
  && chmod 755 /usr/local/bin/capture-mail \
  && mkdir -p /mailbox /var/www/emlauncher /run/emlauncher   && chmod 1777 /run/emlauncher
COPY --from=build /out/ /usr/local/bin/
# 無停止の再起動 (SIGHUP) ではプロセスが入れ替わるので, emlauncher は PID 1 にしない
# (compose の init: true で tini を PID 1 にする). PID は設定の server.pid_file (/run/emlauncher/emlauncher.pid) に書く.
# 移行リハーサルでは www-data で動かすので, /run/emlauncher は誰でも書けるようにしている.
CMD ["sh", "-c", "emlauncher -config /etc/emlauncher/config.${E2E_ENV}.toml & while :; do sleep 3600; done"]
