use crate::adapters::sha256_hex;
use crate::{
    adapters::bounded,
    engine::{
        Budget, EngineError, PLAN_MODE_ACCURACY_RESEARCH_V2, Plan, RolePrompts, RunContext,
        SearchPolicy, SnapshotRef, SnapshotResolver,
    },
};
use async_trait::async_trait;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::{collections::HashMap, sync::RwLock};

// Source: Go versionPath, 1 MiB snapshot body limit, and 16,000-byte prompt limit.
const VERSION_PATH: &str = "/inner/api/v1/admin/lyra_modes/version/get";
const MAX_SNAPSHOT_BYTES: usize = 1 << 20;
const MAX_PROMPT_BYTES: usize = 16000;

pub struct Resolver {
    endpoint: reqwest::Url,
    token: String,
    client: reqwest::Client,
    cache: RwLock<HashMap<(String, i32, String), Plan>>,
}
impl Resolver {
    pub fn new(base: &str, token: &str, client: reqwest::Client) -> Result<Self, EngineError> {
        Self::from_endpoint(
            &format!("{}{VERSION_PATH}", base.trim().trim_end_matches('/')),
            token,
            client,
        )
    }

    pub fn from_endpoint(
        endpoint: &str,
        token: &str,
        client: reqwest::Client,
    ) -> Result<Self, EngineError> {
        let endpoint =
            reqwest::Url::parse(endpoint).map_err(|_| EngineError::SnapshotUnavailable)?;
        if endpoint.host_str().is_none() || token.trim().is_empty() {
            return Err(EngineError::SnapshotUnavailable);
        }
        Ok(Self {
            endpoint,
            token: token.trim().into(),
            client,
            cache: RwLock::new(HashMap::new()),
        })
    }
    async fn fetch(&self, ctx: &RunContext, reference: &SnapshotRef) -> Result<Plan, EngineError> {
        let request = self
            .client
            .post(self.endpoint.clone())
            .header("X-Platform-Authorization", &self.token)
            .json(
                &serde_json::json!({"slug":reference.composition_id,"version":reference.version}),
            );
        let mut response = bounded(ctx, async {
            request
                .send()
                .await
                .map_err(|_| EngineError::SnapshotUnavailable)
        })
        .await?;
        if response.status() != reqwest::StatusCode::OK {
            return Err(EngineError::SnapshotUnavailable);
        }
        let mut body = Vec::new();
        while let Some(chunk) = bounded(ctx, async {
            response
                .chunk()
                .await
                .map_err(|_| EngineError::SnapshotUnavailable)
        })
        .await?
        {
            if body.len() + chunk.len() > MAX_SNAPSHOT_BYTES {
                return Err(EngineError::SnapshotUnavailable);
            }
            body.extend_from_slice(&chunk);
        }
        let envelope: Envelope =
            serde_json::from_slice(&body).map_err(|_| EngineError::SnapshotUnavailable)?;
        let data = envelope.data;
        if envelope.code != 0
            || !data.enabled
            || data.slug != reference.composition_id
            || data.version != reference.version
            || data.snapshot_hash != reference.hash
        {
            return Err(EngineError::SnapshotUnavailable);
        }
        if snapshot_hash(&data)? != reference.hash {
            return Err(EngineError::SnapshotUnavailable);
        }
        let definition = data
            .accuracy_research
            .ok_or(EngineError::SnapshotUnavailable)?;
        validate_definition(&definition)?;
        Ok(to_plan(definition))
    }
}
#[async_trait]
impl SnapshotResolver for Resolver {
    async fn resolve(&self, ctx: RunContext, reference: SnapshotRef) -> Result<Plan, EngineError> {
        let key = (
            reference.composition_id.clone(),
            reference.version,
            reference.hash.clone(),
        );
        if let Some(plan) = self
            .cache
            .read()
            .map_err(|_| EngineError::SnapshotUnavailable)?
            .get(&key)
        {
            return Ok(plan.clone());
        }
        let plan = self.fetch(&ctx, &reference).await?;
        self.cache
            .write()
            .map_err(|_| EngineError::SnapshotUnavailable)?
            .insert(key, plan.clone());
        Ok(plan)
    }
}
#[derive(Default, Deserialize)]
#[serde(default, deny_unknown_fields)]
struct Envelope {
    code: i32,
    #[serde(rename = "message")]
    _message: String,
    data: ModeData,
}
#[derive(Default, Deserialize)]
#[serde(default, deny_unknown_fields)]
struct ModeData {
    slug: String,
    #[serde(rename = "name")]
    _name: String,
    version: i32,
    enabled: bool,
    candidate_models: Option<Vec<String>>,
    synthesizer_model: String,
    accuracy_research: Option<AccuracyDefinition>,
    snapshot_hash: String,
}
// Field order matches Go accuracyDefinition and is part of the public snapshot hash contract.
#[derive(Default, Deserialize, Serialize)]
#[serde(default, deny_unknown_fields)]
struct AccuracyDefinition {
    schema_version: i32,
    #[serde(skip_serializing_if = "String::is_empty")]
    evidence_mode: String,
    researcher_models: Option<Vec<String>>,
    verifier_model: String,
    #[serde(skip_serializing_if = "is_zero")]
    verification_rounds: usize,
    synthesizer_model: String,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    researcher_adapters: Vec<String>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    verifier_adapters: Vec<String>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    researcher_search: Vec<bool>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    verifier_search: Vec<bool>,
    quorum: usize,
    max_attempts: usize,
    max_parallel_researchers: usize,
    #[serde(skip_serializing_if = "is_zero_u64")]
    execution_timeout_ms: u64,
    #[serde(
        skip_serializing_if = "Option::is_none",
        deserialize_with = "present_value"
    )]
    managed_tools: Option<Value>,
    prompts: Prompts,
}
#[derive(Default, Deserialize, Serialize)]
#[serde(default, deny_unknown_fields)]
struct Prompt {
    id: String,
    version: i32,
    content: String,
    content_hash: String,
}
#[derive(Default, Deserialize, Serialize)]
#[serde(default, deny_unknown_fields)]
struct Prompts {
    researcher: Prompt,
    verifier: Prompt,
    synthesizer: Prompt,
}
fn is_zero(value: &usize) -> bool {
    *value == 0
}
fn is_zero_u64(value: &u64) -> bool {
    *value == 0
}
fn snapshot_hash(data: &ModeData) -> Result<String, EngineError> {
    #[derive(Serialize)]
    struct Composition<'a> {
        candidate_models: &'a Option<Vec<String>>,
        synthesizer_model: &'a str,
    }
    #[derive(Serialize)]
    struct Canonical<'a> {
        composition_id: &'a str,
        version: i32,
        enabled: bool,
        composition: Composition<'a>,
        #[serde(skip_serializing_if = "Option::is_none")]
        accuracy_research: &'a Option<AccuracyDefinition>,
    }
    let canonical = Canonical {
        composition_id: &data.slug,
        version: data.version,
        enabled: data.enabled,
        composition: Composition {
            candidate_models: &data.candidate_models,
            synthesizer_model: &data.synthesizer_model,
        },
        accuracy_research: &data.accuracy_research,
    };
    let encoded =
        serde_json::to_string(&canonical).map_err(|_| EngineError::SnapshotUnavailable)?;
    // The default HTML escaping of encoding/json is also part of the existing digest byte sequence.
    let encoded = encoded
        .replace('&', "\\u0026")
        .replace('<', "\\u003c")
        .replace('>', "\\u003e")
        .replace('\u{2028}', "\\u2028")
        .replace('\u{2029}', "\\u2029");
    Ok(sha256_hex(encoded.as_bytes()))
}
fn validate_definition(definition: &AccuracyDefinition) -> Result<(), EngineError> {
    let mode = match definition.schema_version {
        2 => definition.evidence_mode.is_empty(),
        3 | 4 | 5 | 7 => matches!(definition.evidence_mode.as_str(), "strict" | "answer_first"),
        _ => false,
    };
    if !mode
        || !search_policy_valid(definition)
        || definition.managed_tools.is_some()
        || ![
            &definition.prompts.researcher,
            &definition.prompts.verifier,
            &definition.prompts.synthesizer,
        ]
        .iter()
        .all(|prompt| valid_prompt(prompt))
    {
        return Err(EngineError::SnapshotUnavailable);
    }
    Ok(())
}
fn valid_prompt(prompt: &Prompt) -> bool {
    !prompt.id.is_empty()
        && prompt.id.trim() == prompt.id
        && prompt.version >= 1
        && !prompt.content.is_empty()
        && prompt.content.trim() == prompt.content
        && prompt.content.len() <= MAX_PROMPT_BYTES
        && prompt.content_hash == sha256_hex(prompt.content.as_bytes())
}
fn search_policy_valid(definition: &AccuracyDefinition) -> bool {
    let researchers = definition.researcher_models.as_deref().unwrap_or_default();
    if definition.schema_version != 7 {
        return definition.researcher_search.is_empty()
            && definition.verifier_search.is_empty()
            && definition.researcher_adapters.len() == researchers.len()
            && verifier_adapters_valid(definition);
    }
    if !definition.researcher_adapters.is_empty()
        || !definition.verifier_adapters.is_empty()
        || definition.researcher_search.len() != researchers.len()
        || definition.verifier_search.len() > 2
    {
        return false;
    }
    definition.researcher_search.iter().any(|value| *value)
        && (definition.evidence_mode != "strict"
            || definition.researcher_search.iter().all(|value| *value))
        && definition
            .verifier_search
            .first()
            .is_none_or(|value| *value)
        && definition
            .verifier_search
            .get(1)
            .is_none_or(|value| !*value)
}
fn verifier_adapters_valid(definition: &AccuracyDefinition) -> bool {
    let adapters = &definition.verifier_adapters;
    if definition.schema_version < 4 {
        return adapters.is_empty();
    }
    matches!(definition.schema_version, 4 | 5)
        && (1..=2).contains(&adapters.len())
        && matches!(
            adapters[0].as_str(),
            "openai_chat" | "zhipu_chat" | "alibaba_chat"
        )
        && (adapters.len() == 1 || adapters[1] == "text_chat")
}
fn to_plan(definition: AccuracyDefinition) -> Plan {
    let researcher_search = if definition.schema_version == 7 {
        definition.researcher_search
    } else {
        definition
            .researcher_adapters
            .iter()
            .map(|value| value != "text_chat")
            .collect()
    };
    let verifier_search = if definition.schema_version == 7 {
        definition.verifier_search
    } else {
        definition
            .verifier_adapters
            .iter()
            .map(|value| value != "text_chat")
            .collect()
    };
    Plan {
        mode: PLAN_MODE_ACCURACY_RESEARCH_V2.into(),
        researcher_models: definition.researcher_models.unwrap_or_default(),
        verifier_model: definition.verifier_model,
        verification_rounds: definition.verification_rounds.max(1),
        synthesizer_model: definition.synthesizer_model,
        quorum: definition.quorum,
        budget: Budget {
            max_attempts: definition.max_attempts,
            max_parallel_panels: definition.max_parallel_researchers,
        },
        search: SearchPolicy {
            version: 4,
            enabled: true,
            require_evidence: definition.evidence_mode != "answer_first",
            researcher_search,
            verifier_search,
            max_attempts: 1,
            attempt_timeout_ms: definition.execution_timeout_ms,
            ..Default::default()
        },
        prompts: RolePrompts {
            researcher: definition.prompts.researcher.content,
            verifier: definition.prompts.verifier.content,
            synthesizer: definition.prompts.synthesizer.content,
        },
        ..Default::default()
    }
}

