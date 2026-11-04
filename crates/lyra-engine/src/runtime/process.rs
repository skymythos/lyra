use std::{
    collections::HashMap,
    path::Path,
    sync::atomic::{AtomicBool, Ordering},
};

use super::RuntimeError;

/// Process port for supervision; poll_exit confirms OS wait, which an HTTP failure cannot prove.
pub trait Process: Send {
    fn poll_exit(&mut self) -> Result<Option<bool>, RuntimeError>;
    fn terminate(&mut self) -> Result<(), RuntimeError>;
    fn kill(&mut self) -> Result<(), RuntimeError>;
}

pub struct NativeProcess(tokio::process::Child);

impl NativeProcess {
    pub fn start(
        binary: &Path,
        args: &[&str],
        env: &HashMap<String, String>,
    ) -> Result<Self, RuntimeError> {
        let child = tokio::process::Command::new(binary)
            .args(args)
            .env_clear()
            .envs(env)
            .stdin(std::process::Stdio::null())
            .stdout(std::process::Stdio::inherit())
            .stderr(std::process::Stdio::inherit())
            .spawn()?;
        Ok(Self(child))
    }
}

impl Process for NativeProcess {
    fn poll_exit(&mut self) -> Result<Option<bool>, RuntimeError> {
        self.0
            .try_wait()
            .map(|status| status.map(|s| s.success()))
            .map_err(Into::into)
    }

    fn terminate(&mut self) -> Result<(), RuntimeError> {
        let raw = self
            .0
            .id()
            .ok_or_else(|| RuntimeError("child already exited".into()))?;
        let pid = rustix::process::Pid::from_raw(raw as i32)
            .ok_or_else(|| RuntimeError("invalid child PID".into()))?;
        rustix::process::kill_process(pid, rustix::process::Signal::TERM)
            .map_err(|error| RuntimeError(error.to_string()))
    }

    fn kill(&mut self) -> Result<(), RuntimeError> {
        self.0.start_kill().map_err(Into::into)
    }
}

pub struct Child {
    pub(super) name: &'static str,
    process: Box<dyn Process>,
    ended: Option<bool>,
    expected: AtomicBool,
    pub(super) unexpected: bool,
}

impl Child {
    pub fn new(name: &'static str, process: Box<dyn Process>) -> Self {
        Self {
            name,
            process,
            ended: None,
            expected: AtomicBool::new(false),
            unexpected: false,
        }
    }

    pub(super) fn alive(&mut self) -> Result<bool, RuntimeError> {
        if self.ended.is_none()
            && let Some(success) = self.process.poll_exit()?
        {
            self.ended = Some(success);
            self.unexpected = !self.expected.load(Ordering::Acquire);
        }
        Ok(self.ended.is_none())
    }

    pub(super) fn terminate(&mut self) -> Result<(), RuntimeError> {
        if !self.alive()? {
            return Err(RuntimeError(format!(
                "{} exited before termination",
                self.name
            )));
        }
        self.expected.store(true, Ordering::Release);
        self.process.terminate()
    }

    pub(super) fn kill(&mut self) -> Result<(), RuntimeError> {
        if self.alive()? {
            self.process.kill()?;
        }
        Ok(())
    }

    pub(super) fn failed(&self) -> bool {
        self.ended == Some(false)
    }
}
