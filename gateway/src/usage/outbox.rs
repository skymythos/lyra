use std::{
    collections::HashSet,
    fs,
    path::PathBuf,
    sync::{
        Arc, Mutex,
        atomic::{AtomicUsize, Ordering},
    },
};

use redb::{Database, Durability, ReadableDatabase, ReadableTable, TableDefinition};
use serde::Serialize;
use thiserror::Error;

use super::UsageReport;

mod directory;

#[path = "outbox_schema.rs"]
mod schema;
use schema::{DEAD_LETTER_PREFIX, NEXT_SEQUENCE_KEY, PENDING_PREFIX, sequence_key};

const RECORDS: TableDefinition<&[u8], &[u8]> = TableDefinition::new(schema::TABLE_NAME);

#[derive(Clone, Debug, PartialEq)]
pub(crate) struct PendingUsageReport {
    pub(crate) sequence: u64,
    pub(crate) report: UsageReport,
}

#[derive(Debug, Error)]
pub(crate) enum OutboxError {
    #[error("usage outbox I/O failed: {0}")]
    Io(#[from] std::io::Error),
    #[error("usage outbox redb operation failed: {0}")]
    Redb(#[from] redb::Error),
    #[error("usage outbox report serialization failed: {0}")]
    Json(#[from] serde_json::Error),
    #[error("usage outbox metadata is corrupt")]
    CorruptMetadata,
    #[error("usage outbox sequence is exhausted")]
    SequenceExhausted,
    #[error("usage outbox lock is poisoned")]
    LockPoisoned,
    #[error(
        "legacy RocksDB usage outbox detected; stop all writers and run tools/usage-outbox-migrate into a new directory"
    )]
    MigrationRequired,
    #[error("usage outbox directory contains unknown or unfinished migration files")]
    UnknownDirectory,
}

macro_rules! redb_errors {
    ($($error:ty),+ $(,)?) => {$ (
        impl From<$error> for OutboxError {
            fn from(error: $error) -> Self { Self::Redb(error.into()) }
        }
    )+};
}
redb_errors!(
    redb::DatabaseError,
    redb::TransactionError,
    redb::TableError,
    redb::StorageError,
    redb::CommitError,
    redb::SetDurabilityError
);

struct State {
    next_sequence: u64,
    leased: HashSet<u64>,
}

struct Inner {
    db: Database,
    state: Mutex<State>,
    depth: AtomicUsize,
    _directory_lock: Option<fs::File>,
}

/// Crash-durable usage facts ordered by a monotonically increasing sequence.
/// Immediate redb commits are the response finalizer's durability barrier.
/// Leases remain volatile: process death replays every unacknowledged fact.
#[derive(Clone)]
pub(crate) struct DurableUsageOutbox {
    inner: Arc<Inner>,
}

impl DurableUsageOutbox {
    pub(crate) fn open(directory: impl Into<PathBuf>) -> Result<Self, OutboxError> {
        let directory = directory.into();
        let directory_lock = directory::prepare_and_lock(&directory, schema::LOCK_FILE_NAME)?;
        let mut has_database = false;
        let mut has_legacy = false;
        let mut has_unknown = false;
        for entry in fs::read_dir(&directory)? {
            let entry = entry?;
            let name = entry.file_name();
            let name = name.to_string_lossy();
            if name == schema::LOCK_FILE_NAME && entry.file_type()?.is_file() {
                continue;
            }
            if name == "CURRENT" || name.starts_with("MANIFEST-") || name.ends_with(".sst") {
                has_legacy = true;
            }
            if name != schema::FILE_NAME || !entry.file_type()?.is_file() {
                has_unknown = true;
            } else {
                has_database = true;
            }
        }
        if has_legacy {
            return Err(OutboxError::MigrationRequired);
        }
        if has_unknown {
            return Err(OutboxError::UnknownDirectory);
        }
        // Open existing files without create: a truncated/unfinished file must fail closed.
        let path = directory.join(schema::FILE_NAME);
        let db = if has_database {
            Database::open(&path)?
        } else {
            Database::create(&path)?
        };
        if has_database {
            // An unrelated valid redb file is not an initialized usage outbox.
            db.begin_read()?.open_table(RECORDS)?;
        }
        let outbox = Self::from_database(db, Some(directory_lock))?;
        // Ensure the newly created directory entry survives a host crash as well.
        fs::File::open(&directory)?.sync_all()?;
        Ok(outbox)
    }

