//! Adapters for Platform published snapshots and durable execution reports.
mod report_wire;
mod reporter;
mod resolver;
pub use reporter::{ReportStats, Reporter};
pub use resolver::Resolver;
