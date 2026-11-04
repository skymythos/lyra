//! RFC 4122 UUID v4 matching the fixed Go baseline; random source failures are returned explicitly.
use crate::engine::EngineError;
use aws_lc_rs::rand::{SecureRandom, SystemRandom};

/// RFC 4122's 128-bit identifier length.
const UUID_BYTES: usize = 16;

pub fn new() -> Result<String, EngineError> {
    let mut bytes = [0; UUID_BYTES];
    SystemRandom::new()
        .fill(&mut bytes)
        .map_err(|_| EngineError::Internal("read random bytes failed".into()))?;
    bytes[6] = bytes[6] & 0x0f | 0x40;
    bytes[8] = bytes[8] & 0x3f | 0x80;
    Ok(uuid::Uuid::from_bytes(bytes).to_string())
}

#[cfg(test)]
mod tests {
    #[test]
    fn execution_identity_remains_rfc4122_v4() {
        let value = uuid::Uuid::parse_str(&super::new().unwrap()).unwrap();
        assert_eq!(value.get_version_num(), 4);
        assert_eq!(value.get_variant(), uuid::Variant::RFC4122);
    }
}
