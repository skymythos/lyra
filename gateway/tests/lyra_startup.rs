use std::{
    fs,
    net::TcpListener,
    path::{Path, PathBuf},
    process::{Command, Output},
};
use tempfile::TempDir;

const BASE: &str = r#"version: 1
redis:
  addr: "127.0.0.1:6379"
control_plane:
  base_url: "http://127.0.0.1:18889"
"#;

const GATEWAY: &str = r#"  callback_token_file: callback
"#;

const ENGINE: &str = r#"engine:
  catalog_token_file: catalog
  report_token_file: callback
  report_dir: reports
"#;

const REMOTE_GATEWAY: &str = r#"remote:
  engine_url: http://127.0.0.1:8082
  callback_listen: "127.0.0.1:8081"
  engine_token_file: engine-token
  gateway_token_file: gateway-token
"#;

const REMOTE_ENGINE: &str = r#"remote:
  gateway_url: http://127.0.0.1:8081
  engine_token_file: engine-token
  gateway_token_file: gateway-token
"#;

const ORCHESTRATING_GATEWAY: &str = r#"gateway:
  delegation_key_file: delegation
"#;

fn command() -> Command {
    let mut command = Command::new(env!("CARGO_BIN_EXE_tclaw-gateway"));
    command.env_clear();
    if let Some(profile) = std::env::var_os("LLVM_PROFILE_FILE") {
        command.env("LLVM_PROFILE_FILE", profile);
    }
    command
}

fn poisoned_command() -> Command {
    let mut command = command();
    command.envs([
        ("AI_GATEWAY_MODE", "combined"),
        ("ADDR", "invalid"),
        ("REDIS_ADDR", "invalid"),
        ("LYRA_ENGINE_URL", "invalid"),
        ("GATEWAY_RUNTIME_SECRET_ID", "invalid"),
        ("PLATFORM_USAGE_REPORT_URL", "invalid"),
        ("PLATFORM_GATEWAY_TOKEN", "invalid"),
        ("RUST_LOG", "off"),
        (
            "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
            "http://127.0.0.1:23119",
        ),
    ]);
    command
}

struct Fixture(TempDir);
impl Fixture {
    fn new() -> Self {
        let fixture = Self(tempfile::tempdir().unwrap());
        for key in ["callback", "catalog", "engine-token", "gateway-token"] {
            fixture.secret(key, "startup-fixture-secret\n");
        }
        fixture.secret("delegation", "abcdefghijklmnopqrstuvwxyz0123456789\n");
        fixture
    }

    fn secret(&self, name: &str, contents: &str) {
        let path = self.0.path().join(name);
        fs::write(&path, contents).unwrap();
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
        }
    }

    fn config(&self, yaml: &str) -> PathBuf {
        let path = self.0.path().join("gateway.yaml");
        fs::write(&path, yaml).unwrap();
        path
    }
}

fn check(command: &mut Command, path: &Path) -> Output {
    command
        .arg("--check-config")
        .arg("--config")
        .arg(path)
        .output()
        .unwrap()
}

fn assert_invalid(fixture: &Fixture, yaml: &str, diagnostic: &str) {
    let output = check(&mut poisoned_command(), &fixture.config(yaml));
    assert!(!output.status.success(), "unexpected success for {yaml}");
    assert!(output.stdout.is_empty());
    let stderr = String::from_utf8(output.stderr).unwrap();
    assert!(stderr.contains(diagnostic), "{stderr}");
    assert!(!stderr.contains("startup-fixture-secret"), "{stderr}");
}

#[test]
fn file_roles_and_legacy_aliases_accept_relative_secret_files_without_environment() {
    let fixture = Fixture::new();
    for yaml in [
        format!("{BASE}{GATEWAY}"),
        format!(
            "{BASE}{GATEWAY}gateway: {{listen: '127.0.0.1:0'}}\nobservability: {{metrics_listen: '[::1]:0'}}\n"
        ),
        format!("{BASE}{GATEWAY}mode: gateway\n{ORCHESTRATING_GATEWAY}"),
        format!("{BASE}{GATEWAY}mode: ai-gateway\n{ORCHESTRATING_GATEWAY}{REMOTE_GATEWAY}"),
        format!(
            "{BASE}mode: engine\n{ENGINE}  listen: \"127.0.0.1:8082\"\n  shutdown_timeout: .5s\n  content_capture_ttl_seconds: 86400\n  composition_tool_candidate_max_output_tokens: 512\n{REMOTE_ENGINE}"
        ),
        format!("{BASE}mode: lyra-engine\n{ENGINE}  listen: \"127.0.0.1:8082\"\n{REMOTE_ENGINE}"),
        format!(
            "{BASE}{GATEWAY}mode: all\n{ORCHESTRATING_GATEWAY}{ENGINE}  composition_tool_candidate_max_output_tokens: 0\n"
        ),
    ] {
        let path = fixture.config(&yaml);
        for mut command in [command(), poisoned_command()] {
            let output = check(command.current_dir("/"), &path);
            assert!(
                output.status.success(),
                "{yaml}\n{}",
                String::from_utf8_lossy(&output.stderr)
            );
            assert!(output.stdout.is_empty());
            assert!(output.stderr.is_empty());
        }
    }
    assert!(!fixture.0.path().join("reports").exists());
}

