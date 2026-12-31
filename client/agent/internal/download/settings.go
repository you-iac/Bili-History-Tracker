// 下载偏好只写工作目录的 config.json 的 downloads 段。任务保留入队时解析后的执行范围。
package download

import (
	"bili-history-tracker/client/agent/internal/localstate"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Settings 是详情一键下载的默认选项。工具目录只接受用户明确保存的值。
type Settings struct {
	Root      string          `json:"root"`
	Tools     string          `json:"tools"`
	Video     bool            `json:"video"`
	Comments  bool            `json:"comments"`
	Danmaku   bool            `json:"danmaku"`
	Subtitles bool            `json:"subtitles"`
	Subtitle  SubtitleOptions `json:"subtitle_options"`
	Height    int             `json:"height"`
	Parts     string          `json:"parts"`
	CommentRule
}

// CommentRule 只筛选主楼。Limit 沿用旧配置的 hot_limit 字段，现也适用于按时间排序。
type CommentRule struct {
	Mode           string `json:"comment_mode"`
	LimitMode      string `json:"limit_mode"`
	Limit          int    `json:"hot_limit"`
	Percent        int    `json:"percent"`
	ReplyFilter    string `json:"reply_filter"`
	MinLikes       int64  `json:"min_likes"`
	ReplyMode      string `json:"reply_mode"`
	RootsFirst     bool   `json:"roots_first"`
	SmartStop      bool   `json:"smart_stop"`
	EmptyPageLimit int    `json:"empty_page_limit"`
}

const defaultEmptyPageLimit = 3

func defaultRule() CommentRule {
	return CommentRule{Mode: "hot", LimitMode: "count", Limit: 100, Percent: 30, ReplyFilter: "any", MinLikes: 10, ReplyMode: "preview", RootsFirst: true, EmptyPageLimit: defaultEmptyPageLimit}
}

func defaults() Settings {
	return Settings{Root: defaultRoot(), Video: true, Comments: true, Danmaku: true, Subtitles: true, Subtitle: defaultSubtitleOptions(), Height: 1080, Parts: "all", CommentRule: defaultRule()}
}

func (v Settings) validate() error {
	for _, p := range []string{v.Root, v.Tools} {
		if p != "" && (!filepath.IsAbs(p) || strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") || strings.ContainsRune(p, 0)) {
			return errors.New("目录必须是本机绝对路径")
		}
	}
	if v.Root == "" {
		return errors.New("请设置视频根目录")
	}
	if !v.Video && !v.Comments && !v.Danmaku && !v.Subtitles {
		return errors.New("至少选择一项下载内容")
	}
	if v.Height < 144 || v.Height > 4320 {
		return errors.New("画质上限应为 144 至 4320")
	}
	if v.Parts != "all" && v.Parts != "first" {
		return errors.New("分 P 选项无效")
	}
	if v.Subtitles {
		if err := v.Subtitle.validate(); err != nil {
			return err
		}
	}
	return v.CommentRule.validate()
}

func (v CommentRule) validate() error {
	if v.EmptyPageLimit < 1 || v.EmptyPageLimit > 1000 {
		return errors.New("智能停止的连续页数应为 1 至 1000")
	}
	if v.LimitMode != "count" && v.LimitMode != "percent" && v.LimitMode != "all" && v.LimitMode != "page" {
		return errors.New("主评论范围无效")
	}
	if v.Percent < 1 || v.Percent > 100 {
		return errors.New("主评论百分比应为 1 至 100")
	}
	if v.ReplyFilter != "any" && v.ReplyFilter != "with" && v.ReplyFilter != "without" {
		return errors.New("回复条件无效")
	}
	if v.MinLikes < 0 || v.MinLikes > 2147483647 {
		return errors.New("最低点赞数应为 0 至 2147483647")
	}
	if v.ReplyMode != "none" && v.ReplyMode != "preview" && v.ReplyMode != "page" && v.ReplyMode != "all" {
		return errors.New("楼中楼范围无效")
	}
	if v.Mode != "hot" && v.Mode != "recent" && v.Mode != "full" {
		return errors.New("评论模式无效")
	}
	if v.Limit < 1 || v.Limit > 1000 {
		return errors.New("主评论上限应为 1 至 1000")
	}
	return nil
}

func (v Settings) options(info Info) Options {
	o := Options{BV: info.Bvid, Video: v.Video, Comments: v.Comments, Danmaku: v.Danmaku, Subtitles: v.Subtitles, Subtitle: v.Subtitle, Height: v.Height, Full: v.Comments && v.Mode == "full"}
	if v.Comments {
		o.Rule = &v.CommentRule
		o.applyRule()
	}
	if o.Video || o.Danmaku || o.Subtitles {
		for _, p := range info.Pages {
			o.Pages = append(o.Pages, p.Page)
			if v.Parts == "first" {
				break
			}
		}
	}
	return o
}

// 旧队列没有 Rule，继续按原始任务语义执行，不继承后来配置的门槛。
func (o Options) rule() CommentRule {
	v := defaultRule()
	v.MinLikes = 0
	if o.Rule != nil {
		v = *o.Rule
	} else if o.Full {
		v.Mode = "full"
	} else if o.HotLimit > 0 {
		v.Limit = o.HotLimit
	} else {
		v.Mode, v.LimitMode, v.ReplyMode = "recent", "page", "page"
	}
	if v.Mode == "full" {
		v.LimitMode, v.ReplyFilter, v.MinLikes, v.ReplyMode = "all", "any", 0, "all"
	}
	if v.ReplyFilter == "without" {
		v.ReplyMode = "none"
	}
	if v.LimitMode != "count" {
		v.Limit = 0
	}
	if v.LimitMode != "percent" {
		v.Percent = 0
	}
	// 完整核对和百分比都需要整个主列表。无效的选项不参与队列去重。
	if v.Mode == "full" || v.LimitMode == "page" || v.LimitMode == "percent" {
		v.SmartStop = false
	}
	if !v.SmartStop {
		v.EmptyPageLimit = 0
	}
	if v.ReplyMode == "none" || v.ReplyMode == "preview" {
		v.RootsFirst = false
	}
	return v
}

func (o *Options) applyRule() {
	v := o.rule()
	o.Full = v.Mode == "full"
	o.HotLimit = 0
	if v.Mode == "hot" {
		o.HotLimit = v.Limit
	}
}

var help = map[string]string{
	"downloads.subtitles": "按分 P 获取已有字幕。subtitle_options 中 human、ai 选择来源，languages 填 all、zh 或逗号分隔的语言代码，srt、database、raw 分别保存外挂、时间轴和原始 JSON。",
	"new_uploads":         "enabled 启用新投稿，lookback_days 为回看天数（1–90），check_interval_hours 为检查间隔（1–720 小时），max_pages_per_round 为每轮页数（1–100）。",
	"scheduler":           "tick_seconds 为调度间隔（30–600 秒），min_request_interval_ms 为平台请求的最小间隔（800–60000 毫秒）。",
	"downloads":           "仅影响新任务。root 为视频根目录，tools 为工具目录，使用本机绝对路径。video、comments、danmaku、subtitles 至少开启一项。parts 选 all 或 first，height 为最高画质 144–4320。",
	"comment_mode":        "hot 按平台热度，recent 按最新，full 完整核对全部主楼和回复（忽略筛选与上限）。",
	"limit_mode":          "先按点赞和回复条件筛选主楼。count 取前 hot_limit 条（1–1000），percent 读完所有主楼再取符合条件的前 percent %（1–100，向上取整），page 只读首页，all 不限。",
	"min_likes":           "主楼最低点赞数，含边界。0 不限，1 仅有赞，10 表示至少 10 赞。",
	"smart_stop":          "默认关闭。开启后，连续 empty_page_limit 页（1–1000，默认 3）无新增匹配主评论时停止翻页，可能漏掉后面的匹配项。仅 count 和 all 生效，完整核对除外。分页异常独立重试 3 次。",
	"reply_filter":        "any 不限，with 只要有回复的主楼，without 只要无回复的主楼。",
	"reply_mode":          "none 只存主楼，preview 随列表保存回复，page 逐楼请求第一页，all 逐楼请求全部。roots_first=true 在额外请求回复前优先保存所有入选主楼。",
	"_comment":            "可在顶层 _comment 中保留自定义说明。请使用标准 JSON，勿填入 Cookie 或密钥。",
}

// 与目录切换共用 Service.mu。仅修改 downloads，保留调度配置和外部说明。
type document map[string]json.RawMessage

func readDocument(path string) (document, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return nil, err
	}
	var doc document
	if err = localstate.DecodeConfig(b, &doc); err != nil {
		return nil, err
	}
	return doc, nil
}

