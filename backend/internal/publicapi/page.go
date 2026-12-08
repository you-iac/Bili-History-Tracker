// page.go 只负责 HTML 根入口、JSON 兼容协商和独立公开页接入，不复用管理处理器。
// 明确的 /api/overview 始终返回原 JSON，其他 API 不受 Accept 协商影响。见 docs/public-overview.md。
package publicapi

import (
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) overviewPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Vary", "Accept")
	if wantsJSON(r.Header.Get("Accept")) {
		s.clientOverview(w, r)
		return
	}
	s.page.ServeHTTP(w, r)
}

// 浏览器或无偏好请求默认 HTML；显式 JSON 可按 q 权重优先，q=0 不视为接受。
func wantsJSON(accept string) bool {
	jsonQuality, htmlQuality := -1.0, -1.0
	for _, part := range strings.Split(accept, ",") {
		media, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil {
			continue
		}
		quality := 1.0
		if raw, ok := params["q"]; ok {
			quality, err = strconv.ParseFloat(raw, 64)
			if err != nil || math.IsNaN(quality) || quality < 0 || quality > 1 {
				continue
			}
		}
		switch strings.ToLower(media) {
		case "application/json":
			jsonQuality = max(jsonQuality, quality)
		case "text/html", "application/xhtml+xml":
			htmlQuality = max(htmlQuality, quality)
		}
	}
	return jsonQuality > 0 && jsonQuality >= htmlQuality
}
