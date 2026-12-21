// 面向 SQLite 工具和本地 Agent 的读取接口。只追加视图和字幕表，不重写已有互动记录。
package download

const readableSchema = `
CREATE VIEW IF NOT EXISTS comments AS
 SELECT id,json_extract(CAST(data AS TEXT),'$.UID') AS uid,
 json_extract(CAST(data AS TEXT),'$.Name') AS username,
 json_extract(CAST(data AS TEXT),'$.Text') AS content,likes,
 json_extract(CAST(data AS TEXT),'$.Replies') AS reply_count,
 json_extract(CAST(data AS TEXT),'$.Pinned') AS pinned,
 ms AS published_at,status,first AS first_seen,last AS last_seen
 FROM records WHERE scope='评论' AND root='0';
CREATE VIEW IF NOT EXISTS replies AS
 SELECT id,root AS root_id,json_extract(CAST(data AS TEXT),'$.Parent') AS parent_id,
 json_extract(CAST(data AS TEXT),'$.UID') AS uid,
 json_extract(CAST(data AS TEXT),'$.Name') AS username,
 json_extract(CAST(data AS TEXT),'$.Text') AS content,likes,
 ms AS published_at,status,first AS first_seen,last AS last_seen
 FROM records WHERE scope='评论' AND root<>'0';
CREATE VIEW IF NOT EXISTS danmaku AS
 SELECT scope AS cid,id,ms AS time_ms,json_extract(CAST(data AS TEXT),'$.Text') AS content,
 json_extract(CAST(data AS TEXT),'$.Time') AS published_at,
 json_extract(CAST(data AS TEXT),'$.Mode') AS mode,json_extract(CAST(data AS TEXT),'$.Color') AS color,
 json_extract(CAST(data AS TEXT),'$.Font') AS font_size,status,first AS first_seen,last AS last_seen
 FROM records WHERE scope<>'评论';
CREATE VIEW IF NOT EXISTS changes AS
 SELECT run,scope,id,kind,at AS changed_at,old AS previous_value FROM change_events;
CREATE TABLE IF NOT EXISTS subtitles(
 cid TEXT NOT NULL,track TEXT NOT NULL,language TEXT NOT NULL,source TEXT NOT NULL,
 seq INTEGER NOT NULL,start_ms INTEGER NOT NULL,end_ms INTEGER NOT NULL,content TEXT NOT NULL,
 PRIMARY KEY(cid,track,seq));
CREATE INDEX IF NOT EXISTS subtitle_time ON subtitles(cid,track,start_ms);
CREATE VIEW IF NOT EXISTS schema_info AS
 SELECT 1 AS version,'comments' AS dataset,'主评论，id 为平台评论 ID，reply_count 为平台报告数，published_at、first_seen、last_seen 为 Unix 秒，status 为本地可见状态' AS description
 UNION ALL SELECT 1,'replies','回复，root_id 关联 comments.id，parent_id 指向被回复评论，时间为 Unix 秒'
 UNION ALL SELECT 1,'danmaku','分 P 弹幕，cid 对应 manifest.json 的 Parts，time_ms 为播放毫秒，其他时间为 Unix 秒'
 UNION ALL SELECT 1,'changes','互动变更，scope 为评论或分 P 的 cid，changed_at 为 Unix 秒'
 UNION ALL SELECT 1,'subtitles','分 P 字幕，track 为轨道，source 为人工或 AI，seq 从 1 开始，start_ms 和 end_ms 为播放毫秒';`
