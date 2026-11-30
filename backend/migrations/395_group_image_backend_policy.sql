-- Per-group image backend policy: {"order":[backendID...], "disabled":[backendID...]}
ALTER TABLE groups ADD COLUMN IF NOT EXISTS image_backend_policy JSONB;
