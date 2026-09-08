//! Go Gateway-compatible structured process logging.

use std::{error::Error, fmt, time::Duration};

use chrono::{SecondsFormat, Utc};
use opentelemetry::{global, propagation::TextMapCompositePropagator, trace::TracerProvider as _};
use opentelemetry_otlp::WithExportConfig;
use opentelemetry_sdk::{Resource, propagation::TraceContextPropagator, trace::SdkTracerProvider};
use tracing::{Event, Subscriber, field::Visit};
use tracing_subscriber::{
    EnvFilter,
    fmt::{FmtContext, FormatEvent, FormatFields, format::Writer},
    layer::SubscriberExt,
    registry::LookupSpan,
    util::SubscriberInitExt,
};

const RESERVED_FIELDS: [&str; 5] = ["level", "ts", "logger", "caller", "msg"];
const OMIT_WHEN_EMPTY_FIELDS: [&str; 10] = [
    "user_id",
    "api_key_id",
    "trace_id",
    "upstream_request_id",
    "stream_outcome",
    "error",
    "error_kind",
    "upstream_error_code",
    "upstream_error_type",
    "upstream_error_message",
];

/// Installs the process-wide logger using the Go `tclaw-gateway` JSON schema
/// and stderr stream.
pub(crate) fn init() -> Result<Option<SdkTracerProvider>, Box<dyn Error + Send + Sync>> {
    global::set_text_map_propagator(TextMapCompositePropagator::new(vec![Box::new(
        TraceContextPropagator::new(),
    )]));
    let filter = EnvFilter::try_from_default_env().unwrap_or_else(|_| EnvFilter::new("info"));
    let fmt_layer = tracing_subscriber::fmt::layer()
        .event_format(GoGatewayJson)
        .with_writer(std::io::stderr);
    let endpoint = std::env::var("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")
        .unwrap_or_default()
        .trim()
        .to_owned();
    let provider = if endpoint.is_empty() {
        tracing_subscriber::registry()
            .with(filter)
            .with(fmt_layer)
            .try_init()?;
        None
    } else {
        let exporter = opentelemetry_otlp::SpanExporter::builder()
            .with_http()
            .with_endpoint(endpoint)
            .with_timeout(Duration::from_secs(3))
            .build();
        match exporter {
            Ok(exporter) => {
                let provider = SdkTracerProvider::builder()
                    .with_batch_exporter(exporter)
                    .with_resource(
                        Resource::builder_empty()
                            .with_service_name("tclaw-gateway")
                            .build(),
                    )
                    .build();
                let tracer = provider.tracer("ai-gateway");
                tracing_subscriber::registry()
                    .with(filter)
                    .with(fmt_layer)
                    .with(tracing_opentelemetry::layer().with_tracer(tracer))
                    .try_init()?;
                Some(provider)
            }
            Err(_) => {
                tracing_subscriber::registry()
                    .with(filter)
                    .with(fmt_layer)
                    .try_init()?;
                tracing::warn!(error_kind = "exporter_init_failed", "OTel tracing disabled");
                None
            }
        }
    };
    std::panic::set_hook(Box::new(|panic| {
        let (file, line) = panic
            .location()
            .map(|location| (location.file(), location.line()))
            .unwrap_or(("unknown", 0));
        tracing::error!(
            target: "gateway.runtime.panic",
            panic_file = file,
            panic_line = line,
            "panic observed"
        );
    }));
    Ok(provider)
}

#[derive(Clone, Copy, Debug, Default)]
pub(crate) struct GoGatewayJson;

impl<S, N> FormatEvent<S, N> for GoGatewayJson
where
    S: Subscriber + for<'span> LookupSpan<'span>,
    N: for<'writer> FormatFields<'writer> + 'static,
{
    fn format_event(
        &self,
        _context: &FmtContext<'_, S, N>,
        mut writer: Writer<'_>,
        event: &Event<'_>,
    ) -> fmt::Result {
        let metadata = event.metadata();
        let mut fields = JsonVisitor::default();
        event.record(&mut fields);
        let message = fields.message.take().unwrap_or_default();
        let caller = match (metadata.file(), metadata.line()) {
            (Some(file), Some(line)) => format!("{}:{line}", short_file(file)),
            _ => String::new(),
        };

        writer.write_str("{")?;
        write_property(
            &mut writer,
            "level",
            &metadata.level().as_str().to_ascii_lowercase(),
        )?;
        writer.write_str(",")?;
        write_property(
            &mut writer,
            "ts",
            &Utc::now().to_rfc3339_opts(SecondsFormat::Millis, true),
        )?;
        writer.write_str(",")?;
        write_property(&mut writer, "logger", &logger_name(metadata.target()))?;
        writer.write_str(",")?;
        write_property(&mut writer, "caller", &caller)?;
        writer.write_str(",")?;
        write_property(&mut writer, "msg", &message)?;
        for (name, value) in fields.values {
            if RESERVED_FIELDS.contains(&name.as_str()) {
                continue;
            }
            if OMIT_WHEN_EMPTY_FIELDS.contains(&name.as_str()) && value.as_str() == Some("") {
                continue;
            }
            writer.write_str(",")?;
            write_json_string(&mut writer, &name)?;
            writer.write_str(":")?;
            writer.write_str(&value.to_string())?;
        }
        writer.write_str("}\n")
    }
}

