use tempfile::tempdir;

use super::*;

fn report(request_id: &str) -> UsageReport {
    UsageReport {
        request_id: request_id.into(),
        model: "model".into(),
        status: "success".into(),
        ..UsageReport::default()
    }
}

#[test]
fn persists_order_and_recovers_unacknowledged_reports() {
    let directory = tempdir().unwrap();
    {
        let outbox = DurableUsageOutbox::open(directory.path()).unwrap();
        let mut first = report("first");
        first.ts = "2026-08-16T21:34:56.123456789Z".into();
        assert_eq!(outbox.append(&first).unwrap(), 0);
        assert_eq!(outbox.append(&report("second")).unwrap(), 1);
        let batch = outbox.lease_batch(8, usize::MAX).unwrap();
        assert_eq!(
            batch
                .iter()
                .map(|pending| pending.report.request_id.as_str())
                .collect::<Vec<_>>(),
            ["first", "second"]
        );
    }
    let reopened = DurableUsageOutbox::open(directory.path()).unwrap();
    assert_eq!(reopened.depth(), 2);
    let replay = reopened.lease_batch(8, usize::MAX).unwrap();
    assert_eq!(replay.len(), 2);
    assert_eq!(replay[0].sequence, 0);
    assert_eq!(replay[0].report.ts, "2026-08-16T21:34:56.123456789Z");
    assert_eq!(replay[1].sequence, 1);
}

#[test]
fn acknowledges_only_recorded_sequences() {
    let directory = tempdir().unwrap();
    let outbox = DurableUsageOutbox::open(directory.path()).unwrap();
    outbox.append(&report("first")).unwrap();
    outbox.append(&report("second")).unwrap();
    let leased = outbox.lease_batch(8, usize::MAX).unwrap();
    outbox.acknowledge(&[leased[0].sequence]).unwrap();
    outbox.release(&[leased[1].sequence]).unwrap();
    assert_eq!(outbox.depth(), 1);
    let remaining = outbox.lease_batch(8, usize::MAX).unwrap();
    assert_eq!(remaining[0].report.request_id, "second");
}

#[test]
fn permanent_rejection_is_moved_out_of_pending_atomically() {
    let directory = tempdir().unwrap();
    let outbox = DurableUsageOutbox::open(directory.path()).unwrap();
    outbox.append(&report("invalid")).unwrap();
    let leased = outbox.lease_batch(1, usize::MAX).unwrap();
    outbox.dead_letter(&leased, "platform_rejected").unwrap();
    assert_eq!(outbox.depth(), 0);
    assert!(outbox.lease_batch(1, usize::MAX).unwrap().is_empty());
    assert!(
        outbox
            .inner
            .db
            .begin_read()
            .unwrap()
            .open_table(RECORDS)
            .unwrap()
            .get(dead_letter_key(0).as_slice())
            .unwrap()
            .is_some()
    );
}

#[test]
fn rejects_invalid_legacy_json_before_advancing_sequence() {
    let directory = tempdir().unwrap();
    let outbox = DurableUsageOutbox::open(directory.path()).unwrap();
    assert!(outbox.append_serialized(b"not-json").is_err());
    assert_eq!(outbox.append(&report("valid")).unwrap(), 0);
}

#[test]
fn accepts_legacy_durable_report_without_timestamp() {
    let directory = tempdir().unwrap();
    let outbox = DurableUsageOutbox::open(directory.path()).unwrap();
    let legacy = br#"{"apikey_id":1,"request_id":"legacy","model":"model","is_stream":false,"latency_ms":1,"status":"success","token_detail":{"family":"openai","usage":{}}}"#;

    assert_eq!(outbox.append_serialized(legacy).unwrap(), 0);
    let leased = outbox.lease_batch(1, usize::MAX).unwrap();

    assert_eq!(leased.len(), 1);
    assert!(leased[0].report.ts.is_empty());
}

pub(super) fn commit_barrier(operation: &str, stage: &str) {
    if std::env::var("OUTBOX_CRASH_BARRIER").ok().as_deref()
        == Some(&format!("{operation}/{stage}"))
    {
        pause_child();
    }
}