func decodeSettings(b []byte) (Settings, error) {
	v := defaults()
	var fields map[string]json.RawMessage
	if err := localstate.DecodeConfig(b, &fields); err != nil {
		return v, errors.New("请检查 config.json 中 downloads 的格式和字段")
	}
	for key, val := range fields {
		if string(val) == "null" {
			return v, errors.New("下载字段 " + key + " 不能为空")
		}
	}
	if err := localstate.DecodeConfig(b, &v); err != nil {
		return v, errors.New("请检查 config.json 中 downloads 的格式和字段")
	}
	if fields["subtitles"] == nil {
		v.Subtitles = v.Video
	}
	return v, v.validate()
}

func (s *Service) readSettings() (Settings, error) {
	doc, err := readDocument(filepath.Join(s.dir(), "config.json"))
	if err != nil {
		return Settings{}, errors.New("请检查工作目录的 config.json，文件缺失、格式错误或超过 64 KiB")
	}
	if doc["downloads"] == nil {
		return Settings{}, errors.New("缺少下载设置，请检查 config.json 或旧 config/downloads.json")
	}
	return decodeSettings(doc["downloads"])
}

func (s *Service) writeSettings(v Settings) error {
	doc, err := readDocument(filepath.Join(s.dir(), "config.json"))
	if err != nil {
		return err
	}
	return s.publishSettings(doc, v)
}

