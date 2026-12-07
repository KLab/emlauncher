<?php
/**
 * PHP 版の設定から Go 版の設定ファイル (TOML) を作る. 移行時に PHP 版のサーバで実行する.
 *
 *   php export_php_config.php <PHP 版を置いたディレクトリ> <MFW_ENV> > config.toml
 *
 * - timezone は PHP の実行時の TZ (date_default_timezone_get()) を書き出す.
 *   CLI と Apache で php.ini が違う場合は, Apache 側の date.timezone と一致しているか確認すること.
 * - memcache.key_prefix は PHP 版と同じ "{application_identifier}_{MFW_ENV}_{ディレクトリ名}_".
 * - session.secret は毎回ランダムに作る. 複数台構成では全台で同じ値にすること.
 * - login.allowed_mailaddr_pattern (PHP の preg 形式) は Go の正規表現に変換する. 安全に変換できない
 *   (Go の正規表現に無い機能や, 意味の違う構文を使っている) ときはエラーで止まる. ここで見落としたものも,
 *   Go 版が起動時に正規表現を検証して止まる. 変換の規則のテストは tools/export_php_config_test.php.
 * 注意 (警告) とエラーは標準エラー出力に出す. 変換できない設定があれば何も出力せず, 終了コード 1 で終わる.
 */


function v($a, $k, $default = null) {
	return isset($a[$k]) ? $a[$k] : $default;
}

$errors = array();

/** fail は変換できない設定を記録する (最後にまとめて出し, 終了コード 1 で終わる). */
function fail($msg) {
	global $errors;
	$errors[] = $msg;
}

/**
 * preg_to_go は PHP の preg 形式の正規表現 ("/pattern/flags") を Go の正規表現 (RE2) にする.
 * Go に無い機能 (後方参照, 先読み・後読み, アトミックグループ, 所有的な量指定子など) や,
 * 意味の変わるもの (x フラグ, \h \v \R など) があれば変換できないので null を返し, 理由を $why に入れる.
 */
function preg_to_go($pattern, &$why) {
	if ($pattern === '') {
		return '';
	}
	if (@preg_match($pattern, '') === false) {
		$why = 'not a valid preg pattern';
		return null;
	}
	$open = $pattern[0];
	$pairs = array('(' => ')', '{' => '}', '[' => ']', '<' => '>');
	$close = isset($pairs[$open]) ? $pairs[$open] : $open;
	$end = strrpos($pattern, $close);
	if ($end === false || $end === 0) {
		$why = 'no ending delimiter';
		return null;
	}
	$body = substr($pattern, 1, $end - 1);
	$flags = substr($pattern, $end + 1);

	$goflags = '';
	for ($i = 0; $i < strlen($flags); $i++) {
		$f = $flags[$i];
		if (strpos('imsU', $f) !== false) {
			$goflags .= $f;
		}
		elseif ($f === 'u' || $f === 'D' || ctype_space($f)) {
			// u: Go は常に UTF-8. D: Go の $ は元から末尾だけに一致する
		}
		else {
			$why = "unsupported flag '$f'";
			return null;
		}
	}
	$why = go_regexp_problem($body);
	if ($why !== null) {
		return null;
	}
	return ($goflags !== '' ? "(?$goflags)" : '') . $body;
}

/**
 * go_regexp_problem は PCRE の正規表現 (区切り文字とフラグを除いたもの) に, Go の正規表現 (RE2) に無い,
 * または意味の違う構文があればその説明を返す. 無ければ null.
 * 文字クラス [...] と \Q...\E の中は, それぞれの規則で読む. エスケープは Go と PCRE で同じ意味のものだけ受け付ける.
 */