fn pause_child() {
    use std::io::{Read, Write};
    println!("OUTBOX_READY");
    std::io::stdout().flush().unwrap();
    let mut byte = [0];
    std::io::stdin().read_exact(&mut byte).unwrap();
}

#[test]
fn crash_child() {
    let Ok(directory) = std::env::var("OUTBOX_CRASH_DIRECTORY") else {
        return;
    };
    let outbox = DurableUsageOutbox::open(directory).unwrap();
    let operation = std::env::var("OUTBOX_CRASH_OPERATION").unwrap();
    if operation == "append" {
        outbox.append(&report("durable-before-kill")).unwrap();
        pause_child();
    } else {
        let pending = outbox.lease_batch(8, usize::MAX).unwrap();
        if operation == "ack" {
            outbox.acknowledge(&[pending[0].sequence]).unwrap();
        } else {
            outbox.dead_letter(&pending, "rejected").unwrap();
        }
    }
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
fn killed_process_recovers_committed_facts_and_atomic_moves() {
    use std::process::{Command, Stdio};
    for (operation, stage) in [
        ("append", "returned"),
        ("ack", "before"),
        ("ack", "after"),
        ("dead-letter", "before"),
        ("dead-letter", "after"),
    ] {
        let directory = tempdir().unwrap();
        if operation != "append" {
            DurableUsageOutbox::open(directory.path())
                .unwrap()
                .append(&report("pending"))
                .unwrap();
        }
        let mut child = Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "usage::outbox::tests::crash_child",
                "--nocapture",
            ])
            .env("OUTBOX_CRASH_DIRECTORY", directory.path())
            .env("OUTBOX_CRASH_OPERATION", operation)
            .env("OUTBOX_CRASH_BARRIER", format!("{operation}/{stage}"))
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::inherit())
            .spawn()
            .unwrap();
        // Keep stdin open through wait(): Child::wait otherwise closes it before reaping.
        let _stdin = child.stdin.take().expect("child stdin must be piped");
        wait_for_barrier(&mut child, "OUTBOX_READY", &format!("{operation}/{stage}"));
        child.kill().unwrap();
        let status = child.wait().unwrap();
        #[cfg(unix)]
        {
            use std::os::unix::process::ExitStatusExt;
            assert_eq!(status.signal(), Some(9), "child must terminate via SIGKILL");
        }
        #[cfg(not(unix))]
        assert!(!status.success());
        let reopened = DurableUsageOutbox::open(directory.path()).unwrap();
        let was_removed = operation != "append" && stage == "after";
        assert_eq!(
            reopened.depth(),
            usize::from(!was_removed),
            "{operation}/{stage}"
        );
        let read = reopened.inner.db.begin_read().unwrap();
        let table = read.open_table(RECORDS).unwrap();
        assert_eq!(
            table.get(pending_key(0).as_slice()).unwrap().is_some(),
            !was_removed
        );
        assert_eq!(
            table.get(dead_letter_key(0).as_slice()).unwrap().is_some(),
            operation == "dead-letter" && stage == "after"
        );
        assert_eq!(reopened.append(&report("next")).unwrap(), 1);
    }
}

#[test]
fn concurrent_appends_allocate_unique_sequences_and_duplicate_ack_is_safe() {
    let directory = tempdir().unwrap();
    let outbox = DurableUsageOutbox::open(directory.path()).unwrap();
    let workers = (0..4)
        .map(|worker| {
            let outbox = outbox.clone();
            std::thread::spawn(move || {
                (0..12)
                    .map(|index| {
                        outbox
                            .append(&report(&format!("{worker}-{index}")))
                            .unwrap()
                    })
                    .collect::<Vec<_>>()
            })
        })
        .collect::<Vec<_>>();
    let mut sequences = workers
        .into_iter()
        .flat_map(|worker| worker.join().unwrap())
        .collect::<Vec<_>>();
    sequences.sort_unstable();
    assert_eq!(sequences, (0..48).collect::<Vec<_>>());
    outbox.acknowledge(&[0, 0, 100]).unwrap();
    outbox.acknowledge(&[0]).unwrap();
    assert_eq!(outbox.depth(), 47);
}

