#!/bin/bash
# E2E テスト環境 (PHP 版) を作り直して起動する.
#   e2e/env/up.sh [local|s3]
# DB / ストレージ / メールボックスは毎回空の状態から始まる.
# E2E_WITHOUT_PHP=1 なら PHP 版は起動せず, DB・memcached・S3 だけを起動する (Go 版だけを試す場合. CI など).
set -euo pipefail

cd "$(dirname "$0")"
storage="${1:-local}"
case "$storage" in
	local|s3) ;;
	*) echo "usage: $0 [local|s3]" >&2; exit 2 ;;
esac
export E2E_ENV="e2e_${storage}"

compose() { docker compose -f compose.yml "$@"; }

without_php="${E2E_WITHOUT_PHP:-}"

# PHP 版のソース (過去のコミットから取り出す)
[ -n "$without_php" ] || ./php-src.sh

compose --profile go --profile systemd down -v --remove-orphans >/dev/null 2>&1 || true
rm -rf ../.work/files ../.work/mailbox
mkdir -p ../.work/files ../.work/mailbox
chmod 777 ../.work/files ../.work/mailbox

if [ -n "$without_php" ]; then
	compose up -d db memcached s3
else
	compose up -d --build
fi

echo "waiting for s3..."
for _ in $(seq 60); do
	compose exec -T s3 awslocal s3 mb s3://emlauncher-e2e >/dev/null 2>&1 && break
	sleep 1
done
compose exec -T s3 awslocal s3 ls s3://emlauncher-e2e >/dev/null

if [ -n "$without_php" ]; then
	echo "ready: storage=${storage} (without php)"
	exit 0
fi

echo "waiting for php..."
for _ in $(seq 60); do
	curl -sf "http://localhost:${E2E_PHP_PORT:-18081}/health" >/dev/null && break
	sleep 1
done
curl -sf "http://localhost:${E2E_PHP_PORT:-18081}/health" >/dev/null
echo "ready: storage=${storage} url=http://localhost:${E2E_PHP_PORT:-18081}"
