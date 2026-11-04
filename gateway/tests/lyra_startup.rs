//! Public startup contracts for the bundled Lyra library.
use std::{
    io::{Read, Write},
    net::{TcpListener, TcpStream},
    process::{Child, Command, Stdio},
    time::{Duration, Instant},
};

const STARTUP_TIMEOUT: Duration = Duration::from_secs(10);
const POLL_INTERVAL: Duration = Duration::from_millis(20);
const IO_TIMEOUT: Duration = Duration::from_secs(2);

fn command(mode: Option<&str>) -> Command {
    let mut command = Command::new(env!("CARGO_BIN_EXE_tclaw-gateway"));
    command.env_clear();
    if let Some(mode) = mode {
        command.env("AI_GATEWAY_MODE", mode);
    }
    command
}

#[test]
fn gateway_remains_default_and_engine_has_its_own_help() {
    let default = command(None).arg("--help").output().unwrap();
    let gateway = command(Some("gateway")).arg("--help").output().unwrap();
    assert!(default.status.success());
    assert!(gateway.status.success());
    assert_eq!(default.stdout, gateway.stdout);
    let engine = command(Some("engine")).arg("--help").output().unwrap();
    assert!(engine.status.success());
    let help = String::from_utf8(engine.stdout).unwrap();
    assert!(help.contains("--addr"));
    assert!(help.contains("--shutdown-timeout"));
}

#[test]
fn unsupported_roles_fail_before_initialization() {
    for mode in ["combined", "", "unknown"] {
        let output = command(Some(mode)).output().unwrap();
        assert!(!output.status.success());
        assert!(
            String::from_utf8(output.stderr)
                .unwrap()
                .contains("must be gateway or engine")
        );
        assert!(output.stdout.is_empty());
    }
}

struct Process(Child);
impl Drop for Process {
    fn drop(&mut self) {
        let _ = self.0.kill();
        let _ = self.0.wait();
    }
}

fn request(address: &str, path: &str) -> String {
    let mut stream = TcpStream::connect(address).unwrap();
    stream.set_read_timeout(Some(IO_TIMEOUT)).unwrap();
    stream.set_write_timeout(Some(IO_TIMEOUT)).unwrap();
    write!(
        stream,
        "GET {path} HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"
    )
    .unwrap();
    let mut response = String::new();
    stream.read_to_string(&mut response).unwrap();
    response
}

#[test]
fn engine_without_integration_is_live_but_not_ready() {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let address = listener.local_addr().unwrap().to_string();
    drop(listener);
    let mut process = Process(
        command(Some("engine"))
            .arg(format!("--addr={address}"))
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .unwrap(),
    );
    let deadline = Instant::now() + STARTUP_TIMEOUT;
    while TcpStream::connect(&address).is_err() {
        assert!(
            process.0.try_wait().unwrap().is_none(),
            "engine exited during startup"
        );
        assert!(Instant::now() < deadline, "engine startup timed out");
        std::thread::sleep(POLL_INTERVAL);
    }
    let health = request(&address, "/health");
    assert!(health.starts_with("HTTP/1.1 200"));
    assert!(health.contains("lyra-engine"));
    assert!(request(&address, "/ready").starts_with("HTTP/1.1 503"));
    assert!(request(&address, "/internal/v1/executions:run").starts_with("HTTP/1.1 404"));
}