fn present_value<'de, D: serde::Deserializer<'de>>(
    deserializer: D,
) -> Result<Option<Value>, D::Error> {
    Value::deserialize(deserializer).map(Some)
}

#[cfg(test)]
mod tests {
    use super::*;
    const FIXTURE: &str = include_str!("snapshot_fixture.json");
    #[test]
    fn canonical_snapshot_matches_frozen_go_digest_and_rejects_bad_schema() {
        let mut envelope: Envelope = serde_json::from_str(FIXTURE).unwrap();
        assert_eq!(
            snapshot_hash(&envelope.data).unwrap(),
            "f087ab2e973de1c6f3729474ffa567e16ffab22d1a8ebb154ccd29791d9e183d"
        );
        let definition = envelope.data.accuracy_research.as_mut().unwrap();
        validate_definition(definition).unwrap();
        definition.schema_version = 6;
        assert!(validate_definition(definition).is_err());
        definition.schema_version = 7;
        definition.evidence_mode = "strict".into();
        definition.researcher_adapters.clear();
        definition.researcher_search = vec![true, false, true];
        assert!(validate_definition(definition).is_err());
        definition.evidence_mode = "answer_first".into();
        validate_definition(definition).unwrap();
    }
    #[test]
    fn unknown_snapshot_fields_and_tampered_prompts_fail_closed() {
        let mut value: Value = serde_json::from_str(FIXTURE).unwrap();
        value["data"]["future_field"] = Value::Bool(true);
        assert!(serde_json::from_value::<Envelope>(value).is_err());
        let mut envelope: Envelope = serde_json::from_str(FIXTURE).unwrap();
        let definition = envelope.data.accuracy_research.as_mut().unwrap();
        definition.prompts.researcher.content.push('!');
        assert!(validate_definition(definition).is_err());
    }
}