#[test]
fn lease_limits_retry_and_release_all_preserve_order() {
    let directory = tempdir().unwrap();
    let outbox = DurableUsageOutbox::open(directory.path()).unwrap();
    let body = serde_json::to_vec(&report("one")).unwrap();
    outbox.append_serialized(&body).unwrap();
    outbox.append(&report("two")).unwrap();
    outbox.append(&report("six")).unwrap();
    assert_eq!(outbox.lease_batch(0, 0).unwrap()[0].sequence, 0);
    outbox.release(&[0]).unwrap();
    assert_eq!(outbox.lease_batch(9, body.len() * 2).unwrap().len(), 2);
    assert_eq!(outbox.lease_batch(9, usize::MAX).unwrap()[0].sequence, 2);
    assert!(outbox.lease_batch(9, usize::MAX).unwrap().is_empty());
    outbox.release_all().unwrap();
    assert_eq!(outbox.lease_batch(2, 1).unwrap()[0].sequence, 0);
}

fn seed(directory: &std::path::Path, entries: &[(&[u8], &[u8])]) {
    let db = Database::create(directory.join(schema::FILE_NAME)).unwrap();
    let write = db.begin_write().unwrap();
    {
        let mut table = write.open_table(RECORDS).unwrap();
        for (key, value) in entries {
            table.insert(*key, *value).unwrap();
        }
    }
    write.commit().unwrap();
}

#[test]
fn metadata_recovery_includes_dead_letters_and_rejects_regression_or_overflow() {
    let body = serde_json::to_vec(&report("saved")).unwrap();
    let directory = tempdir().unwrap();
    seed(directory.path(), &[(dead_letter_key(9).as_slice(), &body)]);
    assert_eq!(
        DurableUsageOutbox::open(directory.path())
            .unwrap()
            .append(&report("next"))
            .unwrap(),
        10
    );
    for (sequence, metadata, exhausted) in [
        (9, vec![0], false),
        (9, 9u64.to_be_bytes().to_vec(), false),
        (u64::MAX, u64::MAX.to_be_bytes().to_vec(), true),
    ] {
        let directory = tempdir().unwrap();
        seed(
            directory.path(),
            &[
                (pending_key(sequence).as_slice(), &body),
                (NEXT_SEQUENCE_KEY, &metadata),
            ],
        );
        let error = DurableUsageOutbox::open(directory.path()).err().unwrap();
        assert!(if exhausted {
            matches!(error, OutboxError::SequenceExhausted)
        } else {
            matches!(error, OutboxError::CorruptMetadata)
        });
    }
    let directory = tempdir().unwrap();
    seed(
        directory.path(),
        &[(NEXT_SEQUENCE_KEY, &u64::MAX.to_be_bytes())],
    );
    let outbox = DurableUsageOutbox::open(directory.path()).unwrap();
    assert!(matches!(
        outbox.append(&report("exhausted")),
        Err(OutboxError::SequenceExhausted)
    ));
    assert_eq!(outbox.depth(), 0);
}

#[test]
fn malformed_later_report_does_not_partially_lease_batch() {
    let directory = tempdir().unwrap();
    let body = serde_json::to_vec(&report("valid")).unwrap();
    seed(
        directory.path(),
        &[
            (pending_key(0).as_slice(), &body),
            (pending_key(1).as_slice(), b"invalid"),
        ],
    );
    let outbox = DurableUsageOutbox::open(directory.path()).unwrap();
    assert!(outbox.lease_batch(2, usize::MAX).is_err());
    assert_eq!(outbox.lease_batch(1, usize::MAX).unwrap()[0].sequence, 0);
}

