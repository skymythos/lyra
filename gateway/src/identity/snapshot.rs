//! Trusted identity state.
//!
//! Adapters decode Redis hashes into the `*Wire` types, then convert them at
//! the boundary.  Request code only receives the validated domain types below;
//! a partial Redis hash must therefore never become a usable identity.

use super::ModelMetadata;
use std::collections::BTreeMap;
use std::fmt;

use async_trait::async_trait;
use serde::{Deserialize, Serialize};
use thiserror::Error;
use zeroize::Zeroizing;

pub(crate) type ApiKeyId = i64;
pub(crate) type Generation = i64;

/// The Redis `rate_limit_contract_version` accepted by the Go compatibility
/// baseline. It is distinct from the Gateway/Redis quota coordination protocol.
pub(crate) const REDIS_RATE_LIMIT_CONTRACT_VERSION: u32 = 2;

/// Raw snapshot after transport decoding, before contract validation.
///
/// A Redis adapter is intentionally responsible for translating hashes and
/// their CSV/JSON fields into this shape.  Keeping that parsing out of the
/// domain avoids treating Redis-specific absence/default semantics as trusted.
#[derive(Clone, Deserialize, Eq, PartialEq, Serialize)]
pub(crate) struct ApiKeySnapshotWire {
    pub apikey_id: ApiKeyId,
    pub config: ApiKeyConfigWire,
    #[serde(default)]
    pub spend: SpendWire,
}

/// Raw `rl:apikey:{id}:cfg` facts.
#[derive(Clone, Deserialize, Eq, PartialEq, Serialize)]
pub(crate) struct ApiKeyConfigWire {
    pub status: String,
    pub user_id: String,
    #[serde(default)]
    pub api_key_id: String,
    #[serde(default)]
    pub supply_enabled: bool,
    #[serde(default)]
    pub workspace_id: String,
    #[serde(default)]
    pub lyra_enabled: bool,
    #[serde(default)]
    pub lyra_models_raw: String,
    #[serde(default)]
    pub lyra_policy_raw: String,
    pub upstream_base_url: String,
    pub upstream_api_key: String,
    #[serde(default)]
    pub authorized_models: Vec<String>,
    #[serde(default)]
    pub authorized_models_present: bool,
    #[serde(default)]
    pub allowed_models: Vec<String>,
    #[serde(default)]
    pub fallback_mode: Option<FallbackMode>,
    #[serde(default)]
    pub fallback_chains: Option<Vec<FallbackChainWire>>,
    #[serde(default)]
    pub fallback_models: Vec<String>,
    #[serde(default)]
    pub routing_policy_id: String,
    #[serde(default)]
    pub routing_policy_name: String,
    #[serde(default)]
    pub routing_policy_version: i64,
    #[serde(default)]
    pub model_protocols: BTreeMap<String, Vec<String>>,
    #[serde(default)]
    pub model_metadata: BTreeMap<String, ModelMetadata>,
    #[serde(default)]
    pub model_web_search_adapters: BTreeMap<String, String>,
    #[serde(default)]
    pub max_output_tokens: i64,
    pub rate_limit_contract_version: u32,
    pub rate_limit_version: Generation,
    pub apikey_rpm_limit: i64,
    pub apikey_tpm_limit: i64,
    pub apikey_concurrency_limit: i64,
    #[serde(default)]
    pub day_limit_cents: i64,
    #[serde(default)]
    pub d7_limit_cents: i64,
    #[serde(default)]
    pub d30_limit_cents: i64,
    #[serde(default)]
    pub spend_timezone: String,
    #[serde(default)]
    pub spend_projection_version: Generation,
    pub generation: Generation,
}

/// Raw fallback-chain JSON decoded by the Redis adapter.
#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
pub(crate) struct FallbackChainWire {
    pub primary_model: String,
    #[serde(default)]
    pub fallback_models: Vec<String>,
}

/// Raw spend totals associated with one snapshot read.
#[derive(Clone, Debug, Default, Deserialize, Eq, PartialEq, Serialize)]
pub(crate) struct SpendWire {
    #[serde(default)]
    pub day_cents: i64,
    #[serde(default)]
    pub d7_cents: i64,
    #[serde(default)]
    pub d30_cents: i64,
}

/// A validated snapshot that request code may trust for authorization and
/// forwarding.  It deliberately retains Platform facts instead of pricing or
/// deriving any business state inside Gateway.
#[derive(Clone, Eq, PartialEq)]
pub(crate) struct ApiKeySnapshot {
    pub apikey_id: ApiKeyId,
    pub config: ApiKeyConfig,
    pub spend: Spend,
}

