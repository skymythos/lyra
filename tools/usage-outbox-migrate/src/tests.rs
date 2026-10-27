use super::*;
use redb::ReadableTableMetadata;
use schema::{DEAD_LETTER_PREFIX, NEXT_SEQUENCE_KEY, PENDING_PREFIX, sequence_key};

fn payload() -> Vec<u8> {
    br#"{"apikey_id":1,"request_id":"legacy","model":"model","is_stream":false,"latency_ms":1,"status":"success","token_detail":{"family":"openai","usage":{}}}"#.to_vec()
}

fn source(path: &Path) -> DB {
    let mut options = Options::default();
    options.create_if_missing(true);
    let db = DB::open(&options, path).unwrap();
    db.put(sequence_key(PENDING_PREFIX, 3), payload()).unwrap();
    db.put(sequence_key(DEAD_LETTER_PREFIX, 8), serde_json::to_vec(&serde_json::json!({"reason": "rejected", "report": serde_json::from_slice::<serde_json::Value>(&payload()).unwrap()})).unwrap()).unwrap();
    db.put(NEXT_SEQUENCE_KEY, 9u64.to_be_bytes()).unwrap();
    db
}

#[test]
fn migration_is_byte_identical_retains_source_and_retries_idempotently() {
    let root = tempfile::tempdir().unwrap();
    let source_path = root.path().join("source");
    let destination = root.path().join("destination");
    drop(source(&source_path));
    assert_eq!(migrate(&source_path, &destination).unwrap(), 3);
    assert!(source_path.join("CURRENT").is_file());
    assert_eq!(migrate(&source_path, &destination).unwrap(), 3);
    let db = DB::open(&Options::default(), &source_path).unwrap();
    verify(&db, &destination.join(schema::FILE_NAME), Some(3)).unwrap();
}

#[test]
fn active_writer_is_rejected_without_publishing_destination() {
    let root = tempfile::tempdir().unwrap();
    let source_path = root.path().join("source");
    let destination = root.path().join("destination");
    let _writer = source(&source_path);
    assert!(migrate(&source_path, &destination).is_err());
    assert!(!destination.join(schema::FILE_NAME).exists());
}

#[test]
fn corrupt_sources_never_publish_a_database() {
    for corruption in ["json", "key", "metadata", "behind", "overflow", "required"] {
        let root = tempfile::tempdir().unwrap();
        let source_path = root.path().join("source");
        let destination = root.path().join("destination");
        let db = source(&source_path);
        match corruption {
            "json" => db
                .put(sequence_key(PENDING_PREFIX, 3), b"not-json")
                .unwrap(),
            "key" => db.put(b"unknown", b"{}").unwrap(),
            "metadata" => db.put(NEXT_SEQUENCE_KEY, [1]).unwrap(),
            "behind" => db.put(NEXT_SEQUENCE_KEY, 8u64.to_be_bytes()).unwrap(),
            "overflow" => db
                .put(sequence_key(PENDING_PREFIX, u64::MAX), payload())
                .unwrap(),
            _ => db.put(sequence_key(PENDING_PREFIX, 3), b"{}").unwrap(),
        }
        drop(db);
        assert!(migrate(&source_path, &destination).is_err(), "{corruption}");
        assert!(!destination.join(schema::FILE_NAME).exists());
        assert!(source_path.join("CURRENT").is_file());
    }
}

pub(super) fn migration_barrier(stage: &str) {
    if std::env::var("MIGRATION_CRASH_BARRIER").ok().as_deref() == Some(stage) {
        use std::io::{Read, Write};
        println!("MIGRATION_READY");
        std::io::stdout().flush().unwrap();
        std::io::stdin().read_exact(&mut [0]).unwrap();
    }
}

#[test]
fn migration_child() {
    let Some(source) = std::env::var_os("MIGRATION_SOURCE") else {
        return;
    };
    migrate(
        Path::new(&source),
        Path::new(&std::env::var_os("MIGRATION_DESTINATION").unwrap()),
    )
    .unwrap();
}

// Bound the handshake so a stuck child fails CI instead of hanging it. On
// timeout, EOF, or read failure, reap the child before reporting the failure.
fn wait_for_barrier(child: &mut std::process::Child, marker: &'static str, context: &str) {
    use std::{
        io::{BufRead, BufReader},
        sync::mpsc,
        time::Duration,
    };
    let stdout = child.stdout.take().expect("child stdout must be piped");
    let (sender, receiver) = mpsc::channel();
    let reader = std::thread::spawn(move || {
        let mut stdout = BufReader::new(stdout);
        let mut line = String::new();
        let result = loop {
            match stdout.read_line(&mut line) {
                Ok(0) => break Err("child exited before barrier".to_string()),
                Ok(_) if line.contains(marker) => break Ok(()),
                Ok(_) => line.clear(),
                Err(error) => break Err(format!("child stdout read failed: {error}")),
            }
        };
        // A timeout may drop the receiver while child termination unblocks us.
        let _ = sender.send(result);
    });
    let result = receiver.recv_timeout(Duration::from_secs(10));
    if !matches!(result, Ok(Ok(()))) {
        let killed = child.kill();
        let waited = child.wait();
        let joined = reader.join();
        panic!(
            "barrier failed for {context}: {result:?}; kill={killed:?}; wait={waited:?}; reader={joined:?}"
        );
    }
    reader
        .join()
        .expect("barrier reader must exit after its signal");
}

