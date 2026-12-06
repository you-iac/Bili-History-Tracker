// uploads.go 为后台提供独立投稿分页，不读取或改变用户手动扫描的单任务状态。
// Cookie 变更使在途结果失效；签名仅在本机短期复用。见 docs/client-new-uploads.md。
package scanner

import (
	"context"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
)

// UploadsConfigured 让后台在未配置 Cookie 时安静等待，不为每个 UP 累积失败和退避。
func (s *Service) UploadsConfigured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cookie != "" && !s.closed
}

// UploadPage 只读取指定 UP 的一页投稿；手动扫描运行时让出，避免后台抢占扫描。
func (s *Service) UploadPage(ctx context.Context, uid string, page int) (bilibili.Page, error) {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	s.mu.Lock()
	if s.closed || s.configuring || s.busy() {
		s.mu.Unlock()
		return bilibili.Page{}, conflict()
	}
	cookie := s.cookie
	s.mu.Unlock()
	if cookie == "" {
		return bilibili.Page{}, &bilibili.Error{Code: "login_required", Message: "请在设置中配置 B站 Cookie。"}
	}
	if cookie != s.uploadCookie || time.Now().After(s.uploadKeysUntil) {
		_, keys, err := s.api.Login(ctx, cookie)
		if err != nil {
			return bilibili.Page{}, err
		}
		s.uploadKeys, s.uploadCookie, s.uploadKeysUntil = keys, cookie, time.Now().Add(15*time.Minute)
	}
	result, err := s.api.Videos(ctx, cookie, uid, page, s.uploadKeys)
	if err != nil {
		s.uploadKeysUntil = time.Time{}
		return result, err
	}
	s.mu.Lock()
	valid := !s.closed && s.cookie == cookie && !s.configuring
	s.mu.Unlock()
	if !valid {
		return bilibili.Page{}, conflict()
	}
	return result, ctx.Err()
}

// SetUploadRequestInterval 将共享 B站适配器的实际请求节流用于所有后台来源。
func (s *Service) SetUploadRequestInterval(interval time.Duration) {
	if api, ok := s.api.(interface{ SetRequestInterval(time.Duration) }); ok {
		api.SetRequestInterval(interval)
	}
}
