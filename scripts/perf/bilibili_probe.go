// Command bilibili-probe 对已有目标做有界、匿名、只读的 B站视频资料接口测量。
// 每档固定 30 秒，均匀发请求；明确限流或访问受限即停止升压，恢复仅低频探测。
// 不加载 Cookie、不轮换出口、不更新业务库；范围、导出与结果口径见 scripts/perf/README.md。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const apiRoot = "https://api.bilibili.com"

var videoID = regexp.MustCompile(`^BV[1-9A-HJ-NP-Za-km-z]{10}$`)
var cst = time.FixedZone("Asia/Shanghai", 8*3600)

type target struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Enabled int    `json:"enabled"`
	Result  string `json:"result"`
}

type observation struct {
	At         time.Time `json:"at"`
	Target     string    `json:"target"`
	Status     int       `json:"http_status"`
	Code       *int      `json:"upstream_code,omitempty"`
	Class      string    `json:"class"`
	DurationMS float64   `json:"duration_ms"`
	Bytes      int       `json:"bytes"`
	RetryAt    time.Time `json:"retry_at,omitempty"`
	Error      string    `json:"error,omitempty"`
	Finished   time.Time `json:"finished"`
}

func (o observation) blocked() bool {
	return o.Class == "rate_limited" || o.Class == "access_restricted"
}

func retryAt(value string, now time.Time) time.Time {
	if n, err := strconv.ParseInt(value, 10, 64); err == nil && n >= 0 && n <= int64((365*24*time.Hour)/time.Second) {
		return now.Add(time.Duration(n) * time.Second)
	}
	if at, err := http.ParseTime(value); err == nil {
		return at
	}
	return time.Time{}
}

