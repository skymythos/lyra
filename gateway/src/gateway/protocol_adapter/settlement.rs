//! Validation of upstream-native facts, independent of client conversion.

use super::{AdapterKind, ConversionError, error};
use crate::usage::{ParseResult, detect_family};
use serde_json::{Map, Value};

const MAX_NATIVE_USAGE_BYTES: usize = 16 << 10;

/// Only the top-level provider usage object can establish this attempt's bill.
/// Generated tool arguments may themselves contain a field called `usage`.
pub(in crate::gateway) fn parse_native_usage(kind: AdapterKind, raw: &[u8]) -> Option<ParseResult> {
    let source: Value = if kind == AdapterKind::MessagesToResponses {
        super::strict_json(raw).ok()?
    } else {
        serde_json::from_slice(raw).ok()?
    };
    let usage = source.get("usage")?.as_object()?;
    validate_settlement_usage(kind, usage).ok()?;
    Some(ParseResult {
        family: detect_family(kind.upstream_path()),
        usage: usage.clone(),
        response_model: source
            .get("model")
            .and_then(Value::as_str)
            .unwrap_or_default()
            .to_owned(),
    })
}

pub(super) fn validate_settlement_usage(
    kind: AdapterKind,
    usage: &Map<String, Value>,
) -> Result<(), ConversionError> {
    if usage.len() > 64
        || serde_json::to_vec(usage).map_or(true, |raw| raw.len() > MAX_NATIVE_USAGE_BYTES)
    {
        return Err(error("$.usage", "native usage exceeds settlement bounds"));
    }
    match kind {
        AdapterKind::ResponsesToMessages => {
            let input = required_count(usage, "input_tokens")?;
            let output = required_count(usage, "output_tokens")?;
            let read = count(usage, "cache_read_input_tokens")?;
            let write = count(usage, "cache_creation_input_tokens")?;
            checked_total(&[input, output, read, write])?;
            let one_hour = count(usage, "cache_creation_input_1h_tokens")?;
            if one_hour > write {
                return Err(error("$.usage", "cache creation detail exceeds total"));
            }
            if let Some(value) = usage.get("cache_creation") {
                let creation = value
                    .as_object()
                    .ok_or_else(|| error("$.usage.cache_creation", "expected object"))?;
                if checked_total(&[
                    count(creation, "ephemeral_5m_input_tokens")?,
                    count(creation, "ephemeral_1h_input_tokens")?,
                ])? != write
                {
                    return Err(error(
                        "$.usage.cache_creation",
                        "cache creation detail disagrees with total",
                    ));
                }
            }
        }
        AdapterKind::MessagesToResponses => {
            if [
                "prompt_tokens",
                "completion_tokens",
                "prompt_tokens_details",
                "completion_tokens_details",
                "input_token_details",
                "output_token_details",
            ]
            .iter()
            .any(|key| usage.contains_key(*key))
            {
                return Err(error("$.usage", "ambiguous native usage dialect"));
            }
            let input = required_count(usage, "input_tokens")?;
            let output = required_count(usage, "output_tokens")?;
            if checked_total(&[input, output])? != required_count(usage, "total_tokens")? {
                return Err(error(
                    "$.usage.total_tokens",
                    "token total disagrees with input and output",
                ));
            }
            if let Some(d) = details(usage, "input_tokens_details")?
                && (checked_total(&[count(d, "cached_tokens")?, count(d, "cache_write_tokens")?])?
                    > input
                    || count(d, "audio_tokens")? != 0
                    || count(d, "image_tokens")? != 0)
            {
                return Err(error(
                    "$.usage.input_tokens_details",
                    "invalid text or cache token details",
                ));
            }
            if let Some(d) = details(usage, "output_tokens_details")?
                && (count(d, "reasoning_tokens")? > output
                    || count(d, "audio_tokens")? != 0
                    || count(d, "image_tokens")? != 0)
            {
                return Err(error(
                    "$.usage.output_tokens_details",
                    "invalid output token details",
                ));
            }
        }
        AdapterKind::ResponsesToChat | AdapterKind::MessagesToChat => {
            let input = required_count(usage, "prompt_tokens")?;
            let output = required_count(usage, "completion_tokens")?;
            if checked_total(&[input, output])? != required_count(usage, "total_tokens")? {
                return Err(error(
                    "$.usage.total_tokens",
                    "token total disagrees with input and output",
                ));
            }
            // The native Chat dialect has canonical detail keys. Alternate
            // aliases could change Control Plane's parsing precedence.
            if [
                "input_tokens_details",
                "input_token_details",
                "output_tokens_details",
                "output_token_details",
            ]
            .iter()
            .any(|key| usage.contains_key(*key))
            {
                return Err(error("$.usage", "ambiguous native usage dialect"));
            }
            if let Some(details) = details(usage, "prompt_tokens_details")? {
                let cached = count(details, "cached_tokens")?;
                let audio = count(details, "audio_tokens")?;
                let image = count(details, "image_tokens")?;
                if cached > input
                    || checked_total(&[audio, image])? > input
                    || count(details, "cache_write_tokens")? > input
                {
                    return Err(error(
                        "$.usage.prompt_tokens_details",
                        "input detail exceeds total",
                    ));
                }
                if cached > 0 && (audio > 0 || image > 0) {
                    let cached_details = details
                        .get("cached_tokens_details")
                        .and_then(Value::as_object)
                        .ok_or_else(|| {
                            error(
                                "$.usage.prompt_tokens_details",
                                "cached modality breakdown is required",
                            )
                        })?;
                    if count(cached_details, "audio_tokens")? > audio
                        || count(cached_details, "image_tokens")? > image
                    {
                        return Err(error(
                            "$.usage.prompt_tokens_details",
                            "cached modality detail exceeds total",
                        ));
                    }
                }
            }
            if let Some(details) = details(usage, "completion_tokens_details")?
                && (count(details, "reasoning_tokens")? > output
                    || checked_total(&[
                        count(details, "audio_tokens")?,
                        count(details, "image_tokens")?,
                    ])? > output)
            {
                return Err(error(
                    "$.usage.completion_tokens_details",
                    "output detail exceeds total",
                ));
            }
        }
    }
    Ok(())
}

fn details<'a>(
    usage: &'a Map<String, Value>,
    name: &str,
) -> Result<Option<&'a Map<String, Value>>, ConversionError> {
    match usage.get(name) {
        None | Some(Value::Null) => Ok(None),
        Some(value) => value
            .as_object()
            .map(Some)
            .ok_or_else(|| error("$.usage", "expected usage details object")),
    }
}

fn required_count(usage: &Map<String, Value>, name: &str) -> Result<i64, ConversionError> {
    if !usage.contains_key(name) {
        return Err(error("$.usage", "required native token count is missing"));
    }
    count(usage, name)
}

fn count(usage: &Map<String, Value>, name: &str) -> Result<i64, ConversionError> {
    match usage.get(name) {
        None => Ok(0),
        Some(value) => value
            .as_i64()
            .filter(|count| *count >= 0)
            .ok_or_else(|| error("$.usage", "expected bounded non-negative token count")),
    }
}

fn checked_total(counts: &[i64]) -> Result<i64, ConversionError> {
    counts.iter().try_fold(0_i64, |total, count| {
        total
            .checked_add(*count)
            .ok_or_else(|| error("$.usage", "native token total overflows settlement bounds"))
    })
}