#[test]
fn rejects_wrong_roles_unknown_fields_duplicate_keys_and_invalid_values() {
    let fixture = Fixture::new();
    assert_invalid(
        &fixture,
        &format!(
            "{}{GATEWAY}",
            BASE.replace("127.0.0.1:6379", "rediss://127.0.0.1:6379")
        ),
        "set tls explicitly",
    );
    for (suffix, diagnostic) in [
        ("mode: combined\n", "mode: unknown value"),
        ("mode: null\n", "mode: empty"),
        ("mode: '  '\n", "mode: empty"),
        ("gateway: {listen: '0.0.0.0:0'}\n", "gateway.listen"),
        ("gateway: {listen: ':0'}\n", "gateway.listen"),
        (
            "observability: {metrics_listen: '[::]:0'}\n",
            "observability.metrics_listen",
        ),
        ("gateway: {listen: '127.0.0.1:80000'}\n", "gateway.listen"),
        (
            "gateway: {stream_idle_timeout: '0s'}\n",
            "gateway.stream_idle_timeout",
        ),
        (
            "gateway: {listen: '127.0.0.1:8080', listen: '127.0.0.1:8081'}\n",
            "duplicate",
        ),
        ("version: 1\n", "duplicate"),
        ("gateway: {mystery: true}\n", "unknown field"),
        (
            "gateway: {instance_prefix: '${POD_NAME}'}\n",
            "environment placeholders",
        ),
        (
            "observability: {otlp: {traces_endpoint: 'https://startup-fixture-secret@example.invalid'}}\n",
            "observability.otlp.traces_endpoint",
        ),
        ("---\nversion: 1\n", "invalid YAML"),
    ] {
        assert_invalid(&fixture, &format!("{BASE}{GATEWAY}{suffix}"), diagnostic);
    }
    assert_invalid(
        &fixture,
        &format!("{}{GATEWAY}", BASE.replace("version: 1", "version: 2")),
        "version: unsupported",
    );
    assert_invalid(
        &fixture,
        &format!("{BASE}{GATEWAY}mode: all\n{ORCHESTRATING_GATEWAY}{ENGINE}{REMOTE_GATEWAY}"),
        "remote: not allowed",
    );
    assert_invalid(
        &fixture,
        &format!(
            "{BASE}{GATEWAY}mode: all\n{ORCHESTRATING_GATEWAY}{ENGINE}  listen: \"127.0.0.1:8082\"\n"
        ),
        "engine.listen: not allowed",
    );
    assert_invalid(
        &fixture,
        &format!(
            "{BASE}{GATEWAY}mode: all\n{ORCHESTRATING_GATEWAY}{ENGINE}  composition_tool_candidate_max_output_tokens: -1\n"
        ),
        "composition_tool_candidate_max_output_tokens",
    );
    for bad in ["-1", "86401", "1.5", "true"] {
        assert_invalid(
            &fixture,
            &format!(
                "{BASE}{GATEWAY}mode: all\n{ORCHESTRATING_GATEWAY}{ENGINE}  content_capture_ttl_seconds: {bad}\n"
            ),
            "content_capture_ttl_seconds",
        );
    }
    assert_invalid(
        &fixture,
        &format!("{BASE}mode: lyra-engine\n{ENGINE}  listen: '127.0.0.1:0'\n{REMOTE_ENGINE}"),
        "engine.listen",
    );
    assert_invalid(
        &fixture,
        &format!(
            "{BASE}{GATEWAY}mode: ai-gateway\n{ORCHESTRATING_GATEWAY}{}",
            REMOTE_GATEWAY.replace("127.0.0.1:8081", "127.0.0.1:0")
        ),
        "remote.callback_listen",
    );
    assert_invalid(
        &fixture,
        &format!(
            "{BASE}{GATEWAY}mode: ai-gateway\n{ORCHESTRATING_GATEWAY}{}",
            REMOTE_GATEWAY.replace("  gateway_token_file: gateway-token\n", "")
        ),
        "missing required field",
    );
}

#[test]
fn rejects_missing_config_and_bad_secrets_without_env_fallback() {
    let fixture = Fixture::new();
    let missing = fixture.0.path().join("missing.yaml");
    let output = check(&mut poisoned_command(), &missing);
    assert!(!output.status.success());
    assert!(String::from_utf8_lossy(&output.stderr).contains("cannot read YAML file"));
    fixture.secret("callback", "   \n");
    assert_invalid(
        &fixture,
        &format!("{BASE}{GATEWAY}"),
        "control_plane.callback_token_file",
    );
    fs::remove_file(fixture.0.path().join("callback")).unwrap();
    assert_invalid(
        &fixture,
        &format!("{BASE}{GATEWAY}"),
        "control_plane.callback_token_file",
    );
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fixture.secret("callback", "startup-fixture-secret");
        fs::set_permissions(
            fixture.0.path().join("callback"),
            fs::Permissions::from_mode(0o644),
        )
        .unwrap();
        assert_invalid(&fixture, &format!("{BASE}{GATEWAY}"), "permissions");
    }
}

#[test]
fn check_does_not_bind_listen_address_or_initialize_external_dependencies() {
    let fixture = Fixture::new();
    let occupied = TcpListener::bind("127.0.0.1:0").unwrap();
    let address = occupied.local_addr().unwrap();
    let path = fixture.config(&format!(
        "{BASE}{GATEWAY}mode: all\n{ORCHESTRATING_GATEWAY}  listen: \"{address}\"\n{ENGINE}"
    ));
    assert!(check(&mut poisoned_command(), &path).status.success());
    assert!(!fixture.0.path().join("reports").exists());
    let output = command().arg("--addr=127.0.0.1:1").output().unwrap();
    assert!(!output.status.success());
    let help = command().arg("--help").output().unwrap();
    assert!(help.status.success());
    let help = String::from_utf8(help.stdout).unwrap();
    assert!(help.contains("--config"));
    assert!(help.contains("--check-config"));
}
