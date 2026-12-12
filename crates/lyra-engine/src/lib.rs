#![forbid(unsafe_code)]
//! Lyra orchestration engine; transport, state machine, and external storage are isolated through explicit ports.
pub mod adapters;
pub mod config;
pub mod engine;
pub mod idgen;
mod invocation_logging;
pub mod server;
pub mod service;
