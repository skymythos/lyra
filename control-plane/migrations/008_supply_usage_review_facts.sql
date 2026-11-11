-- Preserve bounded native usage when a claimed supply request cannot be priced.
-- The provider and spend-budget holds remain in place until a valid confirmation.
CREATE TABLE IF NOT EXISTS supply_usage_review_facts (
    reservation_id uuid NOT NULL REFERENCES supply_reservations(id),
    api_key_id bigint NOT NULL REFERENCES api_keys(id),
    request_id uuid NOT NULL,
    payload_hash char(64) NOT NULL,
    provider_usage jsonb NOT NULL,
    tool_facts jsonb,
    report_facts jsonb NOT NULL,
    reason varchar(100) NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    PRIMARY KEY (reservation_id, payload_hash),
    CONSTRAINT supply_usage_review_usage_object CHECK (jsonb_typeof(provider_usage) = 'object' AND octet_length(provider_usage::text) <= 65536),
    CONSTRAINT supply_usage_review_tool_facts_object CHECK (tool_facts IS NULL OR (jsonb_typeof(tool_facts) = 'object' AND octet_length(tool_facts::text) <= 65536)),
    CONSTRAINT supply_usage_review_facts_object CHECK (jsonb_typeof(report_facts) = 'object' AND octet_length(report_facts::text) <= 16384),
    CONSTRAINT supply_usage_review_reason CHECK (reason IN ('usage_pricing_unsupported','supply_usage_family_mismatch'))
);
CREATE INDEX IF NOT EXISTS idx_supply_usage_review_pending ON supply_usage_review_facts (received_at, reservation_id) WHERE resolved_at IS NULL;