#[derive(Default)]
struct JsonVisitor {
    message: Option<String>,
    values: Vec<(String, serde_json::Value)>,
}

impl JsonVisitor {
    fn insert(&mut self, field: &tracing::field::Field, value: serde_json::Value) {
        if field.name() == "message" {
            self.message = value.as_str().map(ToOwned::to_owned).or_else(|| {
                (!value.is_null()).then(|| value.to_string().trim_matches('"').to_owned())
            });
        } else {
            self.values.push((field.name().to_owned(), value));
        }
    }
}

impl Visit for JsonVisitor {
    fn record_f64(&mut self, field: &tracing::field::Field, value: f64) {
        self.insert(field, serde_json::Value::from(value));
    }

    fn record_i64(&mut self, field: &tracing::field::Field, value: i64) {
        self.insert(field, value.into());
    }

    fn record_u64(&mut self, field: &tracing::field::Field, value: u64) {
        self.insert(field, value.into());
    }

    fn record_bool(&mut self, field: &tracing::field::Field, value: bool) {
        self.insert(field, value.into());
    }

    fn record_str(&mut self, field: &tracing::field::Field, value: &str) {
        self.insert(field, value.into());
    }

    fn record_error(
        &mut self,
        field: &tracing::field::Field,
        value: &(dyn std::error::Error + 'static),
    ) {
        self.insert(field, value.to_string().into());
    }

    fn record_debug(&mut self, field: &tracing::field::Field, value: &dyn fmt::Debug) {
        self.insert(field, format!("{value:?}").into());
    }
}

fn write_property(writer: &mut Writer<'_>, name: &str, value: &str) -> fmt::Result {
    write_json_string(writer, name)?;
    writer.write_str(":")?;
    write_json_string(writer, value)
}

fn write_json_string(writer: &mut Writer<'_>, value: &str) -> fmt::Result {
    writer.write_str(&serde_json::to_string(value).map_err(|_| fmt::Error)?)
}

fn short_file(file: &str) -> &str {
    file.strip_prefix("src/").unwrap_or(file)
}

fn logger_name(target: &str) -> String {
    if target.starts_with("gateway.") {
        return target.to_owned();
    }
    target
        .strip_prefix("ai_gateway::")
        .map(|target| format!("gateway.{}", target.replace("::", ".")))
        .unwrap_or_else(|| target.replace("::", "."))
}

#[cfg(test)]
mod tests {
    use std::{
        io::{self, Write},
        sync::{Arc, Mutex},
    };

    use tracing_subscriber::fmt::MakeWriter;

    use super::*;

    #[derive(Clone, Default)]
    struct Capture(Arc<Mutex<Vec<u8>>>);

    struct CaptureWriter(Arc<Mutex<Vec<u8>>>);

    impl<'writer> MakeWriter<'writer> for Capture {
        type Writer = CaptureWriter;

        fn make_writer(&'writer self) -> Self::Writer {
            CaptureWriter(Arc::clone(&self.0))
        }
    }

    impl Write for CaptureWriter {
        fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
            self.0
                .lock()
                .expect("capture lock")
                .extend_from_slice(bytes);
            Ok(bytes.len())
        }

        fn flush(&mut self) -> io::Result<()> {
            Ok(())
        }
    }

    #[test]
    fn emits_go_gateway_top_level_json_contract() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .event_format(GoGatewayJson)
            .with_env_filter(EnvFilter::new("trace"))
            .with_writer(capture.clone())
            .finish();
        tracing::subscriber::with_default(subscriber, || {
            tracing::warn!(
                target: "gateway.proxy.gateway_logs",
                request_id = "request-1",
                status_code = 502_u16,
                trace_id = "",
                "upstream attempt completed"
            );
        });

        let bytes = capture.0.lock().expect("capture lock").clone();
        let value: serde_json::Value = serde_json::from_slice(&bytes).expect("valid JSON log");
        let object = value.as_object().expect("JSON object");
        for key in ["level", "ts", "logger", "caller", "msg"] {
            assert!(object.contains_key(key), "missing {key}");
        }
        assert_eq!(object["level"], "warn");
        assert_eq!(object["logger"], "gateway.proxy.gateway_logs");
        assert_eq!(object["msg"], "upstream attempt completed");
        assert_eq!(object["request_id"], "request-1");
        assert_eq!(object["status_code"], 502);
        assert!(!object.contains_key("trace_id"));
        assert!(!object.contains_key("fields"));
        assert!(!object.contains_key("target"));
        assert!(!object.contains_key("timestamp"));
        assert!(!object.contains_key("message"));
    }
}