impl fmt::Debug for ApiKeySnapshot {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter
            .debug_struct("ApiKeySnapshot")
            .field("apikey_id", &self.apikey_id)
            .field("config", &self.config)
            .field("spend", &self.spend)
            .finish()
    }
}

/// The original reserve contract and its first supplier-resolved output ceiling.
/// These facts belong to one inference and are absent from cached wire snapshots.
#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct SupplyRequestBudget {
    pub input_bound: i64,
    pub requested_max_output_tokens: Option<i64>,
    pub resolved_max_output_tokens: i64,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct ApiKeyConfig {
    pub status: ApiKeyStatus,
    pub user_id: String,
    pub api_key_id: String,
    pub supply_enabled: bool,
    pub workspace_id: String,
    pub lyra_enabled: bool,
    pub lyra_models_raw: String,
    pub lyra_policy_raw: String,
    pub supply_reservation_id: String,
    pub supply_upstream_model: String,
    pub supply_provider_id: String,
    pub supply_offer_id: String,
    pub supply_attempt: u32,
    pub supply_affinity_version: i64,
    /// Request-local reservation bounds, never populated from the identity wire.
    /// Retries preserve these even after provider output limits rewrite the body.
    pub supply_request_budget: Option<SupplyRequestBudget>,
    pub upstream_base_url: String,
    pub upstream_api_key: ProviderCredential,
    pub authorized_models: Vec<String>,
    pub authorized_models_present: bool,
    pub allowed_models: Vec<String>,
    pub fallback_mode: Option<FallbackMode>,
    /// `None` means the canonical field was absent and legacy fallback parsing
    /// remains allowed; `Some(vec![])` means it was present but had no usable
    /// chain and must not revive the legacy field.
    pub fallback_chains: Option<Vec<FallbackChain>>,
    pub fallback_models: Vec<String>,
    pub routing_policy_id: String,
    pub routing_policy_name: String,
    pub routing_policy_version: i64,
    pub model_protocols: BTreeMap<String, Vec<String>>,
    pub model_metadata: BTreeMap<String, ModelMetadata>,
    pub model_web_search_adapters: BTreeMap<String, String>,
    pub max_output_tokens: i64,
    pub rate_limit_version: Generation,
    pub limits: QuotaLimits,
    pub spend_limits: SpendLimits,
    pub spend_timezone: String,
    pub spend_projection_version: Generation,
    pub generation: Generation,
}

impl ApiKeyConfig {
    /// Platform's explicit API-key entitlement is independent from the
    /// API-key routing allow-list. Missing legacy projections fail closed.
    pub(crate) fn allows_authorized_model(&self, requested: &str) -> bool {
        self.authorized_models_present
            && self
                .authorized_models
                .iter()
                .any(|model| model.trim().eq_ignore_ascii_case(requested.trim()))
    }

    /// Empty allow-lists retain the Go gateway's legacy "all models" meaning.
    pub(crate) fn allows_model(&self, requested: &str) -> bool {
        let requested = requested.trim();
        requested.is_empty()
            || self.allowed_models.is_empty()
            || self
                .allowed_models
                .iter()
                .any(|model| model.trim().eq_ignore_ascii_case(requested))
    }

    pub(crate) fn projected_protocol_support(&self, model: &str, protocol: &str) -> Option<bool> {
        let model = model.trim();
        let protocol = protocol.trim();
        let protocols = self.model_protocols.get(model).or_else(|| {
            self.model_protocols
                .iter()
                .find(|(candidate, _)| candidate.eq_ignore_ascii_case(model))
                .map(|(_, protocols)| protocols)
        })?;
        Some(!protocol.is_empty() && protocols.iter().any(|p| p.eq_ignore_ascii_case(protocol)))
    }

    /// Protocol metadata is fail-closed for fallback candidates.
    pub(crate) fn supports_protocol(&self, model: &str, protocol: &str) -> bool {
        self.projected_protocol_support(model, protocol)
            .unwrap_or(false)
    }

    /// Model-level managed-tool authorization is projected by Platform. An
    /// absent field, empty map, or missing model entry must all fail closed.
    pub(crate) fn allows_web_search(&self, model: &str) -> bool {
        let requested = model.trim();
        !requested.is_empty()
            && self
                .model_web_search_adapters
                .keys()
                .any(|candidate| candidate.trim() == requested)
    }

