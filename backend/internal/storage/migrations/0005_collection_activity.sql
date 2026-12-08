-- 0005: 为 videos 预留评论数，并保存每半小时采集统计、成功耗时与积压摘要。
-- 评论数语义与 view_count 相同：未知为 NULL，真实零为 0；采集已接入，读取/展示后续接入。
ALTER TABLE videos ADD COLUMN comment_count INTEGER CHECK (comment_count >= 0);

-- 每半小时保存调度结果和积压摘要，时间单位为 Unix 毫秒。
CREATE TABLE collection_activity (
    platform TEXT NOT NULL,
    start_at INTEGER NOT NULL CHECK (start_at >= 0 AND start_at % 1800000 = 0),
    success INTEGER NOT NULL CHECK (success >= 0),
    failure INTEGER NOT NULL CHECK (failure >= 0),
    success_duration_ms INTEGER NOT NULL CHECK (success_duration_ms >= 0),
    observed_ms INTEGER NOT NULL CHECK (observed_ms BETWEEN 0 AND 1800000),
    backlog_last INTEGER,
    backlog_peak INTEGER,
    sampled_at INTEGER,
    write_id TEXT NOT NULL,
    PRIMARY KEY (platform, start_at)
);
