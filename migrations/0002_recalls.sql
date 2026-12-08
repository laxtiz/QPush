-- 待撤回消息（含 token 的推送地址消息）
CREATE TABLE IF NOT EXISTS pending_recalls (
    id          INTEGER PRIMARY KEY,
    target_type TEXT    NOT NULL CHECK (target_type IN ('user', 'group')),
    openid      TEXT    NOT NULL,
    message_id  TEXT    NOT NULL UNIQUE,
    due_at      INTEGER NOT NULL,
    status      TEXT    NOT NULL DEFAULT 'pending'
                CHECK (status IN ('pending', 'ok', 'expired', 'failed')),
    attempts    INTEGER NOT NULL DEFAULT 0,
    last_error  TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    finished_at INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_recalls_due ON pending_recalls(status, due_at);