    pub(crate) fn fallback_candidates(&self, primary: &str, protocol: &str) -> Vec<String> {
        let candidates: Vec<String> = match self.fallback_mode {
            Some(FallbackMode::Auto) => {
                if self.allowed_models.is_empty() {
                    let mut models: Vec<_> = self.model_protocols.keys().cloned().collect();
                    models.sort();
                    models
                } else {
                    self.allowed_models.clone()
                }
            }
            Some(FallbackMode::Explicit) => match &self.fallback_chains {
                Some(chains) => chains
                    .iter()
                    .find(|chain| chain.primary_model.eq_ignore_ascii_case(primary.trim()))
                    .map(|chain| chain.fallback_models.iter().take(7).cloned().collect())
                    .unwrap_or_default(),
                None => self.fallback_models.clone(),
            },
            None => Vec::new(),
        };

        let direct_access_required = !matches!(
            (&self.fallback_mode, &self.fallback_chains),
            (Some(FallbackMode::Explicit), Some(_))
        );
        let mut seen = std::collections::BTreeSet::from([primary.trim().to_ascii_lowercase()]);
        candidates
            .into_iter()
            .map(|candidate| candidate.trim().to_owned())
            .filter(|candidate| !candidate.is_empty())
            .filter(|candidate| seen.insert(candidate.to_ascii_lowercase()))
            .filter(|candidate| !direct_access_required || self.allows_model(candidate))
            .filter(|candidate| self.supports_protocol(candidate, protocol))
            .collect()
    }
}

#[derive(Clone, Copy, Debug, Deserialize, Eq, PartialEq, Serialize)]
#[serde(rename_all = "lowercase")]
pub(crate) enum ApiKeyStatus {
    Active,
    QuotaExceeded,
    Disabled,
    Rotating,
}

#[derive(Clone, Copy, Debug, Deserialize, Eq, PartialEq, Serialize)]
#[serde(rename_all = "lowercase")]
pub(crate) enum FallbackMode {
    Auto,
    Explicit,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct FallbackChain {
    pub primary_model: String,
    pub fallback_models: Vec<String>,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct QuotaLimits {
    pub apikey_rpm: i64,
    pub apikey_tpm: i64,
    pub apikey_concurrency: i64,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct SpendLimits {
    pub day_cents: i64,
    pub d7_cents: i64,
    pub d30_cents: i64,
}

#[derive(Clone, Debug, Default, Eq, PartialEq)]
pub(crate) struct Spend {
    pub day_cents: i64,
    pub d7_cents: i64,
    pub d30_cents: i64,
}

/// Provider credentials are only readable by the provider adapter and never
/// render as plaintext through normal Debug logging.
#[derive(Clone, Eq, PartialEq)]
pub(crate) struct ProviderCredential(Zeroizing<String>);

impl ProviderCredential {
    pub(crate) fn new(value: String) -> Self {
        Self(Zeroizing::new(value))
    }
    pub(crate) fn as_str(&self) -> &str {
        self.0.as_str()
    }
}

impl fmt::Debug for ProviderCredential {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str("ProviderCredential([REDACTED])")
    }
}

#[derive(Debug, Error, Eq, PartialEq)]
pub(crate) enum SnapshotValidationError {
    #[error("apikey_id must be positive")]
    InvalidApiKeyId,
    #[error("user_id must be non-empty")]
    EmptyUserId,
    #[error("upstream_base_url must be non-empty")]
    EmptyUpstreamBaseUrl,
    #[error("upstream_api_key must be non-empty")]
    EmptyUpstreamApiKey,
    #[error("generation must be positive")]
    InvalidGeneration,
    #[error("rate_limit_contract_version {actual} is unsupported")]
    UnsupportedRateLimitContract { actual: u32 },
    #[error("status {actual:?} is unsupported")]
    UnsupportedStatus { actual: String },
    #[error("{field} must not be negative")]
    NegativeValue { field: &'static str },
    #[error("fallback chain primary_model must be non-empty")]
    EmptyFallbackPrimaryModel,
}

/// Storage boundary for RuntimeState. It names the remote operations but does
/// not prescribe Redis standalone/Cluster/TLS mechanics or a fake adapter.
#[allow(
    dead_code,
    reason = "the concrete Redis and hydrate adapter is implemented separately"
)]
#[async_trait]
pub(crate) trait IdentityStore: Send + Sync {
    async fn lookup_apikey_id(
        &self,
        key_hash: [u8; 32],
    ) -> Result<Option<ApiKeyId>, IdentityStoreError>;
    async fn load_snapshot(
        &self,
        apikey_id: ApiKeyId,
    ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError>;
    async fn hydrate_apikey_id(
        &self,
        key_hash: [u8; 32],
    ) -> Result<Option<ApiKeyId>, IdentityStoreError>;
}

/// Adapters retain typed internal causes for logs; request code only receives
/// this deliberately coarse boundary error and cannot leak connection details.
#[allow(
    dead_code,
    reason = "the concrete Redis and hydrate adapter is implemented separately"
)]
#[derive(Clone, Copy, Debug, Error, Eq, PartialEq)]
#[error("identity state unavailable")]
pub(crate) struct IdentityStoreError;

