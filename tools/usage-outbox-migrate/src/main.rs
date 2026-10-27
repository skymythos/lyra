use std::{error::Error, fs, path::Path};

use redb::{
    Database, Durability, ReadOnlyDatabase, ReadableDatabase, ReadableTable, TableDefinition,
};
use rocksdb::{DB, IteratorMode, Options};

// One authoritative byte format is compiled into both the product and this
// standalone tool without pulling native migration dependencies into Gateway.
#[allow(dead_code)] // The reader shares writer-side key helpers as part of the format.
#[path = "../../../gateway/src/usage/outbox_schema.rs"]
mod schema;

#[allow(dead_code)] // The offline reader does not call wire-type writer helpers.
#[path = "../../../gateway/src/usage/report.rs"]
mod report;

#[path = "../../../gateway/src/usage/outbox/directory.rs"]
mod directory;

const RECORDS: TableDefinition<&[u8], &[u8]> = TableDefinition::new(schema::TABLE_NAME);
const TEMP_PREFIX: &str = ".usage-outbox-migrate-";
type Result<T> = std::result::Result<T, Box<dyn Error>>;

fn main() {
    let arguments = std::env::args_os().skip(1).collect::<Vec<_>>();
    if arguments.len() != 2 {
        eprintln!("Usage: usage-outbox-migrate <source-rocksdb-dir> <new-destination-dir>");
        std::process::exit(2);
    }
    match migrate(Path::new(&arguments[0]), Path::new(&arguments[1])) {
        Ok(count) => println!(
            "Verified {count} byte-identical records; source retained. Destination: {}",
            Path::new(&arguments[1]).join(schema::FILE_NAME).display()
        ),
        Err(error) => {
            eprintln!("Migration failed: {error}");
            std::process::exit(1);
        }
    }
}

/// Hold RocksDB's exclusive engine lock throughout copy and verification.
/// The source is never deleted and no application record is modified. Opening
/// the engine can recover its WAL; all source writers must remain stopped.
fn migrate(source: &Path, destination: &Path) -> Result<usize> {
    if !source.is_dir() || !source.join("CURRENT").is_file() {
        return Err("source must be an existing RocksDB outbox directory".into());
    }
    let mut options = Options::default();
    options.create_if_missing(false);
    let source = DB::open(&options, source)?;
    let _directory_lock = directory::prepare_and_lock(destination, schema::LOCK_FILE_NAME)?;
    let final_path = destination.join(schema::FILE_NAME);
    for entry in fs::read_dir(destination)? {
        let entry = entry?;
        let name = entry.file_name();
        let name = name.to_string_lossy();
        if (!name.starts_with(TEMP_PREFIX)
            && name != schema::LOCK_FILE_NAME
            && name != schema::FILE_NAME)
            || !entry.file_type()?.is_file()
        {
            return Err(
                "destination contains a final database or unrelated files; refusing to overwrite"
                    .into(),
            );
        }
    }
    if final_path.exists() {
        // A kill after publication has an uncertain outcome to the operator.
        // Equality permits an idempotent retry; a changed destination is never overwritten.
        let count = verify(&source, &final_path, None)?;
        cleanup_staging(destination)?;
        return Ok(count);
    }
    let temporary = tempfile::Builder::new()
        .prefix(TEMP_PREFIX)
        .tempfile_in(destination)?;
    // Persist the staging name before copying: even a host crash must leave
    // evidence of an unfinished migration for runtime fail-closed checks.
    fs::File::open(destination)?.sync_all()?;
    let db = Database::create(temporary.path())?;
    let mut write = db.begin_write()?;
    write.set_durability(Durability::Immediate)?;
    let mut scan = Scan::default();
    {
        let mut table = write.open_table(RECORDS)?;
        for entry in source.iterator(IteratorMode::Start) {
            let (key, value) = entry?;
            scan.observe(&key, &value)?;
            table.insert(key.as_ref(), value.as_ref())?;
        }
    }
    scan.finish()?;
    #[cfg(test)]
    tests::migration_barrier("before-commit");
    write.commit()?;
    #[cfg(test)]
    tests::migration_barrier("after-commit");
    drop(db);
    temporary.as_file().sync_all()?;
    // Validate the complete committed file before publishing, then verify the
    // published name again. Neither stage buffers the source database in RAM.
    verify(&source, temporary.path(), Some(scan.count))?;
    temporary.persist_noclobber(&final_path)?;
    #[cfg(test)]
    tests::migration_barrier("after-publish");
    fs::File::open(destination)?.sync_all()?;
    #[cfg(test)]
    tests::migration_barrier("after-directory-sync");
    verify(&source, &final_path, Some(scan.count))?;
    #[cfg(test)]
    tests::migration_barrier("after-verify");
    cleanup_staging(destination)?;
    Ok(scan.count)
}

#[derive(Default)]
struct Scan {
    count: usize,
    minimum_next: u64,
    saved_next: Option<u64>,
}

impl Scan {
    fn observe(&mut self, key: &[u8], value: &[u8]) -> Result<()> {
        if let Some(sequence) = schema::record_sequence(key)? {
            self.minimum_next = self
                .minimum_next
                .max(sequence.checked_add(1).ok_or("sequence exhausted")?);
            // Decode directly from bytes, exactly as Gateway does. A Value
            // roundtrip would silently accept duplicate JSON fields.
            if key[0] == schema::DEAD_LETTER_PREFIX {
                #[derive(serde::Deserialize)]
                struct DeadLetter {
                    #[serde(rename = "reason")]
                    _reason: String,
                    #[serde(rename = "report")]
                    _report: report::UsageReport,
                }
                let _: DeadLetter = serde_json::from_slice(value)?;
            } else {
                let _: report::UsageReport = serde_json::from_slice(value)?;
            }
        } else {
            self.saved_next = Some(schema::decode_u64(value)?);
        }
        self.count += 1;
        Ok(())
    }

    fn finish(&self) -> Result<()> {
        if self
            .saved_next
            .is_some_and(|saved| saved < self.minimum_next)
        {
            return Err("next-sequence metadata is behind persisted records".into());
        }
        Ok(())
    }
}

fn cleanup_staging(destination: &Path) -> Result<()> {
    for entry in fs::read_dir(destination)? {
        let entry = entry?;
        if entry.file_name().to_string_lossy().starts_with(TEMP_PREFIX) {
            fs::remove_file(entry.path())?;
        }
    }
    fs::File::open(destination)?.sync_all()?;
    Ok(())
}

fn verify(source: &DB, path: &Path, expected_count: Option<usize>) -> Result<usize> {
    let db = ReadOnlyDatabase::open(path)?;
    let read = db.begin_read()?;
    let table = read.open_table(RECORDS)?;
    let mut source_entries = source.iterator(IteratorMode::Start);
    let mut count = 0;
    let mut scan = Scan::default();
    for entry in table.iter()? {
        let (key, value) = entry?;
        let (source_key, source_value) = source_entries
            .next()
            .ok_or("destination contains extra records")??;
        if key.value() != source_key.as_ref() || value.value() != source_value.as_ref() {
            return Err("source/destination byte mismatch".into());
        }
        scan.observe(key.value(), value.value())?;
        count += 1;
    }
    if source_entries.next().transpose()?.is_some()
        || expected_count.is_some_and(|expected| count != expected)
    {
        return Err("source/destination record count mismatch".into());
    }
    scan.finish()?;
    Ok(count)
}

#[cfg(test)]
mod tests;
