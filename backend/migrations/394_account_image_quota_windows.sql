-- Per-account, per-backend image quota snapshots (passive observation).
-- remaining is nullable: an unknown quota must never be read as zero.
CREATE TABLE IF NOT EXISTS account_image_quota_windows (
    id BIGSERIAL PRIMARY KEY,
    account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    backend_id VARCHAR(32) NOT NULL,
    quota_kind VARCHAR(32) NOT NULL,
    window_kind VARCHAR(16) NOT NULL DEFAULT 'unknown',
    limit_total INT,
    remaining INT,
    used INT,
    resets_at TIMESTAMPTZ,
    window_started_at TIMESTAMPTZ,
    observed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    source VARCHAR(32) NOT NULL DEFAULT '',
    confidence VARCHAR(16) NOT NULL DEFAULT 'estimated',
    last_error_code VARCHAR(64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (account_id, backend_id, quota_kind)
);

CREATE INDEX IF NOT EXISTS idx_account_image_quota_backend_remaining ON account_image_quota_windows(backend_id, remaining, resets_at);
CREATE INDEX IF NOT EXISTS idx_account_image_quota_resets_at ON account_image_quota_windows(resets_at);