function go_regexp_problem($body) {
	$bs = chr(92); // バックスラッシュ
	$outside = 'dDsSwWbBAzpPxtnrfa'; // 文字クラスの外で使えるエスケープ (英数字)
	$inside = 'dDsSwWpPxtnrfa';      // 文字クラスの中で使えるエスケープ (英数字)
	$n = strlen($body);
	$inClass = false;
	$classStart = 0; // 文字クラスの最初の文字の位置 (そこの ] は文字として扱う)
	for ($i = 0; $i < $n; $i++) {
		$ch = $body[$i];
		if ($ch === $bs) {
			if ($i + 1 >= $n) {
				return 'trailing backslash';
			}
			$next = $body[$i + 1];
			if ($next === 'Q' && !$inClass) {
				// \Q...\E はそのまま (Go も同じ). \E が無ければ末尾まで
				$e = strpos($body, $bs . 'E', $i + 2);
				$i = $e === false ? $n : $e + 1;
				continue;
			}
			if (ctype_alnum($next)) {
				if (strpos($inClass ? $inside : $outside, $next) === false) {
					return "unsupported escape {$bs}{$next}" . ($inClass ? ' in a character class' : '');
				}
				if (($next === 'p' || $next === 'P' || $next === 'x') && $i + 2 < $n && $body[$i + 2] === '{') {
					$closeBrace = strpos($body, '}', $i + 3);
					if ($closeBrace === false) {
						return "unterminated {$bs}{$next}{";
					}
					$i = $closeBrace;
					continue;
				}
				$i += ($next === 'p' || $next === 'P') ? 2 : 1; // \pL は 1 文字の名前
				continue;
			}
			$i++; // 記号のエスケープ (\. \/ など)
			continue;
		}
		if ($inClass) {
			if ($ch === '[' && $i + 1 < $n && $body[$i + 1] === ':') {
				// POSIX の文字クラス [:alpha:]
				$closePosix = strpos($body, ':]', $i + 2);
				if ($closePosix !== false) {
					$i = $closePosix + 1;
					continue;
				}
			}
			if ($ch === ']' && $i > $classStart) {
				$inClass = false;
			}
			continue;
		}
		if ($ch === '[') {
			$inClass = true;
			$classStart = $i + 1;
			if ($classStart < $n && $body[$classStart] === '^') {
				$classStart++;
			}
			continue;
		}
		if ($ch === '(' && $i + 1 < $n && $body[$i + 1] === '?') {
			$rest = substr($body, $i + 2);
			// Go にあるもの: (?:...), (?P<name>...), (?<name>...), フラグ (?i) (?i-s:...) (i m s U だけ)
			if (!preg_match('/^(?::|P?<[A-Za-z_][A-Za-z0-9_]*>|[imsU]*(?:-[imsU]*)?[:)])/', $rest) || preg_match('/^[:)]/', $rest) && $rest[0] === ')') {
				return 'unsupported group (?' . substr($rest, 0, 2);
			}
			continue;
		}
		if (strpos('*+?}', $ch) !== false && $i + 1 < $n && $body[$i + 1] === '+') {
			return 'possessive quantifier';
		}
	}
	if ($inClass) {
		return 'unterminated character class';
	}
	return null;
}

/** split_command はシェルのコマンドライン (PHP の sendmail_path など) を引数の配列にする. */
function split_command($line, $what) {
	if (strpbrk($line, '|;&$`<>()*?' . chr(92)) !== false) {
		fail("$what: cannot convert a shell command line with special characters ($line). write it as an array by hand");
		return array();
	}
	if (!preg_match_all('/"([^"]*)"|\'([^\']*)\'|(\S+)/', $line, $m, PREG_SET_ORDER)) {
		return array();
	}
	$args = array();
	foreach ($m as $a) {
		if (isset($a[3])) {
			$args[] = $a[3];
		}
		elseif (isset($a[2]) && $a[0][0] === "'") {
			$args[] = $a[2];
		}
		else {
			$args[] = $a[1];
		}
	}
	return $args;
}

/** password_value は bundletool の形式のパスワード ("pass:..." / "file:...") を [値, ファイルか] にする. */
function password_value($v, $what) {
	if ($v === '') {
		return array('', false);
	}
	$p = explode(':', $v, 2);
	if (count($p) === 2 && $p[0] === 'pass') {
		return array($p[1], false);
	}
	if (count($p) === 2 && $p[0] === 'file') {
		return array($p[1], true);
	}
	fail("$what: must be \"pass:...\" or \"file:...\"");
	return array('', false);
}

/** toml_value は値を TOML の値にする. 文字列は基本文字列 ("...") でエスケープする. */
function toml_value($v) {
	if (is_bool($v)) {
		return $v ? 'true' : 'false';
	}
	if (is_int($v)) {
		return (string)$v;
	}
	if (is_array($v)) {
		return '[' . implode(', ', array_map('toml_value', $v)) . ']';
	}
	$s = (string)$v;
	if (!mb_check_encoding($s, 'UTF-8')) {
		fail('a value is not valid UTF-8: ' . bin2hex($s));
		return '""';
	}
	$bs = chr(92);
	$escapes = array('"' => $bs . '"', $bs => $bs . $bs, "\n" => $bs . 'n', "\r" => $bs . 'r', "\t" => $bs . 't');
	$out = '"';
	$len = strlen($s);
	for ($i = 0; $i < $len; $i++) {
		$ch = $s[$i];
		$o = ord($ch);
		if (isset($escapes[$ch])) {
			$out .= $escapes[$ch];
		}
		elseif ($o < 0x20 || $o === 0x7f) {
			$out .= sprintf('%su%04X', $bs, $o);
		}
		else {
			$out .= $ch;
		}
	}
	return $out . '"';
}

