-- Record which image backend produced each usage row and error row.
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS image_backend VARCHAR(32);
ALTER TABLE ops_error_logs ADD COLUMN IF NOT EXISTS image_backend VARCHAR(32);
