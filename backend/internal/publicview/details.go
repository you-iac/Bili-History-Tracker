// details.go 提供公开只读详情外壳和共享展示资源；数据通过既有只读 API 按需读取。
// 只共享 client/frontend 的纯展示模块，不复用 Agent 的关注或发现控制器。见 docs/public-details.md。
package publicview

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"bili-history-tracker/client/frontend"
)

type detailPage struct{ CSS, DetailCSS, JS, Kind, ID, Return, Original string }

func (s *Server) detailAssets() error {
	names := []string{"view.mjs", "trend.mjs", "detail.mjs"}
	bundle := map[string][]byte{}
	hash := sha256.New()
	for _, name := range names {
		var data []byte
		var err error
		if name == "detail.mjs" {
			data, err = files.ReadFile("assets/" + name)
			// 源码测试直接导入Agent模块，打包时把固定导入改为同一白名单资源目录。
			data = bytes.ReplaceAll(data, []byte("../../../../client/frontend/"), []byte("./"))
		} else {
			data, err = frontend.ReadOnlyFiles.ReadFile(name)
		}
		if err != nil {
			return err
		}
		bundle[name] = data
		_, _ = hash.Write([]byte(name))
		_, _ = hash.Write(data)
	}
	prefix := fmt.Sprintf("/public-assets/%x/", hash.Sum(nil)[:6])
	for _, name := range names {
		s.assets[prefix+name] = asset{data: bundle[name], contentType: "text/javascript; charset=utf-8"}
	}
	s.detailJS = prefix + "detail.mjs"
	css, err := files.ReadFile("assets/detail.css")
	if err != nil {
		return err
	}
	digest := sha256.Sum256(css)
	s.detailCSS = fmt.Sprintf("/public-assets/%x-detail.css", digest[:6])
	s.assets[s.detailCSS] = asset{data: css, contentType: "text/css; charset=utf-8"}
	return nil
}

func detailURL(kind, id, back string) string {
	path := "/view/" + kind + "/" + url.PathEscape(id)
	if back != "" {
		path += "?from=" + url.QueryEscape(back)
	}
	return path
}

func returnURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || u.IsAbs() || u.Host != "" || u.Path != "/" || strings.HasPrefix(raw, "//") {
		return "/"
	}
	if _, err := parseQuery(u.Query()); err != nil {
		return "/"
	}
	return u.String()
}

// ServeDetail 只渲染静态外壳；标识由 publicapi 校验，保留 /detail 原JSON契约。
func (s *Server) ServeDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", 405)
		return
	}
	kind, id := r.PathValue("type"), r.PathValue("id")
	if kind != "creator" && kind != "video" {
		http.NotFound(w, r)
		return
	}
	data := detailPage{CSS: s.css, DetailCSS: s.detailCSS, JS: s.detailJS, Kind: kind, ID: id, Return: returnURL(r.URL.Query().Get("from")), Original: sourceURL(kind, id)}
	var output bytes.Buffer
	if err := s.templates.ExecuteTemplate(&output, "detail", data); err != nil {
		http.Error(w, "详情暂时无法显示。", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; style-src 'self'; script-src 'self'; img-src https://*.hdslb.com https://*.biliimg.com; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	if r.Method != "HEAD" {
		_, _ = w.Write(output.Bytes())
	}
}
