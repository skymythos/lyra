-- Explicit flat rates apply to all cache-write tokens regardless of TTL.
-- Existing offers and reservations remain unconfigured; NULL rates are unknown.
ALTER TABLE supply_models ADD COLUMN IF NOT EXISTS employee_cache_write_flat_price numeric(38,18) CHECK (employee_cache_write_flat_price >= 0);
ALTER TABLE supply_model_offers ADD COLUMN IF NOT EXISTS cache_write_flat_price numeric(38,18) CHECK (cache_write_flat_price >= 0);
ALTER TABLE supply_model_offers ADD COLUMN IF NOT EXISTS cache_write_pricing_contract text NOT NULL DEFAULT '' CHECK (cache_write_pricing_contract IN ('', 'flat_total_v1'));
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS cache_write_flat_price numeric(38,18) CHECK (cache_write_flat_price >= 0);
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS employee_cache_write_flat_price numeric(38,18) CHECK (employee_cache_write_flat_price >= 0);
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS cache_write_pricing_contract text NOT NULL DEFAULT '' CHECK (cache_write_pricing_contract IN ('', 'flat_total_v1'));
