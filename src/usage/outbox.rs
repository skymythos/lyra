use std::{
    collections::HashSet,
    fs,
    path::PathBuf,
    sync::{
        Arc, Mutex,
        atomic::{AtomicUsize, Ordering},
    },
};

use rocksdb::{DB, Direction, IteratorMode, Options, WriteBatch, WriteOptions};
use serde::Serialize;
use thiserror::Error;

use super::UsageReport;

const PENDING_PREFIX: u8 = b'p';
const DEAD_LETTER_PREFIX: u8 = b'd';
const NEXT_SEQUENCE_KEY: &[u8] = b"m/next-sequence";

#[derive(Clone, Debug, PartialEq)]
pub(crate) struct PendingUsageReport {
    pub(crate) sequence: u64,
    pub(crate) report: UsageReport,
}

#[derive(Debug, Error)]
pub(crate) enum OutboxError {
    #[error("usage outbox I/O failed: {0}")]
    Io(#[from] std::io::Error),
    #[error("usage outbox RocksDB operation failed: {0}")]
    RocksDb(#[from] rocksdb::Error),
    #[error("usage outbox report serialization failed: {0}")]
    Json(#[from] serde_json::Error),
    #[error("usage outbox metadata is corrupt")]
    CorruptMetadata,
    #[error("usage outbox sequence is exhausted")]
    SequenceExhausted,
    #[error("usage outbox lock is poisoned")]
    LockPoisoned,
}

struct Inner {
    db: DB,
    next_sequence: Mutex<u64>,
    leased: Mutex<HashSet<u64>>,
    depth: AtomicUsize,
}

/// Crash-durable usage facts ordered by a monotonically increasing sequence.
///
/// New reports are committed with RocksDB WAL sync before `append` returns.
/// Delivery workers lease entries only in memory and remove them only after
/// Platform records them, so a process death may replay a report but cannot
/// lose a durably accepted one.
#[derive(Clone)]
pub(crate) struct DurableUsageOutbox {
    inner: Arc<Inner>,
}

impl DurableUsageOutbox {
    pub(crate) fn open(directory: impl Into<PathBuf>) -> Result<Self, OutboxError> {
        let directory = directory.into();
        fs::create_dir_all(&directory)?;
        let mut options = Options::default();
        options.create_if_missing(true);
        options.set_max_open_files(128);
        let db = DB::open(&options, &directory)?;
        let next_sequence = match db.get(NEXT_SEQUENCE_KEY)? {
            Some(raw) => decode_u64(&raw)?,
            None => next_sequence_from_pending(&db)?,
        };
        let depth = count_pending(&db)?;
        Ok(Self {
            inner: Arc::new(Inner {
                db,
                next_sequence: Mutex::new(next_sequence),
                leased: Mutex::new(HashSet::new()),
                depth: AtomicUsize::new(depth),
            }),
        })
    }

    #[must_use]
    pub(crate) fn depth(&self) -> usize {
        self.inner.depth.load(Ordering::Acquire)
    }

    /// Persist one report and its next-sequence metadata atomically. WAL sync
    /// is mandatory: returning success is the durability barrier used by the
    /// Gateway response finalizer.
    pub(crate) fn append(&self, report: &UsageReport) -> Result<u64, OutboxError> {
        self.append_serialized(&serde_json::to_vec(report)?)
    }

    pub(crate) fn append_serialized(&self, body: &[u8]) -> Result<u64, OutboxError> {
        // Validate before committing legacy JSONL or caller-provided bytes.
        let _: UsageReport = serde_json::from_slice(body)?;
        let mut next = self
            .inner
            .next_sequence
            .lock()
            .map_err(|_| OutboxError::LockPoisoned)?;
        let sequence = *next;
        let following = sequence
            .checked_add(1)
            .ok_or(OutboxError::SequenceExhausted)?;
        let mut batch = WriteBatch::default();
        batch.put(pending_key(sequence), body);
        batch.put(NEXT_SEQUENCE_KEY, following.to_be_bytes());
        self.write_durable(batch)?;
        *next = following;
        self.inner.depth.fetch_add(1, Ordering::AcqRel);
        Ok(sequence)
    }

    /// Lease the oldest unleased reports. The lease is deliberately volatile:
    /// restart makes every unacked record eligible for idempotent replay.
    pub(crate) fn lease_batch(
        &self,
        max_count: usize,
        max_bytes: usize,
    ) -> Result<Vec<PendingUsageReport>, OutboxError> {
        let mut leased = self
            .inner
            .leased
            .lock()
            .map_err(|_| OutboxError::LockPoisoned)?;
        let mut reports = Vec::new();
        let mut bytes = 0usize;
        for entry in self
            .inner
            .db
            .iterator(IteratorMode::From(&[PENDING_PREFIX], Direction::Forward))
        {
            let (key, value) = entry?;
            let Some(sequence) = pending_sequence(&key)? else {
                break;
            };
            if leased.contains(&sequence) {
                continue;
            }
            if !reports.is_empty()
                && (reports.len() >= max_count.max(1)
                    || bytes.saturating_add(value.len()) > max_bytes.max(1))
            {
                break;
            }
            let report = serde_json::from_slice(&value)?;
            bytes = bytes.saturating_add(value.len());
            leased.insert(sequence);
            reports.push(PendingUsageReport { sequence, report });
            if reports.len() >= max_count.max(1) {
                break;
            }
        }
        Ok(reports)
    }

    /// Acknowledge Platform-recorded reports. Losing this commit can only
    /// cause a duplicate replay, which Platform fences by request_id.
    pub(crate) fn acknowledge(&self, sequences: &[u64]) -> Result<(), OutboxError> {
        if sequences.is_empty() {
            return Ok(());
        }
        let mut batch = WriteBatch::default();
        for sequence in sequences {
            batch.delete(pending_key(*sequence));
        }
        self.write_durable(batch)?;
        self.release(sequences)?;
        let _ = self
            .inner
            .depth
            .fetch_update(Ordering::AcqRel, Ordering::Acquire, |depth| {
                Some(depth.saturating_sub(sequences.len()))
            });
        Ok(())
    }

    /// Move permanently rejected records without dropping their diagnostic
    /// payload. The move and pending deletion share one durable write batch.
    pub(crate) fn dead_letter(
        &self,
        reports: &[PendingUsageReport],
        reason: &str,
    ) -> Result<(), OutboxError> {
        if reports.is_empty() {
            return Ok(());
        }
        #[derive(Serialize)]
        struct DeadLetter<'a> {
            reason: &'a str,
            report: &'a UsageReport,
        }
        let mut batch = WriteBatch::default();
        let mut sequences = Vec::with_capacity(reports.len());
        for pending in reports {
            batch.put(
                dead_letter_key(pending.sequence),
                serde_json::to_vec(&DeadLetter {
                    reason,
                    report: &pending.report,
                })?,
            );
            batch.delete(pending_key(pending.sequence));
            sequences.push(pending.sequence);
        }
        self.write_durable(batch)?;
        self.release(&sequences)?;
        let _ = self
            .inner
            .depth
            .fetch_update(Ordering::AcqRel, Ordering::Acquire, |depth| {
                Some(depth.saturating_sub(sequences.len()))
            });
        Ok(())
    }

    pub(crate) fn release(&self, sequences: &[u64]) -> Result<(), OutboxError> {
        let mut leased = self
            .inner
            .leased
            .lock()
            .map_err(|_| OutboxError::LockPoisoned)?;
        for sequence in sequences {
            leased.remove(sequence);
        }
        Ok(())
    }

    pub(crate) fn release_all(&self) -> Result<(), OutboxError> {
        self.inner
            .leased
            .lock()
            .map_err(|_| OutboxError::LockPoisoned)?
            .clear();
        Ok(())
    }

    fn write_durable(&self, batch: WriteBatch) -> Result<(), OutboxError> {
        let mut write_options = WriteOptions::default();
        write_options.set_sync(true);
        write_options.disable_wal(false);
        self.inner.db.write_opt(batch, &write_options)?;
        Ok(())
    }
}

fn pending_key(sequence: u64) -> [u8; 9] {
    sequence_key(PENDING_PREFIX, sequence)
}

fn dead_letter_key(sequence: u64) -> [u8; 9] {
    sequence_key(DEAD_LETTER_PREFIX, sequence)
}

fn sequence_key(prefix: u8, sequence: u64) -> [u8; 9] {
    let mut key = [0; 9];
    key[0] = prefix;
    key[1..].copy_from_slice(&sequence.to_be_bytes());
    key
}

fn pending_sequence(key: &[u8]) -> Result<Option<u64>, OutboxError> {
    if key.first() != Some(&PENDING_PREFIX) {
        return Ok(None);
    }
    if key.len() != 9 {
        return Err(OutboxError::CorruptMetadata);
    }
    Ok(Some(decode_u64(&key[1..])?))
}

fn decode_u64(raw: &[u8]) -> Result<u64, OutboxError> {
    raw.try_into()
        .map(u64::from_be_bytes)
        .map_err(|_| OutboxError::CorruptMetadata)
}

fn next_sequence_from_pending(db: &DB) -> Result<u64, OutboxError> {
    let mut next = 0u64;
    for entry in db.iterator(IteratorMode::From(&[PENDING_PREFIX], Direction::Forward)) {
        let (key, _) = entry?;
        let Some(sequence) = pending_sequence(&key)? else {
            break;
        };
        next = sequence
            .checked_add(1)
            .ok_or(OutboxError::SequenceExhausted)?;
    }
    Ok(next)
}

fn count_pending(db: &DB) -> Result<usize, OutboxError> {
    let mut count = 0usize;
    for entry in db.iterator(IteratorMode::From(&[PENDING_PREFIX], Direction::Forward)) {
        let (key, _) = entry?;
        if pending_sequence(&key)?.is_none() {
            break;
        }
        count = count.saturating_add(1);
    }
    Ok(count)
}

#[cfg(test)]
mod tests {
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
        assert!(outbox.inner.db.get(dead_letter_key(0)).unwrap().is_some());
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
}