#[test]
fn old_unknown_and_incomplete_directories_fail_closed() {
    for name in [
        "CURRENT",
        "MANIFEST-000001",
        "000001.sst",
        ".usage-outbox-migrate-incomplete",
        "unknown",
    ] {
        let directory = tempdir().unwrap();
        fs::write(directory.path().join(name), []).unwrap();
        assert!(DurableUsageOutbox::open(directory.path()).is_err());
        assert!(!directory.path().join(schema::FILE_NAME).exists());
    }
    let directory = tempdir().unwrap();
    fs::write(directory.path().join(schema::FILE_NAME), []).unwrap();
    assert!(DurableUsageOutbox::open(directory.path()).is_err());
}

#[derive(Debug)]
struct FailingBackend {
    file: Mutex<fs::File>,
    fail_write: Arc<std::sync::atomic::AtomicBool>,
    fail_sync_after: Arc<std::sync::atomic::AtomicBool>,
}

impl redb::StorageBackend for FailingBackend {
    fn len(&self) -> std::io::Result<u64> {
        Ok(self.file.lock().unwrap().metadata()?.len())
    }
    fn read(&self, offset: u64, out: &mut [u8]) -> std::io::Result<()> {
        use std::io::{Read, Seek, SeekFrom};
        let mut file = self.file.lock().unwrap();
        file.seek(SeekFrom::Start(offset))?;
        file.read_exact(out)
    }
    fn set_len(&self, len: u64) -> std::io::Result<()> {
        self.file.lock().unwrap().set_len(len)
    }
    fn sync_data(&self) -> std::io::Result<()> {
        self.file.lock().unwrap().sync_data()?;
        if self.fail_sync_after.swap(false, Ordering::SeqCst) {
            return Err(std::io::Error::other(
                "sync completed but outcome reported as failure",
            ));
        }
        Ok(())
    }
    fn write(&self, offset: u64, data: &[u8]) -> std::io::Result<()> {
        use std::io::{Seek, SeekFrom, Write};
        if self.fail_write.load(Ordering::SeqCst) {
            return Err(std::io::Error::other("injected backend write failure"));
        }
        let mut file = self.file.lock().unwrap();
        file.seek(SeekFrom::Start(offset))?;
        file.write_all(data)
    }
}

#[test]
fn storage_write_failure_does_not_advance_memory_or_lose_pending() {
    use std::sync::atomic::AtomicBool;
    for operation in ["append", "ack", "dead-letter"] {
        let directory = tempdir().unwrap();
        let fail_write = Arc::new(AtomicBool::new(false));
        let file = fs::OpenOptions::new()
            .create_new(true)
            .read(true)
            .write(true)
            .open(directory.path().join(schema::FILE_NAME))
            .unwrap();
        let db = Database::builder()
            .create_with_backend(FailingBackend {
                file: Mutex::new(file),
                fail_write: fail_write.clone(),
                fail_sync_after: Arc::new(AtomicBool::new(false)),
            })
            .unwrap();
        let outbox = DurableUsageOutbox::from_database(db, None).unwrap();
        outbox.append(&report("retained")).unwrap();
        let pending = outbox.lease_batch(1, usize::MAX).unwrap();
        fail_write.store(true, Ordering::SeqCst);
        let failed = match operation {
            "append" => outbox.append(&report("not-accepted")).map(|_| ()),
            "ack" => outbox.acknowledge(&[0]),
            _ => outbox.dead_letter(&pending, "rejected"),
        };
        assert!(failed.is_err(), "{operation}");
        assert_eq!(outbox.depth(), 1);
        assert_eq!(outbox.inner.state.lock().unwrap().next_sequence, 1);
        fail_write.store(false, Ordering::SeqCst);
        drop(outbox);
        let reopened = DurableUsageOutbox::open(directory.path()).unwrap();
        assert_eq!(reopened.depth(), 1, "{operation}");
        assert_eq!(
            reopened.lease_batch(1, usize::MAX).unwrap()[0]
                .report
                .request_id,
            "retained"
        );
        assert_eq!(reopened.append(&report("retry")).unwrap(), 1);
    }
}

