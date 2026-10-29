//! Display metadata projected by the control plane; never an authorization source.

use serde::{Deserialize, Serialize};
use serde_json::value::RawValue;

/// Preserve catalog decimals without parsing them through floating-point values.
#[derive(Clone, Debug, Deserialize, Serialize)]
pub(crate) struct CatalogJson(Box<RawValue>);

impl Default for CatalogJson {
    fn default() -> Self {
        Self(RawValue::from_string("null".into()).expect("static JSON is valid"))
    }
}

impl PartialEq for CatalogJson {
    fn eq(&self, other: &Self) -> bool {
        self.0.get() == other.0.get()
    }
}
impl Eq for CatalogJson {}

#[derive(Clone, Debug, Default, Deserialize, Eq, PartialEq, Serialize)]
#[serde(default)]
pub(crate) struct ModelMetadata {
    pub(crate) created: u64,
    pub(crate) owned_by: String,
    #[serde(skip_serializing_if = "is_zero")]
    pub(crate) context_window: u64,
    #[serde(skip_serializing_if = "is_zero")]
    pub(crate) max_input_tokens: u64,
    #[serde(skip_serializing_if = "is_zero")]
    pub(crate) max_output_tokens: u64,
    pub(crate) capabilities: Vec<String>,
    pub(crate) modality_input: Vec<String>,
    pub(crate) modality_output: Vec<String>,
    pub(crate) billing_unit: String,
    pub(crate) pricing_headline: CatalogJson,
    pub(crate) price_items: CatalogJson,
    pub(crate) time_zone: String,
    pub(crate) utc_offset: String,
    pub(crate) time_range_prices: CatalogJson,
}

fn is_zero(value: &u64) -> bool {
    *value == 0
}
