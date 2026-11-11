-- NULL retains legacy protocol discovery; an empty array explicitly configures no protocols.
ALTER TABLE supply_models ADD COLUMN IF NOT EXISTS exposed_protocols jsonb;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'supply_models_exposed_protocols_array' AND conrelid = 'supply_models'::regclass) THEN
    ALTER TABLE supply_models ADD CONSTRAINT supply_models_exposed_protocols_array CHECK (exposed_protocols IS NULL OR jsonb_typeof(exposed_protocols) = 'array');
  END IF;
END $$;