impl TryFrom<ApiKeySnapshotWire> for ApiKeySnapshot {
    type Error = SnapshotValidationError;

    fn try_from(wire: ApiKeySnapshotWire) -> Result<Self, Self::Error> {
        if wire.apikey_id <= 0 {
            return Err(SnapshotValidationError::InvalidApiKeyId);
        }
        let config = ApiKeyConfig::try_from(wire.config)?;
        let spend = Spend::try_from(wire.spend)?;
        Ok(Self {
            apikey_id: wire.apikey_id,
            config,
            spend,
        })
    }
}

impl TryFrom<ApiKeyConfigWire> for ApiKeyConfig {
    type Error = SnapshotValidationError;

    fn try_from(wire: ApiKeyConfigWire) -> Result<Self, Self::Error> {
        let user_id = required(wire.user_id, SnapshotValidationError::EmptyUserId)?;
        let upstream_base_url = if wire.supply_enabled {
            wire.upstream_base_url
        } else {
            required(
                wire.upstream_base_url,
                SnapshotValidationError::EmptyUpstreamBaseUrl,
            )?
        };
        let upstream_api_key = if wire.supply_enabled {
            wire.upstream_api_key
        } else {
            required(
                wire.upstream_api_key,
                SnapshotValidationError::EmptyUpstreamApiKey,
            )?
        };
        if wire.generation <= 0 {
            return Err(SnapshotValidationError::InvalidGeneration);
        }
        if wire.rate_limit_contract_version != REDIS_RATE_LIMIT_CONTRACT_VERSION {
            return Err(SnapshotValidationError::UnsupportedRateLimitContract {
                actual: wire.rate_limit_contract_version,
            });
        }
        let status = parse_status(wire.status)?;
        validate_nonnegative([
            ("apikey_rpm_limit", wire.apikey_rpm_limit),
            ("apikey_tpm_limit", wire.apikey_tpm_limit),
            ("apikey_concurrency_limit", wire.apikey_concurrency_limit),
            ("day_limit_cents", wire.day_limit_cents),
            ("d7_limit_cents", wire.d7_limit_cents),
            ("d30_limit_cents", wire.d30_limit_cents),
            ("max_output_tokens", wire.max_output_tokens),
            ("routing_policy_version", wire.routing_policy_version),
            ("spend_projection_version", wire.spend_projection_version),
        ])?;
        let fallback_chains = wire
            .fallback_chains
            .map(|chains| chains.into_iter().map(FallbackChain::try_from).collect())
            .transpose()?;
        Ok(Self {
            status,
            user_id,
            api_key_id: normalize(wire.api_key_id),
            supply_enabled: wire.supply_enabled,
            workspace_id: normalize(wire.workspace_id),
            lyra_enabled: wire.lyra_enabled,
            lyra_models_raw: wire.lyra_models_raw,
            lyra_policy_raw: wire.lyra_policy_raw,
            supply_reservation_id: String::new(),
            supply_upstream_model: String::new(),
            supply_provider_id: String::new(),
            supply_offer_id: String::new(),
            supply_attempt: 0,
            supply_affinity_version: 0,
            supply_request_budget: None,
            upstream_base_url,
            upstream_api_key: ProviderCredential(Zeroizing::new(upstream_api_key)),
            authorized_models: normalize_models(wire.authorized_models),
            authorized_models_present: wire.authorized_models_present,
            allowed_models: normalize_models(wire.allowed_models),
            fallback_mode: wire.fallback_mode,
            fallback_chains,
            fallback_models: normalize_models(wire.fallback_models),
            routing_policy_id: normalize(wire.routing_policy_id),
            routing_policy_name: normalize(wire.routing_policy_name),
            routing_policy_version: wire.routing_policy_version,
            model_protocols: normalize_protocols(wire.model_protocols),
            model_metadata: wire.model_metadata,
            model_web_search_adapters: wire
                .model_web_search_adapters
                .into_iter()
                .map(|(model, adapter)| (normalize(model), normalize(adapter)))
                .filter(|(model, adapter)| !model.is_empty() && !adapter.is_empty())
                .collect(),
            max_output_tokens: wire.max_output_tokens,
            rate_limit_version: wire.rate_limit_version,
            limits: QuotaLimits {
                apikey_rpm: wire.apikey_rpm_limit,
                apikey_tpm: wire.apikey_tpm_limit,
                apikey_concurrency: wire.apikey_concurrency_limit,
            },
            spend_limits: SpendLimits {
                day_cents: wire.day_limit_cents,
                d7_cents: wire.d7_limit_cents,
                d30_cents: wire.d30_limit_cents,
            },
            spend_timezone: normalize(wire.spend_timezone),
            spend_projection_version: wire.spend_projection_version,
            generation: wire.generation,
        })
    }
}

