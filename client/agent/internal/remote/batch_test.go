// batch_test.go 验证逐项确认、截断、畸形应答和共享限流，不访问平台。
package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func batchTestEntry(i int, target BatchTarget) map[string]any {
	return map[string]any{"index": i, "kind": target.Kind, "id": target.ID, "ok": true, "code": "OK", "outcome": "confirmed", "stage": "confirm", "target": Status{Kind: target.Kind, ID: target.ID, Tracking: true, TrackingState: "active", Recorded: true}}
}

func TestBatchSubmissionValidatesPrefixAndBusinessFailures(t *testing.T) {
	targets := []BatchTarget{{"video", "BV17x411w7KC"}, {"video", "BV1oa41137pj"}, {"creator", "123"}}
	client := New(nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/targets" || r.Header.Get("Cookie") != "" || r.Header.Get("Accept") != "application/json" {
			t.Error("unexpected request", r.Method, r.URL.Path, r.Header)
		}
		var input struct{ Targets []BatchTarget }
		if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.Targets) != 3 {
			t.Error("not a batch")
		}
		failed := batchTestEntry(1, targets[1])
		failed["ok"], failed["code"], failed["outcome"], failed["error"], failed["retry_after_seconds"] = false, "RATE_LIMITED", "not_applied", "busy", 2
		delete(failed, "target")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"received": 3, "processed": 2, "ignored": 1, "results": []any{batchTestEntry(0, targets[0]), failed}})
	}))
	defer server.Close()
	result, err := client.SubmitBatch(context.Background(), server.URL, targets)
	if err != nil || len(result.Results) != 2 || result.Results[0].Status == nil || result.Results[0].Error != nil || result.Results[1].Error.Code != "RATE_LIMITED" || result.Results[1].Error.Outcome != "not_applied" || time.Until(client.next) < time.Second {
		t.Fatal(result, err)
	}
}

func TestBatchSubmissionRejectsUnconfirmedOrMismatchedResponses(t *testing.T) {
	for _, mode := range []string{"counts", "zero", "missing_result", "index", "identity", "missing_ok", "paused", "unknown", "business_failure_as_success"} {
		t.Run(mode, func(t *testing.T) {
			target := BatchTarget{"video", "BV17x411w7KC"}
			entry := batchTestEntry(0, target)
			body := map[string]any{"received": 1, "processed": 1, "ignored": 0, "results": []any{entry}}
			switch mode {
			case "counts":
				body["ignored"] = 1
			case "zero":
				body["processed"], body["ignored"], body["results"] = 0, 1, []any{}
			case "missing_result":
				body["results"] = []any{}
			case "index":
				entry["index"] = 1
			case "identity":
				entry["id"] = "different"
			case "missing_ok":
				delete(entry, "ok")
			case "paused":
				entry["target"] = Status{Kind: target.Kind, ID: target.ID, TrackingState: "paused"}
			case "unknown":
				entry["outcome"] = "unknown"
			case "business_failure_as_success":
				entry["code"] = "TARGET_PAUSED"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(body)
			}))
			defer server.Close()
			if result, err := New(nil).SubmitBatch(context.Background(), server.URL, []BatchTarget{target}); err == nil || len(result.Results) != 0 {
				t.Fatal("unconfirmed result accepted", result, err)
			}
		})
	}
}
