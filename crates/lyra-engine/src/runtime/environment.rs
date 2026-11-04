use super::{RuntimeError, STARTUP_MODE_ENV};
use std::{collections::HashMap, path::Path};
use tokio_util::sync::CancellationToken;

/// Minimal export allowlist frozen by Go runtime.go; do not reuse Platform catalog credentials.
const EXPORTED_KEYS: [&str; 5] = [
    "LYRA_SESSION_REDIS_ADDR",
    "LYRA_SESSION_REDIS_PASSWORD",
    "LYRA_SESSION_REDIS_DB",
    "LYRA_SESSION_REDIS_TLS",
    "LYRA_EXECUTION_REPORT_TOKEN",
];

pub async fn export_runtime_env(
    stop: CancellationToken,
    gateway_binary: &Path,
) -> Result<HashMap<String, String>, RuntimeError> {
    let directory = tempfile::Builder::new()
        .prefix("lyra-runtime-env-")
        .tempdir()?;
    let path = directory.path().join("runtime.json");
    let mut command = export_command(gateway_binary, &path);
    let status = tokio::select! {
        result = command.status() => result?,
        () = stop.cancelled() => return Err(RuntimeError("runtime export cancelled".into())),
    };
    if !status.success() {
        return Err(RuntimeError("load runtime configuration failed".into()));
    }
    read_runtime_env(&path)
}

fn export_command(binary: &Path, path: &Path) -> tokio::process::Command {
    let mut command = tokio::process::Command::new(binary);
    command
        .env(STARTUP_MODE_ENV, "gateway")
        .arg("--export-runtime-env")
        .arg(path)
        .kill_on_drop(true);
    command
}

fn read_runtime_env(path: &Path) -> Result<HashMap<String, String>, RuntimeError> {
    use std::os::unix::fs::{OpenOptionsExt, PermissionsExt};
    // O_NOFOLLOW ensures checks and reads use the same regular file; credential contents never enter error logs.
    let mut options = std::fs::OpenOptions::new();
    options
        .read(true)
        .custom_flags(rustix::fs::OFlags::NOFOLLOW.bits() as i32);
    let mut file = options.open(path)?;
    let metadata = file.metadata()?;
    if !metadata.is_file() || metadata.permissions().mode() & 0o777 != 0o600 {
        return Err(RuntimeError(
            "runtime environment must be a regular mode0600 file".into(),
        ));
    }
    let values: HashMap<String, String> = serde_json::from_reader(&mut file)
        .map_err(|_| RuntimeError("invalid runtime environment JSON".into()))?;
    if values
        .keys()
        .any(|key| !EXPORTED_KEYS.contains(&key.as_str()))
    {
        return Err(RuntimeError("unexpected runtime environment key".into()));
    }
    Ok(values)
}

pub fn runtime_environments(
    base: HashMap<String, String>,
    exported: HashMap<String, String>,
) -> (HashMap<String, String>, HashMap<String, String>) {
    let mut gateway = base.clone();
    gateway.extend([
        (STARTUP_MODE_ENV.into(), "gateway".into()),
        ("INTERNAL_ADDR".into(), "127.0.0.1:8081".into()),
        (
            "LYRA_LOCAL_ENGINE_URL".into(),
            "http://127.0.0.1:8082".into(),
        ),
        ("LYRA_RUNTIME_ENABLED".into(), "true".into()),
    ]);
    let mut engine = base;
    for key in ["ADDR", "SHUTDOWN_TIMEOUT"] {
        engine.remove(key);
    }
    engine.insert(
        "GATEWAY_INTERNAL_URL".into(),
        "http://127.0.0.1:8081".into(),
    );
    engine.extend(exported);
    // Override the parent's combined role after merging exports so callers cannot accidentally restore the supervisor role.
    engine.insert(STARTUP_MODE_ENV.into(), "engine".into());
    (gateway, engine)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;

    #[test]
    fn credentials_require_private_regular_file_and_explicit_whitelist() {
        let directory = tempfile::tempdir().unwrap();
        let path = directory.path().join("export.json");
        std::fs::write(&path, r#"{"LYRA_EXECUTION_REPORT_TOKEN":"report"}"#).unwrap();
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o644)).unwrap();
        assert!(read_runtime_env(&path).is_err());
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o600)).unwrap();
        assert_eq!(
            read_runtime_env(&path).unwrap()["LYRA_EXECUTION_REPORT_TOKEN"],
            "report"
        );
        std::fs::write(&path, r#"{"LYRA_PLATFORM_TOKEN":"wrong-role"}"#).unwrap();
        assert!(read_runtime_env(&path).is_err());
        let link = directory.path().join("link.json");
        std::os::unix::fs::symlink(&path, &link).unwrap();
        assert!(read_runtime_env(&link).is_err());
    }

    #[test]
    fn engine_does_not_inherit_gateway_listener_or_shutdown() {
        let base = [
            ("ADDR".into(), ":8888".into()),
            ("SHUTDOWN_TIMEOUT".into(), "600s".into()),
            ("UNRELATED".into(), "keep".into()),
            (STARTUP_MODE_ENV.into(), "combined".into()),
        ]
        .into();
        let exported = [("LYRA_EXECUTION_REPORT_TOKEN".into(), "report".into())].into();
        let (gateway, engine) = runtime_environments(base, exported);
        assert_eq!(gateway["ADDR"], ":8888");
        assert_eq!(gateway["INTERNAL_ADDR"], "127.0.0.1:8081");
        assert!(!engine.contains_key("ADDR"));
        assert!(!engine.contains_key("SHUTDOWN_TIMEOUT"));
        assert_eq!(engine["LYRA_EXECUTION_REPORT_TOKEN"], "report");
        assert_eq!(engine["UNRELATED"], "keep");
        assert_eq!(gateway[STARTUP_MODE_ENV], "gateway");
        assert_eq!(engine[STARTUP_MODE_ENV], "engine");
    }
    #[test]
    fn configuration_export_explicitly_selects_gateway_role() {
        let command = export_command(
            Path::new("/current/tclaw-gateway"),
            Path::new("/private/runtime.json"),
        );
        let mode = command
            .as_std()
            .get_envs()
            .find(|(key, _)| *key == STARTUP_MODE_ENV)
            .and_then(|(_, value)| value);
        assert_eq!(mode, Some(std::ffi::OsStr::new("gateway")));
        let args = command
            .as_std()
            .get_args()
            .map(|arg| arg.to_string_lossy().into_owned())
            .collect::<Vec<_>>();
        assert_eq!(args, ["--export-runtime-env", "/private/runtime.json"]);
    }
}