    fn from_database(db: Database, directory_lock: Option<fs::File>) -> Result<Self, OutboxError> {
        let mut write = db.begin_write()?;
        write.set_durability(Durability::Immediate)?;
        let mut depth = 0usize;
        let mut minimum_next = 0;
        let next_sequence;
        {
            let mut table = write.open_table(RECORDS)?;
            for entry in table.iter()? {
                let (key, _) = entry?;
                if let Some(sequence) = schema::record_sequence(key.value())
                    .map_err(|_| OutboxError::CorruptMetadata)?
                {
                    minimum_next = minimum_next.max(
                        sequence
                            .checked_add(1)
                            .ok_or(OutboxError::SequenceExhausted)?,
                    );
                    if key.value()[0] == PENDING_PREFIX {
                        depth += 1;
                    }
                }
            }
            let saved = table
                .get(NEXT_SEQUENCE_KEY)?
                .map(|raw| {
                    schema::decode_u64(raw.value()).map_err(|_| OutboxError::CorruptMetadata)
                })
                .transpose()?;
            next_sequence = saved.unwrap_or(minimum_next);
            if next_sequence < minimum_next {
                return Err(OutboxError::CorruptMetadata);
            }
            if saved.is_none() {
                table.insert(NEXT_SEQUENCE_KEY, next_sequence.to_be_bytes().as_slice())?;
            }
        }
        write.commit()?;
        Ok(Self {
            inner: Arc::new(Inner {
                db,
                state: Mutex::new(State {
                    next_sequence,
                    leased: HashSet::new(),
                }),
                depth: AtomicUsize::new(depth),
                _directory_lock: directory_lock,
            }),
        })
    }

    #[must_use]
    pub(crate) fn depth(&self) -> usize {
        self.inner.depth.load(Ordering::Acquire)
    }

    /// Report 0 becomes pending 0 plus next=1 in one Immediate commit.
    /// Validation or storage errors leave the in-memory sequence and depth unchanged.
    pub(crate) fn append(&self, report: &UsageReport) -> Result<u64, OutboxError> {
        self.append_serialized(&serde_json::to_vec(report)?)
    }

    pub(crate) fn append_serialized(&self, body: &[u8]) -> Result<u64, OutboxError> {
        let _: UsageReport = serde_json::from_slice(body)?;
        let mut state = self
            .inner
            .state
            .lock()
            .map_err(|_| OutboxError::LockPoisoned)?;
        let sequence = state.next_sequence;
        let following = sequence
            .checked_add(1)
            .ok_or(OutboxError::SequenceExhausted)?;
        let mut write = self.inner.db.begin_write()?;
        write.set_durability(Durability::Immediate)?;
        {
            let mut table = write.open_table(RECORDS)?;
            table.insert(pending_key(sequence).as_slice(), body)?;
            table.insert(NEXT_SEQUENCE_KEY, following.to_be_bytes().as_slice())?;
        }
        commit(write, "append")?;
        state.next_sequence = following;
        self.inner.depth.fetch_add(1, Ordering::AcqRel);
        Ok(sequence)
    }

