package web

import (
	"embed"
	"io/fs"
)

// 画面のテンプレートと静的ファイルはバイナリに埋め込む.

//go:embed templates
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

// templateFiles は templates/ の中身 (html/template).
func templateFiles() fs.FS { return mustSub(templatesFS, "templates") }

// staticFiles は static/ の中身 (CSS, アイコン).
func staticFiles() fs.FS { return mustSub(staticFS, "static") }

// mustSub は埋め込んだディレクトリの中身. 名前は固定なので失敗しない.
func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