// tools/export_php_config_test.php から読み込むときは, 関数だけを定義する
if (defined('EXPORT_PHP_CONFIG_TEST')) {
	return;
}

if ($argc < 3) {
	fwrite(STDERR, "usage: php {$argv[0]} <emlauncher dir> <MFW_ENV>\n");
	exit(2);
}
$root = realpath($argv[1]);
$env = $argv[2];
if ($root === false || !is_file("$root/config/emlauncher_config.php")) {
	fwrite(STDERR, "config/emlauncher_config.php not found in {$argv[1]}\n");
	exit(1);
}
define('APP_ROOT', $root);

include "$root/config/emlauncher_config.php";
include "$root/config/mfw_serverenv_config.php";
if (!isset($emlauncher_config[$env]) || !isset($serverenv_config[$env])) {
	fwrite(STDERR, "environment '$env' is not defined\n");
	exit(1);
}
$c = $emlauncher_config[$env];
$s = $serverenv_config[$env];

// PDO の DSN (mysql:dbname=...;host=...;port=...)
$dsn = v($s['database'], 'default_master', '');
$dsnParams = array();
foreach (explode(';', preg_replace('/^mysql:/', '', $dsn)) as $kv) {
	if (strpos($kv, '=') !== false) {
		list($k, $val) = explode('=', $kv, 2);
		$dsnParams[trim($k)] = trim($val);
	}
}
if (isset($dsnParams['unix_socket'])) {
	fwrite(STDERR, "warning: unix_socket is not supported. set database.host / port manually.\n");
}
elseif (!isset($dsnParams['host']) || $dsnParams['host'] === 'localhost') {
	// PDO の mysql は host=localhost (省略時を含む) なら Unix ソケットで繋ぐが, Go 版は TCP で繋ぐ
	fwrite(STDERR, "warning: PHP connects to MySQL on localhost through a Unix socket, but the Go version uses TCP (localhost:3306). "
		. "make sure MySQL accepts TCP connections and the grants for the user allow it (e.g. 'user'@'127.0.0.1').\n");
}
if (!empty($s['http_proxy'])) {
	// PHP 版は http_proxy の設定で外部 (OAuth) に繋いでいた. Go 版は環境変数 HTTPS_PROXY を使う
	fwrite(STDERR, "warning: http_proxy is set in the PHP config. the Go version uses the HTTPS_PROXY environment variable "
		. "for outgoing requests (Google / AzureAD login). set it in the systemd unit (Environment=HTTPS_PROXY=...).\n");
}

$id = str_replace(' ', '_', v($serverenv_config, 'application_identifier', ''));
$login = v($c, 'login', array());
$aws = v($c, 'aws', array());
$local = v($c, 'local_file', array());
$apk = v($c, 'apkfile', array());
$pkg = v($c, 'package', array());
$mc = v($s, 'memcache', array());

$pattern = (string)v($login, 'allowed_mailaddr_pattern', '');
$why = '';
$goPattern = preg_to_go($pattern, $why);
if ($goPattern === null) {
	fail("login.allowed_mailaddr_pattern: cannot convert $pattern to a Go regular expression safely ($why). "
		. "write login.allowed_mail_pattern by hand");
	$goPattern = '';
}

$storage = (string)v($c, 'storage_class', 'S3');
$types = array('S3' => 's3', 'LocalFile' => 'local');
$storageType = isset($types[$storage]) ? $types[$storage] : '';
if ($storageType === '') {
	fail("storage_class: unknown value $storage");
}
if ($storageType === 's3' && (string)v($aws, 'region', '') === '') {
	fwrite(STDERR, "warning: aws.region is empty. set storage.s3.region (required by the Go version).\n");
}

list($ksPass, $ksPassFile) = password_value((string)v($apk, 'kspass', ''), 'apkfile.kspass');
list($keyPass, $keyPassFile) = password_value((string)v($apk, 'keypass', ''), 'apkfile.keypass');

