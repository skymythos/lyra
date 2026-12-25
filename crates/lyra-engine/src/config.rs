use std::{path::PathBuf, time::Duration};

pub const DEFAULT_COMPOSITION_TOOL_CANDIDATE_MAX_OUTPUT_TOKENS: u32 = 2048;

#[derive(Clone)]
pub struct Config {
    pub composition_tool_candidate_max_output_tokens: u32,
    pub content_capture_ttl_seconds: u32,
    pub platform_version_url: String,
    pub platform_token: String,
    pub execution_report_url: String,
    pub execution_report_token: String,
    pub report_outbox_dir: PathBuf,
    pub session_redis_addr: String,
    pub session_redis_password: String,
    pub session_redis_db: u8,
    pub session_redis_tls: bool,
}

pub struct ListenerConfig {
    pub addr: String,
    pub shutdown_timeout: Duration,
    pub gateway_url: String,
    pub gateway_token: String,
    pub engine_token: String,
}
