-- Decisions cache writes are 30-minute writes and are included in input tokens.
-- NULL means the rate is unknown; zero is an explicit free rate.
ALTER TABLE supply_models ADD COLUMN IF NOT EXISTS employee_cache_write_price numeric(38,18) CHECK (employee_cache_write_price >= 0);
ALTER TABLE supply_model_offers ADD COLUMN IF NOT EXISTS cache_write_price numeric(38,18) CHECK (cache_write_price >= 0);
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS employee_cache_write_price numeric(38,18) CHECK (employee_cache_write_price >= 0);
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS cache_write_price numeric(38,18) CHECK (cache_write_price >= 0);
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS cache_write_tokens integer NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0);
