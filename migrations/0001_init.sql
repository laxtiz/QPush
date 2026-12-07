-- QPush 初始化表结构（v1）

-- 推送目标：由事件自动采集，不手工填写
CREATE TABLE IF NOT EXISTS targets (
    id               INTEGER PRIMARY KEY,
    type             TEXT    NOT NULL CHECK (type IN ('user', 'group')),
    openid           TEXT    NOT NULL UNIQUE,
    display_name     TEXT    NOT NULL DEFAULT '',

    -- 主动推送权限：-1 未知 / 0 关闭 / 1 开启
    allow_proactive  INTEGER NOT NULL DEFAULT -1
                     CHECK (allow_proactive IN (-1, 0, 1)),
    allow_source     TEXT    NOT NULL DEFAULT '',  -- api | send_result
    allow_checked_at INTEGER NOT NULL DEFAULT 0,
    last_error_code  TEXT    NOT NULL DEFAULT '',

    -- 仅群：接收模式
    recv_msg_setting TEXT    NOT NULL DEFAULT '',
    last_seen        INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL
);

-- 推送 token（对外鉴权）
CREATE TABLE IF NOT EXISTS push_tokens (
    id          INTEGER PRIMARY KEY,
    token_hash  BLOB    NOT NULL UNIQUE,   -- sha256(raw token)
    token_hint  TEXT    NOT NULL,          -- 前 6 位，日志展示用
    target_id   INTEGER NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    name        TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    revoked_at  INTEGER
);

-- 事件去重
CREATE TABLE IF NOT EXISTS event_dedup (
    key      TEXT    PRIMARY KEY,
    seen_at  INTEGER NOT NULL
);

-- 投递记录（所有入站推送都留档，含失败与跳过）
CREATE TABLE IF NOT EXISTS deliveries (
    id            INTEGER PRIMARY KEY,
    req_id        TEXT    NOT NULL UNIQUE,
    token_id      INTEGER,
    target_id     INTEGER,
    source_format TEXT    NOT NULL,
    msg_type      INTEGER NOT NULL,
    status        TEXT    NOT NULL
                  CHECK (status IN ('queued','sending','ok','failed','skipped_disabled')),
    attempts      INTEGER NOT NULL DEFAULT 0,
    fallback      INTEGER NOT NULL DEFAULT 0,
    qq_code       TEXT    NOT NULL DEFAULT '',
    error         TEXT    NOT NULL DEFAULT '',
    payload       BLOB,
    payload_bytes INTEGER NOT NULL DEFAULT 0,
    truncated     INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL,
    finished_at   INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_dedup_seen      ON event_dedup(seen_at);
CREATE INDEX IF NOT EXISTS idx_tokens_target   ON push_tokens(target_id);
CREATE INDEX IF NOT EXISTS idx_deliveries_time ON deliveries(created_at);
CREATE INDEX IF NOT EXISTS idx_deliveries_stat ON deliveries(status);
CREATE INDEX IF NOT EXISTS idx_deliveries_tgt  ON deliveries(target_id);
