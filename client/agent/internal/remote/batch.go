// batch.go 提交最多10个视频并校验服务器实际处理的前缀；业务失败与未处理尾项分开。
// 不把HTTP200当作跟踪确认，限流冷却与单条请求共享。见 docs/client-batch-follow.md。
package remote

import (
	"context"
	"time"
)

// BatchLimit 限制客户端每次提交的原始目标数，服务器可进一步缩小实际处理前缀。
const BatchLimit = 10

// BatchTarget 只上传类型和ID，不携带私人扫描资料或本地关注状态。
type BatchTarget struct {
	Kind string `json:"type"`
	ID   string `json:"id"`
}

// BatchResult.Results 只包含已处理前缀；调用方须保留并继续处理忽略的尾项。
type BatchResult struct {
	Results []BatchTargetResult
}

// BatchTargetResult 的成功项必须有已确认的Status，失败原因单独保留。
type BatchTargetResult struct {
	Status *Status
	Error  *Error
}

// SubmitBatch 不查询逐项状态；已有任务由服务器幂等确认。结果不一致时整批不作成功确认。
func (c *Client) SubmitBatch(ctx context.Context, base string, targets []BatchTarget) (BatchResult, error) {
	invalid := func() (BatchResult, error) {
		return BatchResult{}, &Error{Message: "服务器批量应答不完整或目标不匹配，请核对后重试。", Status: 502, Code: "INVALID_RESPONSE", Stage: "transport", Outcome: "unknown"}
	}
	if len(targets) < 1 || len(targets) > BatchLimit {
		return BatchResult{}, &Error{Message: "每批需要1至10个目标。", Status: 400, Outcome: "not_applied"}
	}
	var reply struct {
		Received  *int `json:"received"`
		Processed *int `json:"processed"`
		Ignored   *int `json:"ignored"`
		Results   []struct {
			Index      *int    `json:"index"`
			Kind       string  `json:"kind"`
			ID         string  `json:"id"`
			OK         *bool   `json:"ok"`
			Code       string  `json:"code"`
			Target     *Status `json:"target"`
			Stage      string  `json:"stage"`
			Outcome    string  `json:"outcome"`
			Error      string  `json:"error"`
			RetryAfter int     `json:"retry_after_seconds"`
		} `json:"results"`
	}
	if err := c.call(ctx, base, "POST", "/targets", map[string]any{"targets": targets}, &reply); err != nil {
		return BatchResult{}, err
	}
	if reply.Received == nil || reply.Processed == nil || reply.Ignored == nil || *reply.Received != len(targets) || *reply.Processed < 1 || *reply.Processed > len(targets) || *reply.Ignored != len(targets)-*reply.Processed || len(reply.Results) != *reply.Processed {
		return invalid()
	}
	result := BatchResult{}
	for i, r := range reply.Results {
		input := targets[i]
		if r.Index == nil || *r.Index != i || r.Kind != input.Kind || r.ID != input.ID || r.OK == nil || r.Code == "" {
			return invalid()
		}
		if r.Target != nil && r.Target.normalize(input.Kind, input.ID) != nil {
			return invalid()
		}
		entry := BatchTargetResult{Status: r.Target}
		if *r.OK {
			if r.Code != "OK" || r.Error != "" || r.Target == nil || !r.Target.Tracking || r.Target.TrackingState != "active" || r.Outcome != "confirmed" {
				return invalid()
			}
		} else {
			if r.Code == "OK" {
				return invalid()
			}
			message := r.Error
			if message == "" || len(message) > 500 {
				message = "服务器未确认跟踪，请重试。"
			}
			retry := time.Duration(max(0, min(r.RetryAfter, 900))) * time.Second
			if r.Code == "RATE_LIMITED" {
				retry = max(retry, time.Second)
				c.cooldown(retry)
			}
			entry.Error = &Error{Message: message, Status: 502, Code: r.Code, Stage: r.Stage, Outcome: r.Outcome, Target: r.Target, RetryAfter: retry}
		}
		result.Results = append(result.Results, entry)
	}
	return result, nil
}