func (s *Service) publishSettings(doc document, v Settings) error {
	if err := v.validate(); err != nil {
		return err
	}
	v.Root = filepath.Clean(v.Root)
	doc["downloads"], _ = json.Marshal(v)
	// 保存旧版配置时补充新说明，不改写用户已有的注释。
	notes := map[string]string{}
	if doc["_help"] == nil || json.Unmarshal(doc["_help"], &notes) == nil && notes != nil {
		for key, value := range help {
			if _, ok := notes[key]; !ok {
				notes[key] = value
			}
		}
		doc["_help"], _ = json.Marshal(notes)
	}
	b, e := json.MarshalIndent(doc, "", "  ")
	if e != nil || len(b)+1 > 64<<10 {
		return errors.New("config.json 超过 64 KiB，未保存")
	}
	return publish(s.dir(), "config.json", doc)
}

// 原配置优先于旧队列目录。配置损坏时不覆盖，允许启动后继续本地回放。
func (s *Service) initSettings(raw []byte) error {
	var legacy struct{ Root, Tools string }
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &legacy); err != nil {
			return err
		}
	}
	doc, err := readDocument(filepath.Join(s.dir(), "config.json"))
	// 统一文件由后台初始化，缺失或故意移除时不得偷偷恢复默认任务。
	if err != nil {
		return nil
	}
	if doc["downloads"] == nil {
		v := defaults()
		old, e := readDocument(filepath.Join(s.dir(), "config", "downloads.json"))
		switch {
		case e == nil:
			b, _ := json.Marshal(old)
			v, e = decodeSettings(b)
			if e != nil {
				return nil
			}
			// 原来的“最新一页”同时读取每楼一页回复。
			if v.Mode == "recent" && old["limit_mode"] == nil {
				v.LimitMode, v.ReplyMode = "page", "page"
			}
		case errors.Is(e, os.ErrNotExist):
			if legacy.Root != "" {
				v.Root = legacy.Root
			}
			v.Tools = legacy.Tools
		default:
			return nil
		}
		if v.Root == "" {
			return nil
		}
		if e = s.publishSettings(doc, v); e != nil {
			return e
		}
	} else if _, err = decodeSettings(doc["downloads"]); err != nil {
		return nil
	}
	if legacy.Root != "" || legacy.Tools != "" {
		return s.save()
	}
	return nil
}