#[test]
fn completed_sync_error_never_accepts_and_recovers_only_whole_transactions() {
    use std::sync::atomic::AtomicBool;
    for operation in ["append", "ack", "dead-letter"] {
        let directory = tempdir().unwrap();
        let fail_sync_after = Arc::new(AtomicBool::new(false));
        let file = fs::OpenOptions::new()
            .create_new(true)
            .read(true)
            .write(true)
            .open(directory.path().join(schema::FILE_NAME))
            .unwrap();
        let db = Database::builder()
            .create_with_backend(FailingBackend {
                file: Mutex::new(file),
                fail_write: Arc::new(AtomicBool::new(false)),
                fail_sync_after: fail_sync_after.clone(),
            })
            .unwrap();
        let outbox = DurableUsageOutbox::from_database(db, None).unwrap();
        outbox.append(&report("original")).unwrap();
        let pending = outbox.lease_batch(1, usize::MAX).unwrap();
        // The actual storage sync happens before the injected error. This models
        // an uncertain commit rather than a transaction aborted before any I/O.
        fail_sync_after.store(true, Ordering::SeqCst);
        let result = match operation {
            "append" => outbox.append(&report("uncertain")).map(|_| ()),
            "ack" => outbox.acknowledge(&[0]),
            _ => outbox.dead_letter(&pending, "rejected"),
        };
        assert!(result.is_err(), "{operation}");
        assert_eq!(outbox.depth(), 1);
        assert_eq!(outbox.inner.state.lock().unwrap().next_sequence, 1);
        drop(outbox);
        let reopened = DurableUsageOutbox::open(directory.path()).unwrap();
        let read = reopened.inner.db.begin_read().unwrap();
        let table = read.open_table(RECORDS).unwrap();
        let next =
            schema::decode_u64(table.get(NEXT_SEQUENCE_KEY).unwrap().unwrap().value()).unwrap();
        let original = table.get(pending_key(0).as_slice()).unwrap().is_some();
        let new = table.get(pending_key(1).as_slice()).unwrap().is_some();
        let dead = table.get(dead_letter_key(0).as_slice()).unwrap().is_some();
        match operation {
            "append" => {
                assert!(original && !dead);
                assert_eq!(next, if new { 2 } else { 1 });
                assert_eq!(reopened.depth(), if new { 2 } else { 1 });
            }
            "ack" => {
                assert!(!new && !dead);
                assert_eq!(next, 1);
                assert_eq!(reopened.depth(), usize::from(original));
            }
            _ => {
                assert!(!new);
                assert_ne!(original, dead);
                assert_eq!(next, 1);
                assert_eq!(reopened.depth(), usize::from(original));
            }
        }
    }
}

#[test]
fn only_one_concurrent_initializer_owns_a_new_nested_directory() {
    let root = tempdir().unwrap();
    let path = root.path().join("one/two/outbox");
    let barrier = Arc::new(std::sync::Barrier::new(4));
    let workers = (0..4)
        .map(|_| {
            let path = path.clone();
            let barrier = barrier.clone();
            std::thread::spawn(move || {
                barrier.wait();
                let outbox = DurableUsageOutbox::open(path);
                barrier.wait();
                outbox.is_ok()
            })
        })
        .collect::<Vec<_>>();
    assert_eq!(
        workers
            .into_iter()
            .map(|worker| worker.join().unwrap())
            .filter(|success| *success)
            .count(),
        1
    );
    let outbox = DurableUsageOutbox::open(&path).unwrap();
    assert_eq!(outbox.append(&report("nested")).unwrap(), 0);
    assert!(DurableUsageOutbox::open(&path).is_err());
    drop(outbox);
    assert_eq!(DurableUsageOutbox::open(&path).unwrap().depth(), 1);
}

#[test]
fn existing_redb_without_the_outbox_table_is_rejected() {
    let directory = tempdir().unwrap();
    drop(Database::create(directory.path().join(schema::FILE_NAME)).unwrap());
    assert!(DurableUsageOutbox::open(directory.path()).is_err());
}
