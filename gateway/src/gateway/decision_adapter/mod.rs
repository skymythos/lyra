//! Explicitly bounded conversion between OpenAI Decisions and TypeSafe System One.
//! Callers must preserve `Context` until the corresponding response arrives.
//! Jev-to-OpenAI uses `null` for unknown cache-read, cache-write, and reasoning
//! token details. This is an intentional extension beyond OpenAI's documented
//! required integer fields and may not be accepted by strict OpenAI SDKs.
//! Sources: https://developers.openai.com/api/reference/resources/decisions/methods/create
//! and https://docs.typesafe.ai/introduction/quickstart
use serde_json::{Map, Value, json};
use std::collections::BTreeSet;

pub(in crate::gateway) mod wire;

#[derive(Debug, Clone, PartialEq)]
pub struct Error(pub &'static str);

/// A post-dispatch conversion failure retains the provider's accounting facts.
/// The caller must settle `usage` even when no client response can be produced.
#[derive(Debug, Clone, PartialEq)]
pub struct ResponseError {
    pub reason: Error,
    pub model: Option<String>,
    pub usage: Option<Value>,
}

#[derive(Debug, Clone)]
pub struct Context {
    questions: Vec<Value>,
}

type Result<T> = std::result::Result<T, Error>;
fn obj(v: &Value) -> Result<&Map<String, Value>> {
    v.as_object().ok_or(Error("expected object"))
}
fn string(v: Option<&Value>) -> Result<&str> {
    v.and_then(Value::as_str).ok_or(Error("expected string"))
}
fn only(m: &Map<String, Value>, allowed: &[&str]) -> Result<()> {
    if m.keys().any(|k| !allowed.contains(&k.as_str())) {
        Err(Error("unsupported field"))
    } else {
        Ok(())
    }
}
fn number(v: Option<&Value>) -> Result<f64> {
    let n = v.and_then(Value::as_f64).ok_or(Error("missing number"))?;
    if !n.is_finite() {
        return Err(Error("invalid number"));
    }
    Ok(n)
}
fn probability(v: Option<&Value>) -> Result<f64> {
    let n = number(v)?;
    if !(0.0..=1.0).contains(&n) {
        return Err(Error("invalid probability"));
    }
    Ok(n)
}
// Upstream probabilities and scores can be rounded in their JSON representation.
const DISTRIBUTION_TOLERANCE: f64 = 0.001;
const SCORE_TOLERANCE: f64 = 0.02;
fn within_rounded_tolerance(actual: f64, expected: f64, tolerance: f64, terms: usize) -> bool {
    // Account only for binary representation and the bounded summation work.
    // This keeps decimal values exactly on the stated tolerance boundary valid.
    let scale = actual.abs().max(expected.abs()).max(1.0);
    let roundoff = f64::EPSILON * (terms as f64 + 4.0) * scale;
    (actual - expected).abs() <= tolerance + roundoff
}
fn validate_distribution(values: &Map<String, Value>) -> Result<()> {
    let total: f64 = values
        .values()
        .map(|v| v.as_f64().unwrap_or(f64::NAN))
        .sum();
    if !total.is_finite()
        || !within_rounded_tolerance(total, 1.0, DISTRIBUTION_TOLERANCE, values.len())
    {
        return Err(Error("probabilities do not sum to one"));
    }
    Ok(())
}
fn count(v: Option<&Value>) -> Result<u64> {
    v.and_then(Value::as_u64)
        .ok_or(Error("missing token count"))
}
fn text(v: Option<&Value>) -> Result<&str> {
    string(v)
}

/// Convert the text-only, named OpenAI question subset to TypeSafe System One.
pub fn openai_to_jev_request(input: &Value, upstream_model: &str) -> Result<(Value, Context)> {
    let m = obj(input)?;
    only(m, &["model", "input", "questions"])?;
    if string(m.get("model"))?.is_empty() || upstream_model.is_empty() {
        return Err(Error("empty model"));
    }
    let state = text(m.get("input"))?;
    let questions = m
        .get("questions")
        .and_then(Value::as_array)
        .ok_or(Error("missing questions"))?;
    if questions.is_empty() || questions.len() > 256 {
        return Err(Error("unsupported question count"));
    }
    let mut converted = Map::new();
    for question in questions {
        let q = obj(question)?;
        let name = string(q.get("name"))?;
        if name.is_empty() || converted.contains_key(name) {
            return Err(Error("missing or duplicate question name"));
        }
        let instructions = text(q.get("instructions"))?;
        let converted_question = match string(q.get("type"))? {
            "predicate" => {
                only(q, &["type", "name", "instructions"])?;
                json!({"type":"noul","instructions":instructions})
            }
            "choice" => {
                only(q, &["type", "name", "instructions", "choices"])?;
                let choices = q
                    .get("choices")
                    .and_then(Value::as_array)
                    .ok_or(Error("missing choices"))?;
                if !(2..=255).contains(&choices.len()) {
                    return Err(Error("invalid choices"));
                }
                let mut criteria = Map::new();
                for choice in choices {
                    let choice = obj(choice)?;
                    only(choice, &["value", "description"])?;
                    let value = string(choice.get("value"))?;
                    if value.is_empty() || criteria.contains_key(value) {
                        return Err(Error("invalid choice value"));
                    }
                    let description = match choice.get("description") {
                        None => Value::Null,
                        Some(Value::String(text)) => json!(text),
                        _ => return Err(Error("unsupported choice description")),
                    };
                    criteria.insert(value.to_owned(), description);
                }
                json!({"type":"choice","instructions":instructions,"criteria":criteria})
            }
            "score" => {
                only(q, &["type", "name", "instructions", "levels"])?;
                let levels = q
                    .get("levels")
                    .and_then(Value::as_array)
                    .ok_or(Error("missing levels"))?;
                if !(2..=10).contains(&levels.len()) {
                    return Err(Error("invalid levels"));
                }
                let mut criteria = Vec::with_capacity(levels.len());
                for level in levels {
                    let level = obj(level)?;
                    only(level, &["label"])?;
                    criteria.push(string(level.get("label"))?.to_owned());
                }
                json!({"type":"score","instructions":instructions,"criteria":criteria})
            }
            _ => return Err(Error("unsupported question type")),
        };
        converted.insert(name.to_owned(), converted_question);
    }
    Ok((
        json!({"model":upstream_model,"state":state,"questions":converted}),
        Context {
            questions: questions.clone(),
        },
    ))
}

/// Convert Jev's string-only state and criteria to OpenAI's corresponding subset.
pub fn jev_to_openai_request(input: &Value, upstream_model: &str) -> Result<(Value, Context)> {
    let m = obj(input)?;
    only(m, &["model", "state", "questions"])?;
    if string(m.get("model"))?.is_empty() || upstream_model.is_empty() {
        return Err(Error("empty model"));
    }
    let state = text(m.get("state"))?;
    let qs = obj(m.get("questions").ok_or(Error("missing questions"))?)?;
    if qs.is_empty() || qs.len() > 256 {
        return Err(Error("unsupported question count"));
    }
    let mut out = Vec::new();
    for (name, q) in qs {
        if name.is_empty() {
            return Err(Error("empty question name"));
        }
        let q = obj(q)?;
        let typ = string(q.get("type"))?;
        let instruction = text(q.get("instructions"))?;
        let converted = match typ {
            "noul" => {
                only(q, &["type", "instructions"])?;
                json!({"type":"predicate","name":name,"instructions":instruction})
            }
            "choice" => {
                only(q, &["type", "instructions", "criteria"])?;
                let c = obj(q.get("criteria").ok_or(Error("missing criteria"))?)?;
                if !(2..=255).contains(&c.len()) {
                    return Err(Error("invalid choices"));
                }
                let mut choices = Vec::new();
                for (value, desc) in c {
                    let item = match desc {
                        Value::Null => json!({"value":value}),
                        Value::String(s) => json!({"value":value,"description":s}),
                        _ => return Err(Error("structured criteria unsupported")),
                    };
                    choices.push(item);
                }
                json!({"type":"choice","name":name,"instructions":instruction,"choices":choices})
            }
            "score" => {
                only(q, &["type", "instructions", "criteria"])?;
                let levels = q
                    .get("criteria")
                    .and_then(Value::as_array)
                    .ok_or(Error("missing criteria"))?;
                if !(2..=10).contains(&levels.len()) {
                    return Err(Error("invalid levels"));
                }
                let mut converted = Vec::new();
                for l in levels {
                    converted.push(json!({"label":string(Some(l))?}));
                }
                json!({"type":"score","name":name,"instructions":instruction,"levels":converted})
            }
            _ => return Err(Error("unsupported question type")),
        };
        out.push(converted);
    }
    Ok((
        json!({"model":upstream_model,"input":state,"questions":out}),
        Context {
            questions: out.clone(),
        },
    ))
}

/// Convert an OpenAI response to Jev, retaining provider usage on every failure.
pub fn openai_to_jev_response(
    response: &Value,
    context: &Context,
) -> std::result::Result<Value, ResponseError> {
    convert_openai_to_jev_response(response, context).map_err(|reason| ResponseError {
        reason,
        model: response
            .get("model")
            .and_then(Value::as_str)
            .map(str::to_owned),
        usage: response.get("usage").cloned(),
    })
}

fn convert_openai_to_jev_response(response: &Value, context: &Context) -> Result<Value> {
    let m = obj(response)?;
    only(m, &["model", "answers", "usage"])?;
    let model = string(m.get("model"))?;
    if model.is_empty() {
        return Err(Error("empty model"));
    }
    let usage = obj(m.get("usage").ok_or(Error("missing usage"))?)?;
    only(
        usage,
        &[
            "input_tokens",
            "input_tokens_details",
            "output_tokens",
            "output_tokens_details",
            "total_tokens",
        ],
    )?;
    let input_tokens = count(usage.get("input_tokens"))?;
    let output_tokens = count(usage.get("output_tokens"))?;
    if input_tokens.checked_add(output_tokens) != Some(count(usage.get("total_tokens"))?) {
        return Err(Error("inconsistent total tokens"));
    }
    let input_details = obj(usage
        .get("input_tokens_details")
        .ok_or(Error("missing input token details"))?)?;
    only(input_details, &["cached_tokens", "cache_write_tokens"])?;
    let output_details = obj(usage
        .get("output_tokens_details")
        .ok_or(Error("missing output token details"))?)?;
    only(output_details, &["reasoning_tokens"])?;
    if count(input_details.get("cached_tokens"))? != 0
        || count(input_details.get("cache_write_tokens"))? != 0
        || count(output_details.get("reasoning_tokens"))? != 0
    {
        return Err(Error("detailed usage cannot be represented by Jev"));
    }
    let answers = m
        .get("answers")
        .and_then(Value::as_array)
        .ok_or(Error("missing answers"))?;
    if answers.len() != context.questions.len() {
        return Err(Error("answer count mismatch"));
    }
    let mut out = Map::new();
    for (a, q) in answers.iter().zip(&context.questions) {
        let a = obj(a)?;
        let q = obj(q)?;
        let name = string(q.get("name"))?;
        if string(a.get("type"))? == "refusal" {
            return Err(Error("question refused"));
        }
        if string(a.get("name"))? != name || string(a.get("type"))? != string(q.get("type"))? {
            return Err(Error("answer identity or type mismatch"));
        }
        let converted = match string(q.get("type"))? {
            "predicate" => {
                only(a, &["type", "name", "probability"])?;
                json!({"type":"noul","noul":probability(a.get("probability"))?})
            }
            "choice" => {
                only(
                    a,
                    &["type", "name", "choice", "confidence", "probabilities"],
                )?;
                let choices = q["choices"].as_array().ok_or(Error("missing choices"))?;
                let expected: BTreeSet<&str> = choices
                    .iter()
                    .map(|c| string(c.get("value")))
                    .collect::<Result<_>>()?;
                let choice = string(a.get("choice"))?;
                if !expected.contains(choice) {
                    return Err(Error("unknown choice"));
                }
                let probs = a
                    .get("probabilities")
                    .and_then(Value::as_array)
                    .ok_or(Error("missing probabilities"))?;
                let mut values = Map::new();
                for p in probs {
                    let p = obj(p)?;
                    only(p, &["value", "probability"])?;
                    let value = string(p.get("value"))?;
                    if !expected.contains(value)
                        || values
                            .insert(value.into(), json!(probability(p.get("probability"))?))
                            .is_some()
                    {
                        return Err(Error("invalid probability values"));
                    }
                }
                if values.len() != expected.len() {
                    return Err(Error("incomplete probabilities"));
                }
                validate_distribution(&values)?;
                let chosen = probability(values.get(choice))?;
                if values.values().any(|v| {
                    v.as_f64().is_some_and(|p| {
                        p > chosen
                            && !within_rounded_tolerance(p, chosen, DISTRIBUTION_TOLERANCE, 2)
                    })
                }) {
                    return Err(Error("choice is not the most probable option"));
                }
                json!({"type":"choice","choice":choice,"confidence":probability(a.get("confidence"))?,"probabilities":values})
            }
            "score" => {
                only(a, &["type", "name", "score", "confidence", "probabilities"])?;
                let levels = q["levels"].as_array().ok_or(Error("missing levels"))?;
                let probs = a
                    .get("probabilities")
                    .and_then(Value::as_array)
                    .ok_or(Error("missing probabilities"))?;
                if probs.len() != levels.len() {
                    return Err(Error("incomplete probabilities"));
                }
                let mut values = Map::new();
                let mut legend = Map::new();
                for p in probs {
                    let p = obj(p)?;
                    only(p, &["value", "label", "probability"])?;
                    let i = p
                        .get("value")
                        .and_then(Value::as_u64)
                        .ok_or(Error("invalid score level"))? as usize;
                    let label = string(levels.get(i).and_then(|l| l.get("label")))?;
                    if string(p.get("label"))? != label
                        || values
                            .insert(i.to_string(), json!(probability(p.get("probability"))?))
                            .is_some()
                    {
                        return Err(Error("invalid score level"));
                    }
                    legend.insert(i.to_string(), json!(label));
                }
                validate_distribution(&values)?;
                let score = number(a.get("score"))?;
                let expected: f64 = values
                    .iter()
                    .map(|(i, p)| {
                        i.parse::<usize>().unwrap_or(0) as f64 * p.as_f64().unwrap_or(0.0)
                    })
                    .sum();
                if score < 0.0
                    || score > (levels.len() - 1) as f64
                    || !within_rounded_tolerance(score, expected, SCORE_TOLERANCE, levels.len())
                {
                    return Err(Error("score does not match distribution"));
                }
                json!({"type":"score","score":score,"confidence":probability(a.get("confidence"))?,"legend":legend,"probabilities":values})
            }
            _ => return Err(Error("unsupported question type")),
        };
        out.insert(name.into(), converted);
    }
    Ok(
        json!({"model":model,"answers":out,"usage":{"input_tokens":input_tokens,"output_tokens":output_tokens}}),
    )
}

/// Convert Jev answers in original OpenAI question order.
/// Unknown usage details are explicit JSON nulls, outside the strict OpenAI schema.
pub fn jev_to_openai_response(
    response: &Value,
    context: &Context,
) -> std::result::Result<Value, ResponseError> {
    convert_jev_to_openai_response(response, context).map_err(|reason| ResponseError {
        reason,
        model: response
            .get("model")
            .and_then(Value::as_str)
            .map(str::to_owned),
        usage: response.get("usage").cloned(),
    })
}

fn convert_jev_to_openai_response(response: &Value, context: &Context) -> Result<Value> {
    let m = obj(response)?;
    only(m, &["model", "answers", "usage"])?;
    let model = string(m.get("model"))?;
    if model.is_empty() {
        return Err(Error("empty model"));
    }
    let usage = obj(m.get("usage").ok_or(Error("missing usage"))?)?;
    only(usage, &["input_tokens", "output_tokens"])?;
    let input_tokens = count(usage.get("input_tokens"))?;
    let output_tokens = count(usage.get("output_tokens"))?;
    let total_tokens = input_tokens
        .checked_add(output_tokens)
        .ok_or(Error("token total overflow"))?;
    let answers = obj(m.get("answers").ok_or(Error("missing answers"))?)?;
    if answers.len() != context.questions.len() {
        return Err(Error("answer count mismatch"));
    }
    let mut converted = Vec::with_capacity(context.questions.len());
    for q in &context.questions {
        let q = obj(q)?;
        let name = string(q.get("name"))?;
        let answer = obj(answers.get(name).ok_or(Error("missing named answer"))?)?;
        let mapped = match (string(q.get("type"))?, string(answer.get("type"))?) {
            ("predicate", "noul") => {
                only(answer, &["type", "noul"])?;
                let probability = probability(answer.get("noul"))?;
                json!({"type":"predicate","name":name,"probability":probability})
            }
            ("choice", "choice") => jev_choice_to_openai(name, q, answer)?,
            ("score", "score") => jev_score_to_openai(name, q, answer)?,
            _ => return Err(Error("answer type mismatch")),
        };
        converted.push(mapped);
    }
    Ok(json!({"model":model,"answers":converted,"usage":{
        "input_tokens":input_tokens,
        "input_tokens_details":{"cached_tokens":null,"cache_write_tokens":null},
        "output_tokens":output_tokens,
        "output_tokens_details":{"reasoning_tokens":null},
        "total_tokens":total_tokens
    }}))
}

fn jev_choice_to_openai(
    name: &str,
    question: &Map<String, Value>,
    answer: &Map<String, Value>,
) -> Result<Value> {
    only(answer, &["type", "choice", "confidence", "probabilities"])?;
    let choices = question
        .get("choices")
        .and_then(Value::as_array)
        .ok_or(Error("missing choices"))?;
    let probabilities = obj(answer
        .get("probabilities")
        .ok_or(Error("missing probabilities"))?)?;
    if probabilities.len() != choices.len() {
        return Err(Error("incomplete probabilities"));
    }
    let mut validated = Map::new();
    let mut array = Vec::with_capacity(choices.len());
    for choice in choices {
        let value = string(choice.get("value"))?;
        let p = probability(probabilities.get(value))?;
        validated.insert(value.to_owned(), json!(p));
        array.push(json!({"value":value,"probability":p}));
    }
    validate_distribution(&validated)?;
    let chosen = string(answer.get("choice"))?;
    let selected = probability(validated.get(chosen))?;
    if validated.values().any(|v| {
        v.as_f64().is_some_and(|p| {
            p > selected && !within_rounded_tolerance(p, selected, DISTRIBUTION_TOLERANCE, 2)
        })
    }) {
        return Err(Error("choice is not the most probable option"));
    }
    let confidence = probability(answer.get("confidence"))?;
    Ok(
        json!({"type":"choice","name":name,"choice":chosen,"confidence":confidence,"probabilities":array}),
    )
}

fn jev_score_to_openai(
    name: &str,
    question: &Map<String, Value>,
    answer: &Map<String, Value>,
) -> Result<Value> {
    only(
        answer,
        &["type", "score", "confidence", "legend", "probabilities"],
    )?;
    let levels = question
        .get("levels")
        .and_then(Value::as_array)
        .ok_or(Error("missing levels"))?;
    let legend = obj(answer.get("legend").ok_or(Error("missing legend"))?)?;
    let probabilities = obj(answer
        .get("probabilities")
        .ok_or(Error("missing probabilities"))?)?;
    if legend.len() != levels.len() || probabilities.len() != levels.len() {
        return Err(Error("incomplete score levels"));
    }
    let mut validated = Map::new();
    let mut array = Vec::with_capacity(levels.len());
    let mut expected_score = 0.0;
    for (index, level) in levels.iter().enumerate() {
        let key = index.to_string();
        let label = string(level.get("label"))?;
        if string(legend.get(&key))? != label {
            return Err(Error("score legend mismatch"));
        }
        let p = probability(probabilities.get(&key))?;
        expected_score += index as f64 * p;
        validated.insert(key, json!(p));
        array.push(json!({"value":index,"label":label,"probability":p}));
    }
    validate_distribution(&validated)?;
    let score = number(answer.get("score"))?;
    if score < 0.0
        || score > (levels.len() - 1) as f64
        || !within_rounded_tolerance(score, expected_score, SCORE_TOLERANCE, levels.len())
    {
        return Err(Error("score does not match distribution"));
    }
    let confidence = probability(answer.get("confidence"))?;
    Ok(
        json!({"type":"score","name":name,"score":score,"confidence":confidence,"probabilities":array}),
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    fn usage(input: u64, output: u64) -> Value {
        json!({"input_tokens":input,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens":output,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":input+output})
    }

    #[test]
    fn requests_preserve_named_questions_and_semantics() {
        let source = json!({"model":"jev-1.13.0","state":"ticket","questions":{
            "urgent":{"type":"noul","instructions":"urgent?"},
            "team":{"type":"choice","instructions":"team?","criteria":{"billing":null,"tech":"bugs"}},
            "severity":{"type":"score","instructions":"severity?","criteria":["low","high"]}
        }});
        let (openai, _) = jev_to_openai_request(&source, "gpt-6-luna").unwrap();
        assert_eq!(openai["model"], "gpt-6-luna");
        let names: BTreeSet<_> = openai["questions"]
            .as_array()
            .unwrap()
            .iter()
            .map(|q| q["name"].as_str().unwrap())
            .collect();
        assert_eq!(names, BTreeSet::from(["urgent", "team", "severity"]));
        let (round_trip, _) = openai_to_jev_request(&openai, "jev-1.13.0").unwrap();
        assert_eq!(round_trip["questions"]["urgent"]["type"], "noul");
    }

    #[test]
    fn rejects_lossy_inputs() {
        for q in [
            json!({"type":"noul","instructions":"x","criteria":{"true":"yes"}}),
            json!({"type":"box","instructions":"x"}),
        ] {
            assert!(
                jev_to_openai_request(
                    &json!({"model":"jev","state":"x","questions":{"id":q}}),
                    "gpt-6-luna"
                )
                .is_err()
            );
        }
        let request = json!({"model":"m","input":"x","questions":[{"type":"score","name":"s","instructions":"x","levels":[{"label":"a","description":"different"},{"label":"b"}]}]});
        assert!(openai_to_jev_request(&request, "jev").is_err());
    }

    #[test]
    fn answers_require_complete_probabilities_and_real_usage() {
        let request = json!({"model":"m","input":"x","questions":[{"type":"choice","name":"id","instructions":"x","choices":[{"value":"a"},{"value":"b"}]}]});
        let context = Context {
            questions: request["questions"].as_array().unwrap().clone(),
        };
        let mut response = json!({"model":"gpt-6-luna-2026","answers":[{"type":"choice","name":"id","choice":"a","confidence":0.5,"probabilities":[{"value":"a","probability":0.75},{"value":"b","probability":0.25}]}],"usage":usage(10,2)});
        let converted = openai_to_jev_response(&response, &context).unwrap();
        assert_eq!(converted["model"], "gpt-6-luna-2026");
        assert_eq!(converted["answers"]["id"]["probabilities"]["b"], 0.25);
        response["answers"][0]["probabilities"] = json!([]);
        assert!(openai_to_jev_response(&response, &context).is_err());
        response["answers"][0] = json!({"type":"refusal","name":"id"});
        let refusal = openai_to_jev_response(&response, &context).unwrap_err();
        assert_eq!(refusal.reason, Error("question refused"));
        assert_eq!(refusal.model.as_deref(), Some("gpt-6-luna-2026"));
        assert_eq!(refusal.usage, Some(usage(10, 2)));
        assert!(jev_to_openai_response(&json!({}), &context).is_err());
    }
    #[test]
    fn validates_choice_and_score_distributions() {
        let source = json!({"model":"jev", "state":"ticket", "questions":{
            "choice":{"type":"choice","instructions":"team?","criteria":{"a":null,"b":null}},
            "score":{"type":"score","instructions":"severity?","criteria":["low","high"]}
        }});
        let (_, context) = jev_to_openai_request(&source, "gpt-6-luna").unwrap();
        let mut response = json!({"model":"gpt-6-luna", "usage":usage(10,2), "answers":[
            {"type":"choice","name":"choice","choice":"a","confidence":0.5,"probabilities":[{"value":"a","probability":0.75},{"value":"b","probability":0.25}]},
            {"type":"score","name":"score","score":0.25,"confidence":0.5,"probabilities":[{"value":0,"label":"low","probability":0.75},{"value":1,"label":"high","probability":0.25}]}
        ]});
        assert!(openai_to_jev_response(&response, &context).is_ok());
        response["answers"][0]["probabilities"][1]["probability"] = json!(0.1);
        assert!(openai_to_jev_response(&response, &context).is_err());
        response["answers"][0]["probabilities"][1]["probability"] = json!(0.25);
        response["answers"][0]["choice"] = json!("b");
        assert!(openai_to_jev_response(&response, &context).is_err());
        response["answers"][0]["choice"] = json!("a");
        response["answers"][1]["score"] = json!(999);
        assert!(openai_to_jev_response(&response, &context).is_err());
        response["answers"][1]["score"] = json!(0.26);
        assert!(openai_to_jev_response(&response, &context).is_ok());
        response["answers"][1]["score"] = json!(0.5);
        assert!(openai_to_jev_response(&response, &context).is_err());
    }

    #[test]
    fn rounded_probability_and_score_tolerance_boundaries_are_inclusive() {
        let jev_request = json!({"model":"jev","state":"ticket","questions":{
            "choice":{"type":"choice","instructions":"team?","criteria":{"a":null,"b":null}},
            "score":{"type":"score","instructions":"severity?","criteria":["low","high"]}
        }});
        let (_, forward_context) = jev_to_openai_request(&jev_request, "gpt-6-luna").unwrap();
        let mut openai_response = json!({"model":"gpt-6-luna","usage":usage(10,2),"answers":[
            {"type":"choice","name":"choice","choice":"b","confidence":0.5,"probabilities":[{"value":"a","probability":0.499},{"value":"b","probability":0.5}]},
            {"type":"score","name":"score","score":0.27,"confidence":0.5,"probabilities":[{"value":0,"label":"low","probability":0.75},{"value":1,"label":"high","probability":0.25}]}
        ]});
        assert!(openai_to_jev_response(&openai_response, &forward_context).is_ok());
        openai_response["answers"][0]["probabilities"][0]["probability"] = json!(0.4989);
        assert!(openai_to_jev_response(&openai_response, &forward_context).is_err());
        openai_response["answers"][0]["probabilities"][0]["probability"] = json!(0.499);
        openai_response["answers"][1]["score"] = json!(0.2701);
        assert!(openai_to_jev_response(&openai_response, &forward_context).is_err());

        let openai_request = json!({"model":"gpt-6-luna","input":"ticket","questions":[
            {"type":"choice","name":"choice","instructions":"team?","choices":[{"value":"a"},{"value":"b"}]},
            {"type":"score","name":"score","instructions":"severity?","levels":[{"label":"low"},{"label":"high"}]}
        ]});
        let (_, reverse_context) = openai_to_jev_request(&openai_request, "jev").unwrap();
        let mut jev_response = json!({"model":"jev","usage":{"input_tokens":10,"output_tokens":2},"answers":{
            "choice":{"type":"choice","choice":"b","confidence":0.5,"probabilities":{"a":0.499,"b":0.5}},
            "score":{"type":"score","score":0.27,"confidence":0.5,"legend":{"0":"low","1":"high"},"probabilities":{"0":0.75,"1":0.25}}
        }});
        assert!(jev_to_openai_response(&jev_response, &reverse_context).is_ok());
        jev_response["answers"]["choice"]["probabilities"]["a"] = json!(0.4989);
        assert!(jev_to_openai_response(&jev_response, &reverse_context).is_err());
        jev_response["answers"]["choice"]["probabilities"]["a"] = json!(0.499);
        jev_response["answers"]["score"]["score"] = json!(0.2701);
        assert!(jev_to_openai_response(&jev_response, &reverse_context).is_err());
    }

    #[test]
    fn rejects_unrepresentable_usage_without_discarding_provider_accounting() {
        let source = json!({"model":"jev","state":"ticket","questions":{"urgent":{"type":"noul","instructions":"urgent?"}}});
        let (_, context) = jev_to_openai_request(&source, "gpt-6-luna").unwrap();
        let mut response = json!({"model":"gpt-6-luna-2026","answers":[{"type":"predicate","name":"urgent","probability":0.8}],"usage":usage(10,2)});
        assert_eq!(
            openai_to_jev_response(&response, &context).unwrap()["usage"],
            json!({"input_tokens":10,"output_tokens":2})
        );
        response["usage"]["input_tokens_details"]["cache_write_tokens"] = json!(3);
        let error = openai_to_jev_response(&response, &context).unwrap_err();
        assert_eq!(
            error.reason,
            Error("detailed usage cannot be represented by Jev")
        );
        assert_eq!(error.usage, Some(response["usage"].clone()));
        response["usage"]["input_tokens_details"]["cache_write_tokens"] = json!(0);
        response["usage"]["total_tokens"] = json!(11);
        assert_eq!(
            openai_to_jev_response(&response, &context)
                .unwrap_err()
                .usage,
            Some(response["usage"].clone())
        );
    }

    #[test]
    fn openai_to_jev_maps_named_questions_and_rejects_unsupported_input() {
        let request = json!({"model":"gpt-6-luna","input":"ticket","questions":[
            {"type":"predicate","name":"urgent","instructions":"urgent?"},
            {"type":"choice","name":"team","instructions":"team?","choices":[{"value":"billing","description":"payments"},{"value":"tech"}]},
            {"type":"score","name":"severity","instructions":"severity?","levels":[{"label":"low"},{"label":"high"}]}
        ]});
        let (jev, context) = openai_to_jev_request(&request, "jev-1.14.0").unwrap();
        assert_eq!(jev["model"], "jev-1.14.0");
        assert_eq!(jev["questions"]["team"]["criteria"]["billing"], "payments");
        assert!(jev["questions"]["team"]["criteria"]["tech"].is_null());
        assert_eq!(context.questions.len(), 3);
        let mut invalid = request.clone();
        invalid["questions"][1]["name"] = json!("urgent");
        assert!(openai_to_jev_request(&invalid, "jev").is_err());
        invalid = request.clone();
        invalid["questions"][1]["choices"][0]["value"] = json!(true);
        assert!(openai_to_jev_request(&invalid, "jev").is_err());
        invalid = request.clone();
        invalid["prompt_cache_key"] = json!("cache");
        assert!(openai_to_jev_request(&invalid, "jev").is_err());
        invalid = request;
        invalid["input"] = json!([{"role":"user","content":"ticket"}]);
        assert!(openai_to_jev_request(&invalid, "jev").is_err());
    }

    #[test]
    fn jev_to_openai_preserves_order_probabilities_score_and_nullable_details() {
        let request = json!({"model":"gpt-6-luna","input":"ticket","questions":[
            {"type":"predicate","name":"urgent","instructions":"urgent?"},
            {"type":"choice","name":"team","instructions":"team?","choices":[{"value":"billing"},{"value":"tech"}]},
            {"type":"score","name":"severity","instructions":"severity?","levels":[{"label":"low"},{"label":"high"}]}
        ]});
        let (_, context) = openai_to_jev_request(&request, "jev").unwrap();
        let mut response = json!({"model":"jev-1.14.0","answers":{
            "severity":{"type":"score","score":0.25,"confidence":0.5,"legend":{"0":"low","1":"high"},"probabilities":{"0":0.75,"1":0.25}},
            "team":{"type":"choice","choice":"billing","confidence":0.5,"probabilities":{"billing":0.75,"tech":0.25}},
            "urgent":{"type":"noul","noul":0.9}
        },"usage":{"input_tokens":12,"output_tokens":3}});
        let converted = jev_to_openai_response(&response, &context).unwrap();
        assert_eq!(converted["model"], "jev-1.14.0");
        assert_eq!(converted["answers"][0]["name"], "urgent");
        assert_eq!(converted["answers"][1]["name"], "team");
        assert_eq!(converted["answers"][1]["probabilities"][1]["value"], "tech");
        assert_eq!(converted["answers"][2]["score"], 0.25);
        assert_eq!(converted["answers"][2]["probabilities"][1]["label"], "high");
        assert_eq!(converted["usage"]["input_tokens"], 12);
        assert_eq!(converted["usage"]["output_tokens"], 3);
        assert_eq!(converted["usage"]["total_tokens"], 15);
        assert!(converted["usage"]["input_tokens_details"]["cached_tokens"].is_null());
        assert!(converted["usage"]["input_tokens_details"]["cache_write_tokens"].is_null());
        assert!(converted["usage"]["output_tokens_details"]["reasoning_tokens"].is_null());
        response["answers"]["severity"]["legend"]["1"] = json!("different");
        let error = jev_to_openai_response(&response, &context).unwrap_err();
        assert_eq!(error.usage, Some(response["usage"].clone()));
        assert_eq!(error.model.as_deref(), Some("jev-1.14.0"));
        response["answers"]["severity"]["legend"]["1"] = json!("high");
        response["usage"]["input_tokens"] = json!(u64::MAX);
        let overflow = jev_to_openai_response(&response, &context).unwrap_err();
        assert_eq!(overflow.reason, Error("token total overflow"));
        assert_eq!(overflow.usage, Some(response["usage"].clone()));
    }
}
