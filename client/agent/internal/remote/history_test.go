// history_test.go 验证批量历史协议的身份、采样顺序和显式兜底边界。
package remote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestVideoHistoryComments(t *testing.T) {
	const id = "BV17x411w7KC"
	for _, tc := range []struct {
		comments string
		ok       bool
	}{
		{"", true},
		{`,"comments":{"points":[{"at":4,"value":0}],"truncated":true}`, true},
		{`,"comments":{"points":null}`, false},
		{`,"comments":{"points":[{"at":4,"value":-1}]}`, false},
		{`,"comments":{"points":[{"at":4,"value":0},{"at":4,"value":1}]}`, false},
	} {
		t.Run(tc.comments, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				metrics := `"points":[{"at":1,"value":22}]` + tc.comments
				if r.Method == "POST" {
					w.Write([]byte(`{"items":[{"kind":"video","id":"BV17x411w7KC",` + metrics + `}]}`))
					return
				}
				w.Write([]byte(`{"item":{"kind":"video","id":"BV17x411w7KC"},"metrics":{` + metrics + `}}`))
			}))
			defer server.Close()
			c := New(nil)
			_, batchErr := c.MetricsBatch(t.Context(), server.URL, "video", []string{id}, nil)
			_, pageErr := c.HistoryPage(t.Context(), server.URL, "video", id, 1, 0, "30")
			if (batchErr == nil) != tc.ok || (pageErr == nil) != tc.ok {
				t.Fatalf("batch=%v page=%v", batchErr, pageErr)
			}
		})
	}
}

func TestBatchHistoryValidatesIdentityAndFallback(t *testing.T) {
	for _, body := range []string{
		`{"items":[{"kind":"creator","id":"2","points":[]}]}`,
		`{"items":[{"kind":"creator","id":"1","points":null}]}`,
		`{"items":[{"kind":"creator","id":"1","points":[{"at":2,"value":1},{"at":1,"value":2}]}]}`,
		`{"items":[{"kind":"creator","id":"1","points":[],"fallback":{"kind":"creator","id":"1"}}]}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(body))
		}))
		_, err := New(nil).MetricsBatch(context.Background(), server.URL, "creator", []string{"1"}, nil)
		server.Close()
		if err == nil {
			t.Fatal("invalid response accepted", body)
		}
	}
}