impl TryFrom<FallbackChainWire> for FallbackChain {
    type Error = SnapshotValidationError;

    fn try_from(wire: FallbackChainWire) -> Result<Self, Self::Error> {
        let primary_model = normalize(wire.primary_model);
        if primary_model.is_empty() {
            return Err(SnapshotValidationError::EmptyFallbackPrimaryModel);
        }
        Ok(Self {
            primary_model,
            fallback_models: normalize_models(wire.fallback_models),
        })
    }
}

impl TryFrom<SpendWire> for Spend {
    type Error = SnapshotValidationError;

    fn try_from(wire: SpendWire) -> Result<Self, Self::Error> {
        validate_nonnegative([
            ("spend.day_cents", wire.day_cents),
            ("spend.d7_cents", wire.d7_cents),
            ("spend.d30_cents", wire.d30_cents),
        ])?;
        Ok(Self {
            day_cents: wire.day_cents,
            d7_cents: wire.d7_cents,
            d30_cents: wire.d30_cents,
        })
    }
}

fn required(
    value: String,
    error: SnapshotValidationError,
) -> Result<String, SnapshotValidationError> {
    let value = normalize(value);
    (!value.is_empty()).then_some(value).ok_or(error)
}

fn normalize(value: String) -> String {
    value.trim().to_owned()
}

fn parse_status(value: String) -> Result<ApiKeyStatus, SnapshotValidationError> {
    match normalize(value).as_str() {
        "active" => Ok(ApiKeyStatus::Active),
        "quota_exceeded" => Ok(ApiKeyStatus::QuotaExceeded),
        "disabled" => Ok(ApiKeyStatus::Disabled),
        "rotating" => Ok(ApiKeyStatus::Rotating),
        actual => Err(SnapshotValidationError::UnsupportedStatus {
            actual: actual.to_owned(),
        }),
    }
}

fn normalize_models(models: Vec<String>) -> Vec<String> {
    models
        .into_iter()
        .map(normalize)
        .filter(|model| !model.is_empty())
        .collect()
}

fn normalize_protocols(protocols: BTreeMap<String, Vec<String>>) -> BTreeMap<String, Vec<String>> {
    protocols
        .into_iter()
        .filter_map(|(model, protocols)| {
            let model = normalize(model);
            (!model.is_empty()).then(|| (model, normalize_models(protocols)))
        })
        .collect()
}

