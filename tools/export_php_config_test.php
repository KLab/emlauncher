<?php
/**
 * export_php_config.php のテスト (正規表現の変換と TOML の文字列).
 *
 *   php tools/export_php_config_test.php
 *
 * 失敗があれば終了コード 1. 変換した正規表現が Go で使えるかは, 出力の "go:" の行を
 * internal/config のテスト (TestConvertedPregPatterns) と同じ値にして確かめている.
 */

define('EXPORT_PHP_CONFIG_TEST', true);
require __DIR__ . '/export_php_config.php';

$failed = 0;
function check($what, $got, $want) {
	global $failed;
	if ($got !== $want) {
		$failed++;
		echo "FAIL $what\n  got:  " . var_export($got, true) . "\n  want: " . var_export($want, true) . "\n";
	}
}

// 変換できるもの: [preg, Go]
$ok = array(
	array('', ''),
	array('/@example\.com$/', '@example\.com$'),
	array('/@example\.com$/i', '(?i)@example\.com$'),
	array('/@example\.com$/Dsmu', '(?sm)@example\.com$'),
	array('#^[a-z]+@(foo|bar)\.jp$#u', '^[a-z]+@(foo|bar)\.jp$'),
	array('{@example\.(com|net)$}', '@example\.(com|net)$'),
	array('/a\/b/', 'a\/b'),
	// 文字クラスの中の記号 ( ? + など) は構文ではない
	array('/^[a-z0-9!#$%&\'*+\/=?^_`{|}~-]+@example\.com$/', '^[a-z0-9!#$%&\'*+\/=?^_`{|}~-]+@example\.com$'),
	array('/^[(?]+$/', '^[(?]+$'),
	array('/^[]a]+$/', '^[]a]+$'),
	array('/^[^]a]+$/', '^[^]a]+$'),
	array('/^[[:alpha:]+]+$/', '^[[:alpha:]+]+$'),
	array('/^[\w.+-]+@x\.com$/', '^[\w.+-]+@x\.com$'),
	// \Q...\E の中は文字どおり
	array('/\Q(?=a++\E@x/', '\Q(?=a++\E@x'),
	array('/\p{L}+@\x{41}+/u', '\p{L}+@\x{41}+'),
	array('/\pL+/u', '\pL+'),
	array('/(?:a|b)(?<name>c)(?P<n2>d)(?i)e(?i-s:f)/', '(?:a|b)(?<name>c)(?P<n2>d)(?i)e(?i-s:f)'),
	array('/a{2,3}?b*?c+?/', 'a{2,3}?b*?c+?'),
	array('/\A\w+\z/', '\A\w+\z'),
);
foreach ($ok as $c) {
	$why = '';
	$got = preg_to_go($c[0], $why);
	check("preg_to_go({$c[0]}) [$why]", $got, $c[1]);
	if ($got !== null && $got !== '') {
		echo "go: $got\n";
	}
}

// 変換できないもの
$ng = array(
	'/(?=a)b/', '/(?!a)b/', '/(?<=a)b/', '/(?<!a)b/', '/(?>a)b/', '/(a)\1/', '/(?<n>a)\k<n>/', '/a++/', '/a*+/', '/a{2}+/',
	'/a b/x', '/(?x)a b/', '/(?J)(?<a>x)/', "/(?'name'a)/", '/(?|a|b)/', '/(?#comment)a/', '/(?R)/',
	'/\h/', '/\v/', '/\R/', '/\X/', '/\K/', '/\G/', '/\Z/', '/\e/', '/\cA/', '/\C/', '/\o{101}/', '/a\E/', '/\0/',
	'/[\b]/', '/[\h]/', '/[\Qa\E]/', '/a/A', '/a/S', '/a/e',
	'/abc', '/(/',
);
foreach ($ng as $p) {
	$why = '';
	$got = preg_to_go($p, $why);
	check("preg_to_go($p) must fail", $got, null);
	if ($got === null && $why === '') {
		$failed++;
		echo "FAIL preg_to_go($p): no reason\n";
	}
}

// TOML の基本文字列
check('toml_value string', toml_value("a\"b\\c\n\t\x01\x7f日本"), '"a\\"b\\\\c\\n\\t\\u0001\\u007F日本"');
check('toml_value array', toml_value(array('a', 'b c')), '["a", "b c"]');
check('toml_value bool/int', toml_value(true) . toml_value(3), 'true3');
check('split_command', split_command('java -Xmx1g "-Dfoo=a b" \'x y\'', 'java'), array('java', '-Xmx1g', '-Dfoo=a b', 'x y'));

if ($failed > 0) {
	echo "$failed failed\n";
	exit(1);
}
echo "ok\n";
