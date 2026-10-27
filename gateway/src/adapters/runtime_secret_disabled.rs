use crate::config::Config;

#[derive(Debug, thiserror::Error)]
#[error("runtime secrets require a build with the aws-runtime-secret feature")]
pub(crate) struct RuntimeSecretError;

/// Reject a configured secret source rather than silently using other credentials.
/// An absent or blank source needs no AWS integration and leaves config unchanged.
pub(crate) async fn apply(config: &mut Config) -> Result<(), RuntimeSecretError> {
    if config
        .runtime_secret_id
        .as_deref()
        .is_some_and(|id| !id.trim().is_empty())
    {
        return Err(RuntimeSecretError);
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use clap::Parser;

    #[tokio::test]
    async fn configured_secret_requires_explicit_build_support() {
        let mut config = Config::try_parse_from(["gateway"]).unwrap();
        config.runtime_secret_id = Some("example/runtime".into());
        assert!(apply(&mut config).await.is_err());
        assert_eq!(config.runtime_secret_id.as_deref(), Some("example/runtime"));
    }

    #[tokio::test]
    async fn absent_and_blank_secret_sources_leave_config_unchanged() {
        for id in [None, Some("  ".into())] {
            let mut config = Config::try_parse_from(["gateway"]).unwrap();
            config.runtime_secret_id = id.clone();
            config.redis_addr = Some("127.0.0.1:6379".into());
            apply(&mut config).await.unwrap();
            assert_eq!(config.runtime_secret_id, id);
            assert_eq!(config.redis_addr.as_deref(), Some("127.0.0.1:6379"));
        }
    }
}
