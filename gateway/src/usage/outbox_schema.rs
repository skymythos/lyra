//! Stable byte-level format shared with the isolated offline migration tool.
//! Keep this module independent of Gateway types so migration cannot change keys.

pub const LOCK_FILE_NAME: &str = ".usage-outbox.lock";
pub const FILE_NAME: &str = "outbox.redb";
pub const TABLE_NAME: &str = "usage-outbox-v1";
pub const PENDING_PREFIX: u8 = b'p';
pub const DEAD_LETTER_PREFIX: u8 = b'd';
pub const NEXT_SEQUENCE_KEY: &[u8] = b"m/next-sequence";

pub fn sequence_key(prefix: u8, sequence: u64) -> [u8; 9] {
    let mut key = [0; 9];
    key[0] = prefix;
    key[1..].copy_from_slice(&sequence.to_be_bytes());
    key
}

pub fn decode_u64(raw: &[u8]) -> Result<u64, &'static str> {
    raw.try_into()
        .map(u64::from_be_bytes)
        .map_err(|_| "invalid sequence encoding")
}

/// Accept only the three record kinds of the existing outbox format.
/// A metadata key returns None; a pending/dead-letter key returns its sequence.
pub fn record_sequence(key: &[u8]) -> Result<Option<u64>, &'static str> {
    if key == NEXT_SEQUENCE_KEY {
        return Ok(None);
    }
    if key.len() != 9 || !matches!(key[0], PENDING_PREFIX | DEAD_LETTER_PREFIX) {
        return Err("unknown or malformed outbox key");
    }
    decode_u64(&key[1..]).map(Some)
}
