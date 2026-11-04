use super::*;
use std::collections::BTreeMap;
/// Untrusted hints only reorder existing models; they cannot add models or change fixed roles.
pub(crate) fn apply_affinity(r: &mut RunRequest) {
    let Some(hint) = r.affinity.take() else {
        return;
    };
    if !matches!(r.execution_version, 8 | 9)
        || hint.version != 1
        || hint.mode != r.plan.mode
        || hint.protocol != r.public_protocol
        || hint.bindings.is_empty()
    {
        return;
    }
    if r.plan.mode == PLAN_MODE_AUTO_V1 {
        let Some(a) = &r.plan.auto else { return };
        if !a
            .routing_policy
            .as_ref()
            .is_some_and(|p| p.session_affinity_enabled)
            || hint.protocol != a.api_protocol
        {
            return;
        }
        if let Some(model) = hint.bindings.get("answer")
            && super::auto::eligible(r).iter().any(|c| &c.model == model)
        {
            r.affinity = Some(Affinity {
                bindings: BTreeMap::from([("answer".into(), model.clone())]),
                ..hint
            });
        }
        return;
    }
    let (role, models) = if r.plan.mode == PLAN_MODE_ACCURACY_RESEARCH_V2 {
        ("researcher", &mut r.plan.researcher_models)
    } else if r.plan.composition_mode {
        ("panel", &mut r.plan.candidate_models)
    } else {
        ("panel", &mut r.plan.panel_models)
    };
    *models = reorder(models, role, &hint.bindings);
    let mut valid = BTreeMap::new();
    for (index, model) in models.iter().enumerate() {
        let key = format!("{role}:{index}");
        if hint.bindings.get(&key) == Some(model) {
            valid.insert(key, model.clone());
        }
    }
    for (key, model) in [
        ("verifier", &r.plan.verifier_model),
        ("analyst", &r.plan.analyst_model),
        ("synthesizer", &r.plan.synthesizer_model),
    ] {
        let allowed = key == "synthesizer"
            || key == "verifier" && r.plan.mode == PLAN_MODE_ACCURACY_RESEARCH_V2
            || key == "analyst"
                && r.plan.mode != PLAN_MODE_ACCURACY_RESEARCH_V2
                && !r.plan.composition_mode;
        if allowed && hint.bindings.get(key) == Some(model) {
            valid.insert(key.into(), model.clone());
        }
    }
    r.affinity = Some(Affinity {
        bindings: valid,
        ..hint
    })
}
fn reorder(models: &[String], role: &str, bindings: &BTreeMap<String, String>) -> Vec<String> {
    let mut result = vec![None; models.len()];
    let mut used = vec![false; models.len()];
    for (index, slot) in result.iter_mut().enumerate() {
        if let Some(model) = bindings.get(&format!("{role}:{index}"))
            && let Some(found) = models
                .iter()
                .enumerate()
                .position(|(i, m)| !used[i] && m == model)
        {
            *slot = Some(model.clone());
            used[found] = true;
        }
    }
    let mut remaining = models
        .iter()
        .enumerate()
        .filter(|(i, _)| !used[*i])
        .map(|(_, m)| m.clone());
    result
        .into_iter()
        .map(|m| m.or_else(|| remaining.next()).unwrap_or_default())
        .collect()
}
pub(crate) fn result_affinity(result: &mut RunResult, r: &RunRequest) {
    if !matches!(r.execution_version, 8 | 9) {
        return;
    }
    if r.plan.mode == PLAN_MODE_AUTO_V1
        && !r
            .plan
            .auto
            .as_ref()
            .and_then(|a| a.routing_policy.as_ref())
            .is_some_and(|p| p.session_affinity_enabled)
    {
        return;
    }
    let mut bindings = BTreeMap::new();
    if r.plan.mode == PLAN_MODE_AUTO_V1 {
        for a in &result.execution.attempts {
            if a.role == Role::Answer && a.status == AttemptStatus::Succeeded {
                bindings.insert("answer".into(), a.model.clone());
            }
        }
    } else {
        let role = if r.plan.mode == PLAN_MODE_ACCURACY_RESEARCH_V2 {
            Role::Researcher
        } else {
            Role::Panel
        };
        for (index, model) in super::validation::plan_panels(r).iter().enumerate() {
            if result.execution.attempts.iter().any(|a| {
                a.role == role && a.model == *model && a.status == AttemptStatus::Succeeded
            }) {
                bindings.insert(format!("{role}:{index}"), model.clone());
            }
        }
        for a in &result.execution.attempts {
            if matches!(a.role, Role::Analyst | Role::Verifier | Role::Synthesizer)
                && a.status == AttemptStatus::Succeeded
            {
                bindings.insert(a.role.to_string(), a.model.clone());
            }
        }
    }
    result.affinity = Some(Affinity {
        version: 1,
        mode: r.plan.mode.clone(),
        protocol: r.public_protocol.clone(),
        bindings,
    })
}
