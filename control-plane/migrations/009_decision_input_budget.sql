-- Decision requests use an operator-owned billable input ceiling per offer.
ALTER TABLE supply_providers DROP CONSTRAINT IF EXISTS supply_providers_base_urls_check;
ALTER TABLE supply_providers
    ADD CONSTRAINT supply_providers_base_urls_check CHECK (
        jsonb_typeof(base_urls) = 'object'
        AND base_urls - ARRAY['openai', 'anthropic', 'gemini', 'typesafe']::text[] = '{}'::jsonb
        AND (NOT base_urls ? 'openai' OR jsonb_typeof(base_urls -> 'openai') = 'string')
        AND (NOT base_urls ? 'anthropic' OR jsonb_typeof(base_urls -> 'anthropic') = 'string')
        AND (NOT base_urls ? 'gemini' OR jsonb_typeof(base_urls -> 'gemini') = 'string')
        AND (NOT base_urls ? 'typesafe' OR jsonb_typeof(base_urls -> 'typesafe') = 'string')
        AND COALESCE(NULLIF(btrim(base_urls ->> 'openai'), ''),
                     NULLIF(btrim(base_urls ->> 'anthropic'), ''),
                     NULLIF(btrim(base_urls ->> 'gemini'), ''),
                     NULLIF(btrim(base_urls ->> 'typesafe'), '')) IS NOT NULL
    );
ALTER TABLE supply_providers DROP CONSTRAINT IF EXISTS supply_providers_protocol_check;
ALTER TABLE supply_providers
    ADD CONSTRAINT supply_providers_protocol_check CHECK (protocol IN ('openai','anthropic','gemini','typesafe'));

ALTER TABLE supply_model_offers
    ADD COLUMN IF NOT EXISTS max_billable_input_tokens bigint;
ALTER TABLE supply_model_offers
    DROP CONSTRAINT IF EXISTS supply_model_offers_max_billable_input_tokens_check;
ALTER TABLE supply_model_offers
    ADD CONSTRAINT supply_model_offers_max_billable_input_tokens_check
    CHECK (max_billable_input_tokens IS NULL OR max_billable_input_tokens > 0);

-- The canonical schema has no reservation output CHECK; add a mode-specific one.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'supply_reservations_decision_output_check'
                   AND conrelid = 'supply_reservations'::regclass) THEN
        ALTER TABLE supply_reservations
            ADD CONSTRAINT supply_reservations_decision_output_check
            CHECK (contract_version <> 2 OR
                   CASE WHEN request_contract->>'budget_mode' = 'decision_input'
                        THEN max_output_tokens = 0 ELSE max_output_tokens > 0 END);
    END IF;
END $$;