func classify(status int, body []byte, id string) (string, *int) {
	if status == 429 {
		return "rate_limited", nil
	}
	if status == 401 || status == 403 || status == 412 {
		return "access_restricted", nil
	}
	if status != 200 {
		return "http_error", nil
	}
	var response struct {
		Code *int `json:"code"`
		Data struct {
			BVID string `json:"bvid"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &response) != nil || response.Code == nil {
		return "invalid_response", nil
	}
	switch *response.Code {
	case 0:
		if response.Data.BVID != id {
			return "identity_mismatch", response.Code
		}
		return "ok", response.Code
	case -509, -799:
		return "rate_limited", response.Code
	case -101, -102, -403, -412, -352:
		return "access_restricted", response.Code
	case -404, 62002, 62004, 62012:
		return "resource_unavailable", response.Code
	default:
		return "api_error", response.Code
	}
}

func query(ctx context.Context, client *http.Client, base string, t target) observation {
	o := observation{At: time.Now().In(cst), Target: t.ID}
	endpoint := base + "/x/web-interface/view?" + url.Values{"bvid": {t.ID}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		o.Class, o.Error, o.Finished = "request_error", err.Error(), time.Now().In(cst)
		return o
	}
	req.Header.Set("User-Agent", "Bili-History-Tracker/0.1")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", "https://space.bilibili.com/")
	resp, err := client.Do(req)
	if err != nil {
		o.Class, o.Error = "transport_error", err.Error()
		if ctx.Err() != nil {
			o.Class = "cancelled"
		}
	} else {
		o.Status, o.RetryAt = resp.StatusCode, retryAt(resp.Header.Get("Retry-After"), time.Now())
		if resp.StatusCode == 429 || resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 412 {
			// 限制已由响应头确定，正文卡住或格式异常不能覆盖这个信号。
			o.Class, o.Code = classify(resp.StatusCode, nil, t.ID)
			resp.Body.Close()
		} else {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
			resp.Body.Close()
			o.Bytes = len(body)
			if readErr != nil {
				o.Class, o.Error = "read_error", readErr.Error()
				if ctx.Err() != nil {
					o.Class = "cancelled"
				}
			} else if len(body) > 2<<20 {
				o.Class = "oversize_response"
			} else {
				o.Class, o.Code = classify(resp.StatusCode, body, t.ID)
			}
		}
	}
	o.Finished = time.Now().In(cst)
	o.DurationMS = float64(o.Finished.Sub(o.At)) / float64(time.Millisecond)
	return o
}

type round struct {
	Requested           int            `json:"requested"`
	Started             time.Time      `json:"started"`
	Finished            time.Time      `json:"finished"`
	Sent                int            `json:"sent"`
	CompletedInWindow   int            `json:"completed_in_window"`
	OK                  int            `json:"ok"`
	SuccessfulInWindow  int            `json:"successful_in_window"`
	Classes             map[string]int `json:"classes"`
	SkippedBusy         int            `json:"skipped_busy"`
	StartsPerSecond     float64        `json:"starts_per_second"`
	SuccessfulPerSecond float64        `json:"successful_per_second"`
	EndToEndPerSecond   float64        `json:"end_to_end_successful_per_second"`
	DrainSeconds        float64        `json:"drain_seconds"`
	P50MS               float64        `json:"p50_ms"`
	P95MS               float64        `json:"p95_ms"`
	StoppedEarly        bool           `json:"stopped_early"`
	BlockedBy           *observation   `json:"blocked_by,omitempty"`
	Stable              bool           `json:"stable"`
	Observations        []observation  `json:"observations"`
}

func waitUntil(ctx context.Context, at time.Time) bool {
	d := time.Until(at)
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func quantile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sort.Float64s(values)
	return values[int(math.Ceil(p*float64(len(values))))-1]
}

// measure 的 duration 可由回归测试缩短；CLI 真实测量固定使用 30 秒。
// 客户端资源不够时跳过计划槽，不在窗口结束后补发并伪造已达到的速率。
func measure(parent context.Context, client *http.Client, base string, pool []target, cursor *int, count int, duration time.Duration, concurrency int) round {
	r := round{Requested: count, Started: time.Now().In(cst), Classes: map[string]int{}}
	end := r.Started.Add(duration)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var blocked atomic.Bool
	var once sync.Once
	var stop *observation
	var wg sync.WaitGroup
	results := make(chan observation, count)
	sem := make(chan struct{}, concurrency)
	for i := 0; i < count; i++ {
		at := r.Started.Add(time.Duration(i) * duration / time.Duration(count))
		if !waitUntil(ctx, at) || !time.Now().Before(end) || blocked.Load() {
			break
		}
		select {
		case sem <- struct{}{}:
		default:
			r.SkippedBusy++
			continue
		}
		t := pool[*cursor%len(pool)]
		*cursor += 1
		r.Sent++
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			o := query(ctx, client, base, t)
			results <- o
			if o.blocked() {
				once.Do(func() { copy := o; stop = &copy; blocked.Store(true); cancel() })
			}
		}()
	}
	if !blocked.Load() {
		waitUntil(ctx, end)
	}
	wg.Wait()
	close(results)
	r.Finished = time.Now().In(cst)
	r.BlockedBy = stop
	r.StoppedEarly = blocked.Load() || parent.Err() != nil
	durations := []float64{}
	for o := range results {
		r.Observations = append(r.Observations, o)
		r.Classes[o.Class]++
		if !o.Finished.After(end) {
			r.CompletedInWindow++
		}
		if o.Class == "ok" {
			r.OK++
			if !o.Finished.After(end) {
				r.SuccessfulInWindow++
			}
			durations = append(durations, o.DurationMS)
		}
	}
	sort.Slice(r.Observations, func(i, j int) bool { return r.Observations[i].At.Before(r.Observations[j].At) })
	r.P50MS = quantile(append([]float64(nil), durations...), .5)
	r.P95MS = quantile(durations, .95)
	r.StartsPerSecond = float64(r.Sent) / duration.Seconds()
	r.SuccessfulPerSecond = float64(r.SuccessfulInWindow) / duration.Seconds()
	r.EndToEndPerSecond = float64(r.OK) / r.Finished.Sub(r.Started).Seconds()
	r.DrainSeconds = math.Max(0, r.Finished.Sub(end).Seconds())
	// 末尾请求跨窗口完成是正常收尾；单独统计，不把它计为窗口内吞吐或上游失败。
	r.Stable = !r.StoppedEarly && r.Sent == count && r.OK == count
	return r
}

type report struct {
	Version            string        `json:"version"`
	Scope              string        `json:"scope"`
	Started            time.Time     `json:"started"`
	Finished           time.Time     `json:"finished"`
	TargetsFile        string        `json:"targets_file"`
	TargetCount        int           `json:"eligible_video_targets"`
	RequestCeiling     int           `json:"request_ceiling"`
	ClientConcurrency  int           `json:"client_concurrency"`
	RequestTimeoutMS   int           `json:"request_timeout_ms"`
	Requests           int           `json:"requests"`
	Baseline           observation   `json:"baseline"`
	Rounds             []round       `json:"rounds"`
	Recovery           []observation `json:"recovery"`
	PostLoad           []observation `json:"post_load_checks"`
	PostLoadOutcome    string        `json:"post_load_outcome,omitempty"`
	PlannedCounts      []int         `json:"planned_counts_per_30s"`
	ContinueNetwork    bool          `json:"continue_network_errors"`
	HighestStableCount int           `json:"highest_stable_count_per_30s"`
	Outcome            string        `json:"outcome"`
	RecoveryOutcome    string        `json:"recovery_outcome"`
	Notes              []string      `json:"notes"`
}

func roundCounts(explicit string, max int) ([]int, error) {
	counts := []int{}
	if explicit != "" {
		for _, v := range strings.Split(explicit, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, errors.New("counts must be integers")
			}
			counts = append(counts, n)
		}
	} else {
		if max < 10 || max > 90 || (max-10)%5 != 0 {
			return nil, errors.New("invalid max-count")
		}
		for n := 10; n <= max; n += 5 {
			counts = append(counts, n)
		}
	}
	total, previous := 0, 0
	for _, n := range counts {
		if n < 1 || n > 90 || n <= previous {
			return nil, errors.New("counts must increase and stay within 1..90")
		}
		total += n
		previous = n
	}
	// 基线1次、负载后2次、受限后最多4次探测，全部计入400次硬预算。
	if total+7 > 400 {
		return nil, errors.New("planned counts exceed total request budget; select fewer rounds with -counts")
	}
	return counts, nil
}

func onlyNetworkFailures(r round) bool {
	if r.Sent != r.Requested || r.SkippedBusy > 0 || r.BlockedBy != nil || r.StoppedEarly {
		return false
	}
	for class, count := range r.Classes {
		if count > 0 && class != "ok" && class != "transport_error" && class != "read_error" {
			return false
		}
	}
	return true
}

func postLoadChecks(ctx context.Context, client *http.Client, pool []target, budget time.Duration, r *report, output string) error {
	start := time.Now()
	last := start
	allowed := r.Baseline.RetryAt
	for _, v := range r.Rounds {
		for _, o := range v.Observations {
			if o.RetryAt.After(allowed) {
				allowed = o.RetryAt
			}
		}
	}
	r.PostLoadOutcome = "pending"
	for i, offset := range []time.Duration{time.Minute, 2 * time.Minute} {
		at := nextRecoveryAt(start, last, allowed, offset)
		if at.After(start.Add(10 * time.Minute)) {
			r.PostLoadOutcome = "server_wait_exceeds_observation_window"
			return nil
		}
		fmt.Printf("{\"event\":\"post_load_wait\",\"next_at\":%q}\n", at.In(cst).Format(time.RFC3339))
		if !waitUntil(ctx, at) {
			r.PostLoadOutcome = "interrupted"
			return nil
		}
		o := query(ctx, client, apiRoot, pool[i])
		r.Requests++
		r.PostLoad = append(r.PostLoad, o)
		last = o.Finished
		if o.RetryAt.After(allowed) {
			allowed = o.RetryAt
		}
		fmt.Printf("{\"event\":\"post_load_probe\",\"class\":%q,\"status\":%d}\n", o.Class, o.Status)
		if err := save(output, r); err != nil {
			return err
		}
		if o.blocked() {
			r.Outcome = "postload_restriction_observed"
			r.PostLoadOutcome = "restriction_observed"
			return recoverLowRate(ctx, client, pool, o, budget, r, output)
		}
	}
	r.PostLoadOutcome = "samples_finished"
	return nil
}

func loadPool(filename string) ([]target, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	var rows []target
	if err = json.Unmarshal(data, &rows); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	pool := []target{}
	for _, t := range rows {
		if t.Kind == "video" && t.Enabled == 1 && t.Result == "ok" && videoID.MatchString(t.ID) && !seen[t.ID] {
			pool = append(pool, t)
			seen[t.ID] = true
		}
	}
	if len(pool) < 400 {
		return nil, errors.New("need at least 400 distinct enabled, previously-successful videos")
	}
	rand.New(rand.NewSource(42)).Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	return pool, nil
}

func save(filename string, r *report) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(filename), "probe-report-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(append(data, '\n')); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filename)
}

func nextRecoveryAt(blocked, last, allowed time.Time, offset time.Duration) time.Time {
	at := blocked.Add(offset)
	if allowed.After(at) {
		at = allowed
	}
	if last.Add(time.Minute).After(at) {
		at = last.Add(time.Minute)
	}
	return at
}

func recoverLowRate(ctx context.Context, client *http.Client, pool []target, blocked observation, budget time.Duration, r *report, output string) error {
	if budget <= 0 {
		r.RecoveryOutcome = "not_observed_budget_zero"
		return nil
	}
	end := time.Now().Add(budget)
	allowed := blocked.RetryAt
	last := blocked.Finished
	successes := 0
	for i, offset := range []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute} {
		at := nextRecoveryAt(blocked.Finished, last, allowed, offset)
		if at.After(end) {
			r.RecoveryOutcome = "next_probe_beyond_observation_budget"
			return nil
		}
		fmt.Printf("{\"event\":\"recovery_wait\",\"next_at\":%q}\n", at.In(cst).Format(time.RFC3339))
		if !waitUntil(ctx, at) {
			r.RecoveryOutcome = "interrupted"
			return nil
		}
		o := query(ctx, client, apiRoot, pool[i])
		r.Requests++
		r.Recovery = append(r.Recovery, o)
		last = o.Finished
		if o.RetryAt.After(allowed) {
			allowed = o.RetryAt
		}
		if o.Class == "ok" {
			successes++
		} else {
			successes = 0
		}
		fmt.Printf("{\"event\":\"recovery_probe\",\"class\":%q,\"status\":%d}\n", o.Class, o.Status)
		if err := save(output, r); err != nil {
			return err
		}
		if successes >= 2 {
			r.RecoveryOutcome = "two_sparse_successes_capacity_not_retested"
			return nil
		}
	}
	r.RecoveryOutcome = "observation_budget_finished"
	return nil
}

func run() error {
	input := flag.String("targets", "", "JSON exported read-only from the diagnostic database")
	out := flag.String("out", "", "output report JSON (payload and Cookie are never stored)")
	live := flag.Bool("live", false, "send bounded anonymous requests to api.bilibili.com")
	maxCount := flag.Int("max-count", 60, "highest requested count per 30s, 10..60 in increments of 5")
	explicitCounts := flag.String("counts", "", "explicit increasing counts per 30s, for example 60,90; overrides max-count")
	concurrency := flag.Int("concurrency", 2, "client in-flight bound, 1..32; request rate is still paced")
	continueNetwork := flag.Bool("continue-network-errors", false, "record transport/body timeouts and continue the explicitly bounded profile; never continue on restriction or API errors")
	postChecks := flag.Bool("post-load-checks", false, "after a non-restricted profile, check low-rate access at +1/+2 minutes")
	recovery := flag.Duration("recovery-budget", 10*time.Minute, "sparse observation budget after restriction, 0..10m")
	flag.Parse()
	if flag.NArg() != 0 || *input == "" || *out == "" {
		return errors.New("provide -targets and -out; no positional arguments")
	}
	if *recovery < 0 || *recovery > 10*time.Minute || *concurrency < 1 || *concurrency > 32 {
		return errors.New("invalid bounded measurement settings")
	}
	counts, err := roundCounts(*explicitCounts, *maxCount)
	if err != nil {
		return err
	}
	pool, err := loadPool(*input)
	if err != nil {
		return err
	}
	if !*live {
		fmt.Printf("dry_run eligible_videos=%d counts=%v/30s max_concurrency=%d live_requests=0\n", len(pool), counts, *concurrency)
		return nil
	}
	if err = os.MkdirAll(filepath.Dir(*out), 0755); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxConnsPerHost = *concurrency
	transport.MaxIdleConnsPerHost = *concurrency
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	r := report{Version: "bilibili-probe/v2", Scope: "current execution-host egress; anonymous video metadata only; no universal or production-IP limit claim",
		Started: time.Now().In(cst), TargetsFile: *input, TargetCount: len(pool), RequestCeiling: 400, ClientConcurrency: *concurrency, RequestTimeoutMS: 10000,
		PlannedCounts: counts, ContinueNetwork: *continueNetwork,
		Notes: []string{"30-second evenly-spaced rounds; bounded client concurrency", "Stable means all planned starts and successful responses; in-window completions and end-to-end drain rates are separate", "No Cookie, alternate host, redirect following, automatic request retry or origin rotation", "A clean 30s round only proves this sampled window, not sustainable maximum capacity", "Sparse successful recovery probes do not prove full-rate recovery"}}
	r.Baseline = query(ctx, client, apiRoot, pool[0])
	r.Requests++
	if r.Baseline.Class != "ok" {
		r.Outcome = "baseline_not_successful_no_load_ramp"
		if r.Baseline.blocked() {
			if err = recoverLowRate(ctx, client, pool, r.Baseline, *recovery, &r, *out); err != nil {
				return err
			}
		}
	} else {
		cursor := 1
		r.Outcome = "ceiling_reached_no_restriction_observed"
		for _, count := range counts {
			if ctx.Err() != nil {
				r.Outcome = "interrupted"
				break
			}
			v := measure(ctx, client, apiRoot, pool, &cursor, count, 30*time.Second, *concurrency)
			r.Rounds = append(r.Rounds, v)
			r.Requests += v.Sent
			if v.Stable {
				r.HighestStableCount = count
			}
			fmt.Printf("{\"event\":\"round_finished\",\"requested\":%d,\"sent\":%d,\"ok\":%d,\"p95_ms\":%.1f,\"stable\":%v,\"blocked\":%v}\n", count, v.Sent, v.OK, v.P95MS, v.Stable, v.BlockedBy != nil)
			if err = save(*out, &r); err != nil {
				return err
			}
			if ctx.Err() != nil {
				r.Outcome = "interrupted"
				break
			}
			if v.BlockedBy != nil {
				r.Outcome = "restriction_observed_ramp_stopped"
				if err = recoverLowRate(ctx, client, pool, *v.BlockedBy, *recovery, &r, *out); err != nil {
					return err
				}
				break
			}
			if !v.Stable {
				if *continueNetwork && onlyNetworkFailures(v) {
					fmt.Println("{\"event\":\"network_errors_recorded_profile_continues\"}")
					continue
				}
				r.Outcome = "client_or_query_failure_stopped_no_further_ramp"
				break
			}
		}
	}
	if *postChecks && ctx.Err() == nil && r.Baseline.Class == "ok" && r.Outcome != "restriction_observed_ramp_stopped" {
		if err = postLoadChecks(ctx, client, pool, *recovery, &r, *out); err != nil {
			return err
		}
	}
	if len(r.Recovery) == 0 && r.RecoveryOutcome == "" {
		r.RecoveryOutcome = "no_restriction_observed_not_applicable"
	}
	r.Finished = time.Now().In(cst)
	if r.Requests > r.RequestCeiling {
		return errors.New("internal request budget exceeded")
	}
	if err = save(*out, &r); err != nil {
		return err
	}
	fmt.Printf("{\"event\":\"finished\",\"outcome\":%q,\"recovery_outcome\":%q,\"requests\":%d,\"highest_stable_count\":%d}\n", r.Outcome, r.RecoveryOutcome, r.Requests, r.HighestStableCount)
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
