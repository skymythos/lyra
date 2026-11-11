-- Version 1 rows retain their original family-only and live target semantics.
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS contract_version integer NOT NULL DEFAULT 1;
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS candidate_protocols jsonb;
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS request_contract jsonb;
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS upstream_protocol varchar(64);
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS target_base_url text;
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS target_credential_digest varchar(64);
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'supply_reservations_v2_contract' AND conrelid = 'supply_reservations'::regclass) THEN
    ALTER TABLE supply_reservations ADD CONSTRAINT supply_reservations_v2_contract CHECK (
      (contract_version = 1 AND candidate_protocols IS NULL AND request_contract IS NULL AND upstream_protocol IS NULL AND target_base_url IS NULL AND target_credential_digest IS NULL)
      OR (contract_version = 2 AND entry_protocol IS NOT NULL AND candidate_protocols IS NOT NULL AND jsonb_typeof(candidate_protocols) = 'array' AND request_contract IS NOT NULL AND jsonb_typeof(request_contract) = 'object' AND upstream_protocol IS NOT NULL AND target_base_url IS NOT NULL AND target_credential_digest IS NOT NULL)
    );
  END IF;
END $$;