#[test]
fn interrupted_migration_has_only_whole_outcomes_and_can_be_retried() {
    use std::process::{Command, Stdio};
    for stage in [
        "before-commit",
        "after-commit",
        "after-publish",
        "after-directory-sync",
        "after-verify",
    ] {
        let root = tempfile::tempdir().unwrap();
        let source_path = root.path().join("source");
        let other_source_path = root.path().join("other-source");
        let destination = root.path().join("nested/new/destination");
        drop(source(&source_path));
        drop(source(&other_source_path));
        let mut child = Command::new(std::env::current_exe().unwrap())
            .args(["--exact", "tests::migration_child", "--nocapture"])
            .env("MIGRATION_SOURCE", &source_path)
            .env("MIGRATION_DESTINATION", &destination)
            .env("MIGRATION_CRASH_BARRIER", stage)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::inherit())
            .spawn()
            .unwrap();
        // Keep stdin open through wait(): Child::wait otherwise closes it before reaping.
        let _stdin = child.stdin.take().expect("child stdin must be piped");
        wait_for_barrier(&mut child, "MIGRATION_READY", stage);
        // A different source cannot race this destination or delete its live
        // staging file; runtime uses this exact same permanent directory lock.
        assert!(migrate(&other_source_path, &destination).is_err());
        assert!(directory::prepare_and_lock(&destination, schema::LOCK_FILE_NAME).is_err());
        child.kill().unwrap();
        let status = child.wait().unwrap();
        #[cfg(unix)]
        {
            use std::os::unix::process::ExitStatusExt;
            assert_eq!(status.signal(), Some(9), "child must terminate via SIGKILL");
        }
        #[cfg(not(unix))]
        assert!(!status.success());
        let published = !matches!(stage, "before-commit" | "after-commit");
        assert_eq!(destination.join(schema::FILE_NAME).exists(), published);
        assert_eq!(migrate(&source_path, &destination).unwrap(), 3);
        let mut names = fs::read_dir(&destination)
            .unwrap()
            .map(|entry| entry.unwrap().file_name().to_string_lossy().into_owned())
            .collect::<Vec<_>>();
        names.sort();
        assert_eq!(names, [schema::LOCK_FILE_NAME, schema::FILE_NAME]);
        let _runtime_lock =
            directory::prepare_and_lock(&destination, schema::LOCK_FILE_NAME).unwrap();
        let db = Database::open(destination.join(schema::FILE_NAME)).unwrap();
        assert_eq!(
            db.begin_read()
                .unwrap()
                .open_table(RECORDS)
                .unwrap()
                .len()
                .unwrap(),
            3
        );
    }
}

#[test]
fn changed_existing_destination_is_rejected_without_writing_it() {
    let root = tempfile::tempdir().unwrap();
    let source_path = root.path().join("source");
    let destination = root.path().join("destination");
    drop(source(&source_path));
    migrate(&source_path, &destination).unwrap();
    let final_path = destination.join(schema::FILE_NAME);
    let db = Database::open(&final_path).unwrap();
    let write = db.begin_write().unwrap();
    {
        let mut table = write.open_table(RECORDS).unwrap();
        table
            .insert(
                sequence_key(PENDING_PREFIX, 9).as_slice(),
                payload().as_slice(),
            )
            .unwrap();
        table
            .insert(NEXT_SEQUENCE_KEY, 10u64.to_be_bytes().as_slice())
            .unwrap();
    }
    write.commit().unwrap();
    drop(db);
    let before = fs::read(&final_path).unwrap();
    assert!(migrate(&source_path, &destination).is_err());
    assert_eq!(fs::read(&final_path).unwrap(), before);
}

#[test]
fn runtime_wire_contract_rejects_malformed_nested_and_optional_fields() {
    for (field, value) in [
        ("token_detail", serde_json::json!({})),
        ("token_detail", serde_json::json!({"family": "bad"})),
        (
            "token_detail",
            serde_json::json!({"family": "openai", "usage": []}),
        ),
        ("ts", serde_json::json!(1)),
        ("schema_version", serde_json::json!("one")),
        ("route_trace", serde_json::json!({})),
        (
            "tool_facts",
            serde_json::json!({"version": 1, "entries": [{}]}),
        ),
    ] {
        let root = tempfile::tempdir().unwrap();
        let source_path = root.path().join("source");
        let destination = root.path().join("destination");
        let db = source(&source_path);
        let mut report: serde_json::Value = serde_json::from_slice(&payload()).unwrap();
        report[field] = value;
        db.put(
            sequence_key(PENDING_PREFIX, 3),
            serde_json::to_vec(&report).unwrap(),
        )
        .unwrap();
        drop(db);
        assert!(migrate(&source_path, &destination).is_err(), "{field}");
        assert!(!destination.join(schema::FILE_NAME).exists());
    }
}

#[test]
fn unrelated_destination_files_and_fake_final_files_are_preserved() {
    for name in ["unknown", schema::FILE_NAME] {
        let root = tempfile::tempdir().unwrap();
        let source_path = root.path().join("source");
        let destination = root.path().join("destination");
        drop(source(&source_path));
        fs::create_dir(&destination).unwrap();
        fs::write(destination.join(name), b"retain").unwrap();
        assert!(migrate(&source_path, &destination).is_err());
        assert_eq!(fs::read(destination.join(name)).unwrap(), b"retain");
    }
}

#[test]
fn duplicate_json_fields_are_rejected_like_runtime() {
    let root = tempfile::tempdir().unwrap();
    let source_path = root.path().join("source");
    let destination = root.path().join("destination");
    let db = source(&source_path);
    let body =
        String::from_utf8(payload())
            .unwrap()
            .replacen("{", "{\"request_id\":\"duplicate\",", 1);
    db.put(sequence_key(PENDING_PREFIX, 3), body).unwrap();
    drop(db);
    assert!(migrate(&source_path, &destination).is_err());
    assert!(!destination.join(schema::FILE_NAME).exists());
}