fn validate_nonnegative<const N: usize>(
    values: [(&'static str, i64); N],
) -> Result<(), SnapshotValidationError> {
    values
        .into_iter()
        .find_map(|(field, value)| (value < 0).then_some(field))
        .map_or(Ok(()), |field| {
            Err(SnapshotValidationError::NegativeValue { field })
        })
}

#[cfg(test)]
pub(crate) fn valid_snapshot(
    id: ApiKeyId,
    user_id: &str,
    generation: Generation,
    projection: Generation,
) -> ApiKeySnapshot {
    ApiKeySnapshot::try_from(ApiKeySnapshotWire {
        apikey_id: id,
        config: ApiKeyConfigWire {
            supply_enabled: false,
            workspace_id: String::new(),
            lyra_enabled: false,
            lyra_models_raw: String::new(),
            lyra_policy_raw: String::new(),
            status: "active".into(),
            user_id: user_id.into(),
            api_key_id: String::new(),
            upstream_base_url: "https://provider.example".into(),
            upstream_api_key: "provider-secret".into(),
            authorized_models: vec![],
            authorized_models_present: false,
            allowed_models: vec![],
            fallback_mode: None,
            fallback_chains: None,
            fallback_models: vec![],
            routing_policy_id: String::new(),
            routing_policy_name: String::new(),
            routing_policy_version: 0,
            model_protocols: BTreeMap::new(),
            model_metadata: BTreeMap::new(),
            model_web_search_adapters: BTreeMap::new(),
            max_output_tokens: 0,
            rate_limit_contract_version: REDIS_RATE_LIMIT_CONTRACT_VERSION,
            rate_limit_version: 1,
            apikey_rpm_limit: 0,
            apikey_tpm_limit: 0,
            apikey_concurrency_limit: 0,
            day_limit_cents: 0,
            d7_limit_cents: 0,
            d30_limit_cents: 0,
            spend_timezone: String::new(),
            spend_projection_version: projection,
            generation,
        },
        spend: SpendWire::default(),
    })
    .expect("test snapshot must be valid")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn invalid_contract_never_becomes_trusted_snapshot() {
        let mut wire = valid_wire();
        wire.config.rate_limit_contract_version = 1;
        assert_eq!(
            ApiKeySnapshot::try_from(wire),
            Err(SnapshotValidationError::UnsupportedRateLimitContract { actual: 1 })
        );
    }

    #[test]
    fn provider_credential_is_redacted() {
        let snapshot = ApiKeySnapshot::try_from(valid_wire()).expect("valid snapshot");
        assert_eq!(snapshot.config.upstream_api_key.as_str(), "provider-secret");
        assert!(!format!("{snapshot:?}").contains("provider-secret"));
    }

    #[test]
    fn rate_limit_version_preserves_go_zero_and_negative_decode() {
        for version in [0, -1] {
            let mut wire = valid_wire();
            wire.config.rate_limit_version = version;
            let snapshot = ApiKeySnapshot::try_from(wire).expect("Go accepts the decoded version");
            assert_eq!(snapshot.config.rate_limit_version, version);
        }
    }

    #[test]
    fn web_search_requires_an_explicit_model_projection() {
        let mut snapshot = ApiKeySnapshot::try_from(valid_wire()).expect("valid snapshot");
        assert!(!snapshot.config.allows_web_search("gpt-bound"));
        snapshot
            .config
            .model_web_search_adapters
            .insert(" gpt-bound ".into(), "managed".into());
        assert!(snapshot.config.allows_web_search("gpt-bound"));
        assert!(!snapshot.config.allows_web_search("GPT-BOUND"));
        assert!(!snapshot.config.allows_web_search("gpt-unbound"));
        assert!(!snapshot.config.allows_web_search("  "));
    }

    fn valid_wire() -> ApiKeySnapshotWire {
        ApiKeySnapshotWire {
            apikey_id: 42,
            config: ApiKeyConfigWire {
                supply_enabled: false,
                workspace_id: String::new(),
                lyra_enabled: false,
                lyra_models_raw: String::new(),
                lyra_policy_raw: String::new(),
                status: "active".into(),
                user_id: "user-7".into(),
                api_key_id: String::new(),
                upstream_base_url: "https://provider.example".into(),
                upstream_api_key: "provider-secret".into(),
                authorized_models: vec![],
                authorized_models_present: false,
                allowed_models: vec![],
                fallback_mode: None,
                fallback_chains: None,
                fallback_models: vec![],
                routing_policy_id: String::new(),
                routing_policy_name: String::new(),
                routing_policy_version: 0,
                model_protocols: BTreeMap::new(),
                model_metadata: BTreeMap::new(),
                model_web_search_adapters: BTreeMap::new(),
                max_output_tokens: 0,
                rate_limit_contract_version: REDIS_RATE_LIMIT_CONTRACT_VERSION,
                rate_limit_version: 1,
                apikey_rpm_limit: 0,
                apikey_tpm_limit: 0,
                apikey_concurrency_limit: 0,
                day_limit_cents: 0,
                d7_limit_cents: 0,
                d30_limit_cents: 0,
                spend_timezone: String::new(),
                spend_projection_version: 1,
                generation: 1,
            },
            spend: SpendWire::default(),
        }
    }
}
