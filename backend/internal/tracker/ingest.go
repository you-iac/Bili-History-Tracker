// ingest.go 复用单视频查询与保存链路，先验证作者归属，再关注所选视频。
// 批量协调由 discovery 用例负责；不在作者资料采集后自动发现视频。
// 设计说明：docs/video-discovery.md。
package tracker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"bili-history-tracker/backend/internal/source"
	"bili-history-tracker/backend/internal/storage"
)

// GetCreatorVideoPage 透传平台注册的可选分页能力，不解释平台游标。
func (t *Tracker) GetCreatorVideoPage(ctx context.Context, platform, id, cursor string) (source.CreatorVideoPage, error) {
	if platform != t.platform {
		return source.CreatorVideoPage{}, &source.Error{Kind: source.UnsupportedPlatform, Platform: platform}
	}
	pager, ok := t.queries.(interface {
		GetCreatorVideoPage(context.Context, string, string, string) (source.CreatorVideoPage, error)
	})
	if !ok {
		return source.CreatorVideoPage{}, &source.Error{Kind: source.UnsupportedOperation, Platform: platform}
	}
	return pager.GetCreatorVideoPage(ctx, platform, id, cursor)
}

// IngestVideo 校验公开详情的作者后复用持久化。返回 added/existing/rejected；
// 同一目标正在采集时返回可稍后显式重试的错误，不并发写入同一内容。
func (t *Tracker) IngestVideo(ctx context.Context, creator, id string, interval time.Duration) (string, error) {
	if err := t.beginTarget("video", id, false); err != nil {
		return "failed", err
	}
	defer t.endTarget("video", id)
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(t.workCtx, cancel)
	defer stop()
	defer cancel()
	states, err := t.store.VideoStates(ctx, t.platform, []string{id})
	if err != nil {
		return "failed", err
	}
	// 本地成功观测可验证已有目标归属；待首次采集的目标仍须查询详情。
	if states[id].Recorded && states[id].CreatorID != creator {
		return "rejected", nil
	}
	if states[id].Subscribed && states[id].Recorded {
		return "existing", nil
	}
	started := time.Now()
	video, err := t.queries.GetVideo(ctx, t.platform, id)
	if err != nil {
		return "failed", err
	}
	if video.Platform != t.platform || video.ID != id || video.Creator.ID != creator {
		return "rejected", nil
	}
	if states[id].Subscribed {
		return "existing", nil
	}
	target := storage.Target{Platform: t.platform, TargetType: "video", TargetID: id, IntervalSeconds: int64(interval.Seconds())}
	_, err = t.persistVideo(ctx, target, video, started)
	if err != nil {
		return "failed", err
	}
	if err = t.store.AddTarget(ctx, t.platform, "video", id, interval, time.Now()); err != nil {
		return "failed", err
	}
	if err = t.store.MarkTargetRun(ctx, target, time.Now(), time.Now().Add(interval)); err != nil {
		return "failed", err
	}
	t.recordOutcome(target, "ok")
	if states[id].Recorded {
		return "existing", nil
	}
	return "added", nil
}

// persistVideo 供定时采集与显式导入共用指纹、版本、指标和成功日志处理。
// started 是上游查询开始时刻，用于让成功日志和失败日志使用同一耗时口径。
func (t *Tracker) persistVideo(ctx context.Context, target storage.Target, video source.Video, started time.Time) (storage.SaveResult, error) {
	fingerprint, err := storage.VideoFingerprint(video.Raw)
	if err != nil {
		return storage.SaveResult{}, err
	}
	return t.saveVideoSnapshot(ctx, t.store, video, fingerprint, func(result storage.SaveResult) {
		t.log.Add(Entry{Time: started, Level: "info", Target: targetLabel(target), Action: "query_video", Message: "ok", Detail: fmt.Sprintf("seq=%d name=%s", result.Seq, video.Title), DurationMS: sinceMS(started), VersionAdded: result.VersionAdded})
	}, func(err error) {
		t.logMetricFailure("video", video.ID, err)
	})
}

type videoSnapshotStore interface {
	SaveVideo(context.Context, source.Video, storage.Fingerprint) (storage.SaveResult, error)
	RecordMetric(context.Context, string, string, string, string, time.Time, int64) error
}

// saveVideoSnapshot 保存已校验的视频资料，再写同一 UTC 日窗口内有值的指标。
// onSaved 在资料提交后、指标写入前记录成功日志。onMetricError 为 nil 时返回首个指标错误；
// 普通采集传入告警回调，遇到错误后继续尝试其他指标。
func (t *Tracker) saveVideoSnapshot(ctx context.Context, store videoSnapshotStore, video source.Video, fingerprint storage.Fingerprint, onSaved func(storage.SaveResult), onMetricError func(error)) (storage.SaveResult, error) {
	result, err := store.SaveVideo(ctx, video, fingerprint)
	if err != nil {
		return result, errors.Join(ErrTargetStorage, err)
	}
	onSaved(result)
	window := dayWindow(time.Now())
	for _, metric := range []struct {
		name  string
		value *int64
	}{{"view", video.ViewCount}, {"comment", video.CommentCount}} {
		if metric.value == nil {
			continue
		}
		if err := store.RecordMetric(ctx, t.platform, "video", video.ID, metric.name, window, *metric.value); err != nil {
			if onMetricError == nil {
				return result, errors.Join(ErrTargetStorage, err)
			}
			onMetricError(err)
		}
	}
	return result, nil
}