    /// Lease the oldest available facts, allowing one oversized report for progress.
    /// Decode the entire selected batch before changing leases: a corrupt later
    /// report must not strand the valid prefix in memory.
    pub(crate) fn lease_batch(
        &self,
        max_count: usize,
        max_bytes: usize,
    ) -> Result<Vec<PendingUsageReport>, OutboxError> {
        let mut state = self
            .inner
            .state
            .lock()
            .map_err(|_| OutboxError::LockPoisoned)?;
        let read = self.inner.db.begin_read()?;
        let table = read.open_table(RECORDS)?;
        let mut reports = Vec::new();
        let mut bytes = 0usize;
        for entry in table.range([PENDING_PREFIX].as_slice()..)? {
            let (key, value) = entry?;
            if key.value().first() != Some(&PENDING_PREFIX) {
                break;
            }
            let sequence = schema::record_sequence(key.value())
                .map_err(|_| OutboxError::CorruptMetadata)?
                .ok_or(OutboxError::CorruptMetadata)?;
            if state.leased.contains(&sequence) {
                continue;
            }
            if !reports.is_empty()
                && (reports.len() >= max_count.max(1)
                    || bytes.saturating_add(value.value().len()) > max_bytes.max(1))
            {
                break;
            }
            let report = serde_json::from_slice(value.value())?;
            bytes = bytes.saturating_add(value.value().len());
            reports.push(PendingUsageReport { sequence, report });
            if reports.len() >= max_count.max(1) {
                break;
            }
        }
        state
            .leased
            .extend(reports.iter().map(|pending| pending.sequence));
        Ok(reports)
    }

    /// Duplicate/unknown acknowledgements delete zero facts and do not change depth.
    pub(crate) fn acknowledge(&self, sequences: &[u64]) -> Result<(), OutboxError> {
        self.remove_pending(sequences, None)
    }

    /// Commit the diagnostic and pending deletion atomically. Repeating a move
    /// cannot create a dead letter for a report that is no longer pending.
    pub(crate) fn dead_letter(
        &self,
        reports: &[PendingUsageReport],
        reason: &str,
    ) -> Result<(), OutboxError> {
        self.remove_pending(
            &reports
                .iter()
                .map(|pending| pending.sequence)
                .collect::<Vec<_>>(),
            Some(reason),
        )
    }

    fn remove_pending(&self, sequences: &[u64], reason: Option<&str>) -> Result<(), OutboxError> {
        if sequences.is_empty() {
            return Ok(());
        }
        let mut state = self
            .inner
            .state
            .lock()
            .map_err(|_| OutboxError::LockPoisoned)?;
        let mut write = self.inner.db.begin_write()?;
        write.set_durability(Durability::Immediate)?;
        let mut removed = 0;
        {
            let mut table = write.open_table(RECORDS)?;
            for sequence in sequences {
                let payload = table
                    .remove(pending_key(*sequence).as_slice())?
                    .map(|value| value.value().to_vec());
                if let Some(payload) = payload {
                    if let Some(reason) = reason {
                        #[derive(Serialize)]
                        struct DeadLetter<'a> {
                            reason: &'a str,
                            report: UsageReport,
                        }
                        let diagnostic = serde_json::to_vec(&DeadLetter {
                            reason,
                            report: serde_json::from_slice(&payload)?,
                        })?;
                        table
                            .insert(dead_letter_key(*sequence).as_slice(), diagnostic.as_slice())?;
                    }
                    removed += 1;
                }
            }
        }
        commit(
            write,
            if reason.is_some() {
                "dead-letter"
            } else {
                "ack"
            },
        )?;
        for sequence in sequences {
            state.leased.remove(sequence);
        }
        self.inner.depth.fetch_sub(removed, Ordering::AcqRel);
        Ok(())
    }

    pub(crate) fn release(&self, sequences: &[u64]) -> Result<(), OutboxError> {
        let mut state = self
            .inner
            .state
            .lock()
            .map_err(|_| OutboxError::LockPoisoned)?;
        for sequence in sequences {
            state.leased.remove(sequence);
        }
        Ok(())
    }

    pub(crate) fn release_all(&self) -> Result<(), OutboxError> {
        self.inner
            .state
            .lock()
            .map_err(|_| OutboxError::LockPoisoned)?
            .leased
            .clear();
        Ok(())
    }
}

fn pending_key(sequence: u64) -> [u8; 9] {
    sequence_key(PENDING_PREFIX, sequence)
}
fn dead_letter_key(sequence: u64) -> [u8; 9] {
    sequence_key(DEAD_LETTER_PREFIX, sequence)
}

fn commit(write: redb::WriteTransaction, _operation: &str) -> Result<(), OutboxError> {
    #[cfg(test)]
    tests::commit_barrier(_operation, "before");
    write.commit()?;
    #[cfg(test)]
    tests::commit_barrier(_operation, "after");
    Ok(())
}

#[cfg(test)]
mod tests;
