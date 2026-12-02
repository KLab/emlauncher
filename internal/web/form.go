package web

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	// maxFormValues はファイル以外のフィールドの合計の上限 (アイコンの data URL を含む).
	// urlencoded の本文の上限も同じ.
	maxFormValues = 32 << 20
	// maxFormFiles は 1 リクエストで受け付けるファイルの数 (PHP の max_file_uploads の既定値).
	maxFormFiles = 20
	// maxFormParts は multipart のパートの数の上限 (net/http の ReadForm と同じ).
	maxFormParts = 1000
)

// fileRoutes はファイルを受け付ける URL (正規化した後のパス). それ以外ではファイルのパートを
// 一時ファイルに書かずに断る.
var fileRoutes = map[string]bool{
	"/api/upload":                    true,
	"/api/package_attach":            true,
	"/ajax/upload_package_temporary": true,
	"/package/attach":                true,
}

// onlyFileRoutes は, ファイルを受け付けない URL ではファイルを断り, 受け付ける URL では next で確かめる.
func onlyFileRoutes(next fileCheck) fileCheck {
	return func(r *http.Request, value func(string) (string, bool)) error {
		if !fileRoutes[r.URL.Path] {
			return badRequest("file upload is not accepted")
		}
		if next != nil {
			return next(r, value)
		}
		return nil
	}
}

// uploadedFile はリクエストで送られたファイル. 中身は一時ファイル (Path) に書いてある.
type uploadedFile struct {
	Name        string // 送られたファイル名
	Path        string
	Size        int64
	ContentType string
}

// form はリクエストのパラメータ. クエリ文字列と本文 (urlencoded / multipart) を合わせたもの
// (同じ名前なら本文を優先する. PHP の $_REQUEST と同じ). post は本文のパラメータだけ ($_POST).
type form struct {
	url.Values
	post    url.Values
	files   map[string]*uploadedFile
	tempDir string
}

// file は name で送られたファイル. 無ければ nil.
func (f *form) file(name string) *uploadedFile {
	return f.files[name]
}

// has は name のパラメータがあるか (空文字列でも true).
func (f *form) has(name string) bool {
	_, ok := f.Values[name]
	return ok
}

// cleanup は一時ファイルを消す.
func (f *form) cleanup() {
	if f.tempDir != "" {
		os.RemoveAll(f.tempDir)
	}
}

// parseForm はリクエストのパラメータを読む. multipart のファイルはメモリに載せず,
// 一時ディレクトリ (TMPDIR) のファイルに書く (数 GB のパッケージを受けるため).
// 呼び出し側は使い終わったら cleanup を呼ぶ.
// fileCheck は multipart のファイルを一時ファイルに書く前に呼ばれ, それまでに読んだパラメータ
// (value) で受け付けてよいか確かめる. エラーを返すとそこで読むのをやめる
// (API キーが無効なアップロードをディスクに書かないため).
type fileCheck func(r *http.Request, value func(name string) (string, bool)) error

func parseForm(w http.ResponseWriter, r *http.Request, check fileCheck) (*form, error) {
	f := &form{Values: r.URL.Query(), post: url.Values{}, files: map[string]*uploadedFile{}}
	ct, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.Method != http.MethodPost && r.Method != http.MethodPut || ct != "multipart/form-data" {
		r.Body = http.MaxBytesReader(w, r.Body, maxFormValues)
		if err := r.ParseForm(); err != nil {
			return nil, badRequest("invalid form: " + err.Error())
		}
		f.post = r.PostForm
		for k, v := range r.PostForm {
			f.Values[k] = v
		}
		return f, nil
	}
	if params["boundary"] == "" {
		return nil, badRequest("multipart boundary is missing")
	}
	if err := f.readMultipart(r, multipart.NewReader(r.Body, params["boundary"]), check); err != nil {
		f.cleanup()
		return nil, err
	}
	return f, nil
}

func (f *form) readMultipart(r *http.Request, mr *multipart.Reader, check fileCheck) error {
	body := url.Values{}
	valueBytes := 0
	nfiles, nparts := 0, 0
	value := func(name string) (string, bool) {
		if v, ok := body[name]; ok && len(v) > 0 {
			return v[0], true
		}
		if v, ok := f.Values[name]; ok && len(v) > 0 {
			return v[0], true
		}
		return "", false
	}
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return badRequest("invalid multipart: " + err.Error())
		}
		if nparts++; nparts > maxFormParts {
			return badRequest("too many parts")
		}
		// パートのヘッダ (名前を含む) も, 値と同じ上限に数える (空の値やファイルのパートも)
		for k, vs := range p.Header {
			for _, v := range vs {
				valueBytes += len(k) + len(v)
			}
		}
		if valueBytes > maxFormValues {
			return badRequest("form values too large")
		}
		name := p.FormName()
		if name == "" {
			p.Close()
			continue
		}
		if !hasFilenameParam(p) {
			b, err := io.ReadAll(io.LimitReader(p, int64(maxFormValues-valueBytes+1)))
			if err != nil {
				return fmt.Errorf("read form value %s: %w", name, err)
			}
			valueBytes += len(b)
			if valueBytes > maxFormValues {
				return badRequest("form values too large")
			}
			body.Add(name, string(b))
			continue
		}
		if p.FileName() == "" {
			// ファイルが選ばれていない <input type="file"> (filename="")
			p.Close()
			continue
		}
		// 同じ名前のファイルが何度来ても上限を超えないよう, パートの数で数える
		if nfiles++; nfiles > maxFormFiles {
			return badRequest("too many files")
		}
		if check != nil {
			if err := check(r, value); err != nil {
				return err
			}
		}
		uf, err := f.saveFile(p)
		if err != nil {
			return err
		}
		f.files[name] = uf
	}
	f.post = body
	for k, v := range body {
		f.Values[k] = v
	}
	return nil
}

func hasFilenameParam(p *multipart.Part) bool {
	_, params, _ := mime.ParseMediaType(p.Header.Get("Content-Disposition"))
	_, ok := params["filename"]
	return ok
}

func (f *form) saveFile(p *multipart.Part) (*uploadedFile, error) {
	if f.tempDir == "" {
		dir, err := os.MkdirTemp("", "emlauncher-upload-")
		if err != nil {
			return nil, err
		}
		f.tempDir = dir
	}
	out, err := os.CreateTemp(f.tempDir, "file-")
	if err != nil {
		return nil, err
	}
	n, err := io.Copy(out, p)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("receive file %s: %w", p.FileName(), err)
	}
	ct := p.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/octet-stream"
	}
	return &uploadedFile{
		Name:        filepath.Base(strings.ReplaceAll(p.FileName(), `\`, "/")),
		Path:        out.Name(),
		Size:        n,
		ContentType: ct,
	}, nil
}