$android = array(
	'java' => split_command((string)v($apk, 'java', 'java'), 'apkfile.java'),
	'bundletool' => (string)v($apk, 'bundletool', ''),
	'keystore' => (string)v($apk, 'keystore', ''),
	'key_alias' => (string)v($apk, 'keyalias', ''),
);
$android[$ksPassFile ? 'keystore_password_file' : 'keystore_password'] = $ksPass;
$android[$keyPassFile ? 'key_password_file' : 'key_password'] = $keyPass;
$android['aapt2'] = (string)v($apk, 'aapt2', '');

// キーは表 (TOML のテーブル) ごと. '' は最上位
$out = array(
	'' => array(
		'timezone' => date_default_timezone_get(),
	),
	'server' => array(
		'listen' => '127.0.0.1:8080',
		'base_url' => '',
		'force_https' => (bool)v($c, 'enable_https', false),
		'title_prefix' => (string)v($c, 'title_prefix', ''),
		'pid_file' => '/run/emlauncher/emlauncher.pid',
		'drain_timeout' => '1h',
	),
	'database' => array(
		'host' => (string)v($dsnParams, 'host', 'localhost'),
		'port' => (int)v($dsnParams, 'port', 3306),
		'name' => (string)v($dsnParams, 'dbname', 'emlauncher'),
		'authfile' => (string)v($s['database'], 'authfile', ''),
		'upload_lock_wait_timeout' => ((int)v($c, 'upload_lock_wait_timeout', 0)) . 's',
	),
	'memcache' => array(
		'host' => (string)v($mc, 'host', 'localhost'),
		'port' => (int)v($mc, 'port', 11211),
		'key_prefix' => "{$id}_{$env}_" . basename($root) . '_',
	),
	'session' => array(
		'secret' => bin2hex(random_bytes(32)),
	),
	'login' => array(
		'allowed_mail_pattern' => $goPattern,
	),
	'login.password' => array(
		'enabled' => (bool)v($login, 'enable_password', false),
	),
	'login.google' => array(
		'enabled' => (bool)v($login, 'enable_google_auth', false),
		'client_id' => (string)v($login, 'google_app_id', ''),
		'client_secret' => (string)v($login, 'google_app_secret', ''),
	),
	'login.azuread' => array(
		'enabled' => (bool)v($login, 'enable_azuread_auth', false),
		'client_id' => (string)v($login, 'azuread_app_id', ''),
		'client_secret' => (string)v($login, 'azuread_app_secret', ''),
	),
	'api' => array(
		'key_param_enabled' => v($c, 'api_key_param_enabled', true) !== false,
	),
	'mail' => array(
		'sender' => (string)v($c, 'mail_sender', ''),
		'bcc_to' => (string)v($c, 'mail_bcc_to', ''),
		'sendmail' => split_command(ini_get('sendmail_path') ?: '/usr/sbin/sendmail -t -i', 'sendmail_path'),
	),
	'storage' => array(
		'type' => $storageType,
	),
	'storage.s3' => array(
		'region' => (string)v($aws, 'region', ''),
		'bucket' => (string)v($aws, 'bucket_name', ''),
		'access_key_id' => (string)v($aws, 'key', ''),
		'secret_access_key' => (string)v($aws, 'secret', ''),
		'endpoint' => (string)v($aws, 'base_url', ''),
		'external_url' => (string)v($aws, 'external_url', ''),
	),
	'storage.local' => array(
		'path' => (string)v($local, 'path', ''),
		'url_prefix' => (string)v($local, 'url_prefix', '/files'),
		// Apache を使わなくなるので, Go 版が配信する
		'serve' => true,
	),
	'package.size_warning_mb' => array(
		'ios' => (int)v($pkg, 'file_size_warning_ios', 0),
		'android' => (int)v($pkg, 'file_size_warning_android', 0),
	),
	'android' => $android,
);

$toml = "# tools/export_php_config.php で PHP 版 ($env) の設定から作った. 項目の説明は config.sample.toml を参照.\n";
foreach ($out as $table => $values) {
	if ($table !== '') {
		$toml .= "\n[$table]\n";
	}
	foreach ($values as $k => $val) {
		$toml .= $k . ' = ' . toml_value($val) . "\n";
	}
}

if ($errors) {
	foreach ($errors as $e) {
		fwrite(STDERR, "error: $e\n");
	}
	exit(1);
}
echo $toml;
