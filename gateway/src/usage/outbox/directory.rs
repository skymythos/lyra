//! Directory durability and a stable lock shared by runtime and offline migration.

use std::{fs, io, path::Path};

/// Sync every ancestor entry, including existing ones: a concurrent creator
/// may have returned from mkdir without syncing its parent yet. Starting from
/// the root prevents that race from losing an accepted outbox after a host crash.
fn create_durable(directory: &Path) -> io::Result<()> {
    let Some(parent) = directory.parent() else {
        return if directory.is_dir() {
            Ok(())
        } else {
            Err(io::Error::other("outbox filesystem root does not exist"))
        };
    };
    create_durable(parent)?;
    match fs::create_dir(directory) {
        Ok(()) => {}
        Err(error) if error.kind() == io::ErrorKind::AlreadyExists && directory.is_dir() => {}
        Err(error) => return Err(error),
    }
    fs::File::open(parent)?.sync_all()
}

/// Keep this file open until all database access ends. The permanent lock file
/// is never unlinked, which avoids concurrent processes locking different inodes.
pub fn prepare_and_lock(directory: &Path, lock_name: &str) -> io::Result<fs::File> {
    let directory = if directory.is_absolute() {
        directory.to_path_buf()
    } else {
        std::env::current_dir()?.join(directory)
    };
    create_durable(&directory)?;
    let lock = fs::OpenOptions::new()
        .create(true)
        .truncate(false)
        .read(true)
        .write(true)
        .open(directory.join(lock_name))?;
    lock.try_lock().map_err(io::Error::other)?;
    fs::File::open(&directory)?.sync_all()?;
    Ok(lock)
}
