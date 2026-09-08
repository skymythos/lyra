use std::{collections::HashSet, fs};

use serde::Deserialize;

#[derive(Debug, Deserialize)]
struct Manifest {
    baseline_commit: String,
    allowed_nondeterminism: Vec<String>,
    cases: Vec<ContractCase>,
}

#[derive(Debug, Deserialize)]
struct ContractCase {
    id: String,
    area: String,
    oracle: String,
}

#[test]
fn contract_manifest_is_pinned_complete_and_unambiguous() {
    let raw = fs::read_to_string("tests/contract/manifest.json").expect("read contract manifest");
    let manifest: Manifest = serde_json::from_str(&raw).expect("decode contract manifest");
    assert_eq!(
        manifest.baseline_commit,
        "b9ebe325d719f2658d6fd390b29f3b9fa7bad225"
    );
    assert_eq!(
        manifest.allowed_nondeterminism,
        ["request_id", "timestamp", "internal_scheduling_order"]
    );

    let mut ids = HashSet::new();
    let mut areas = HashSet::new();
    for case in &manifest.cases {
        assert!(ids.insert(case.id.as_str()), "duplicate case {}", case.id);
        assert!(
            !case.oracle.trim().is_empty(),
            "empty oracle for {}",
            case.id
        );
        areas.insert(case.area.as_str());
    }
    for required in [
        "http",
        "auth",
        "routing",
        "quota",
        "stream",
        "provider",
        "usage",
        "identity",
        "metrics",
        "observability",
        "runtime",
    ] {
        assert!(areas.contains(required), "missing contract area {required}");
    }
}
