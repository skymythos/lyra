-- Keep successful reserved executions unconfirmed when the provider ID is absent or untrusted.
ALTER TABLE supply_usage_review_facts
    DROP CONSTRAINT IF EXISTS supply_usage_review_reason;
ALTER TABLE supply_usage_review_facts
    ADD CONSTRAINT supply_usage_review_reason CHECK (reason IN (
        'usage_pricing_unsupported',
        'supply_usage_family_mismatch',
        'supply_upstream_request_id_untrusted'
    ));
