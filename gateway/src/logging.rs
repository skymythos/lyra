//! Go Gateway-compatible structured process logging.

use std::{error::Error, fmt, time::Duration};

use chrono::{SecondsFormat, Utc};
use opentelemetry::{global, propagation::TextMapCompositePropagator, trace::TracerProvider as _};
use opentelemetry_proto::{
    tonic::collector::trace::v1::ExportTraceServiceRequest,
    transform::{
        common::tonic::ResourceAttributesWithSchema,
        trace::tonic::group_spans_by_resource_and_scope,
    },
};
use opentelemetry_sdk::{
    Resource,
    error::{OTelSdkError, OTelSdkResult},
    propagation::TraceContextPropagator,
    trace::{
        BatchConfigBuilder, BatchSpanProcessor, Sampler, SdkTracerProvider, SpanData, SpanExporter,
        SpanLimits,
    },
};
use prost::Message;
use tracing::{Event, Subscriber, field::Visit};
use tracing_subscriber::{
    filter::LevelFilter,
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
pub(crate) fn init(
    level: tracing::Level,
    endpoint: Option<url::Url>,
) -> Result<Option<SdkTracerProvider>, Box<dyn Error + Send + Sync>> {
    global::set_text_map_propagator(TextMapCompositePropagator::new(vec![Box::new(
        TraceContextPropagator::new(),
    )]));
    let filter = LevelFilter::from_level(level);
    let fmt_layer = tracing_subscriber::fmt::layer()
        .event_format(GoGatewayJson)
        .with_writer(std::io::stderr);
    let provider = if let Some(endpoint) = endpoint {
        let client = reqwest::Client::builder()
            .no_proxy()
            .redirect(reqwest::redirect::Policy::none())
            .timeout(Duration::from_secs(3))
            .build()?;
        let exporter = TraceExporter {
            endpoint,
            client,
            runtime: tokio::runtime::Handle::current(),
            resource: ResourceAttributesWithSchema::default(),
        };
        let batch_config = BatchConfigBuilder::default()
            .with_max_queue_size(2_048)
            .with_max_export_batch_size(512)
            .with_scheduled_delay(Duration::from_secs(5))
            .build();
        let processor = BatchSpanProcessor::builder(exporter)
            .with_batch_config(batch_config)
            .build();
        let provider = SdkTracerProvider::builder()
            .with_span_processor(processor)
            .with_sampler(Sampler::ParentBased(Box::new(Sampler::AlwaysOn)))
            .with_span_limits(SpanLimits::default())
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
    } else {
        tracing_subscriber::registry()
            .with(filter)
            .with(fmt_layer)
            .try_init()?;
        None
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

#[derive(Debug)]
struct TraceExporter {
    endpoint: url::Url,
    client: reqwest::Client,
    runtime: tokio::runtime::Handle,
    resource: ResourceAttributesWithSchema,
}

impl SpanExporter for TraceExporter {
    async fn export(&self, batch: Vec<SpanData>) -> OTelSdkResult {
        let body = ExportTraceServiceRequest {
            resource_spans: group_spans_by_resource_and_scope(batch, &self.resource),
        }
        .encode_to_vec();
        let request = self
            .client
            .post(self.endpoint.clone())
            .header("content-type", "application/x-protobuf")
            .body(body);
        let success = self
            .runtime
            .spawn(async move {
                request
                    .send()
                    .await
                    .is_ok_and(|response| response.status().is_success())
            })
            .await
            .unwrap_or(false);
        if success {
            Ok(())
        } else {
            Err(OTelSdkError::InternalFailure(
                "OTLP trace export failed".into(),
            ))
        }
    }

    fn set_resource(&mut self, resource: &Resource) {
        self.resource = resource.into();
    }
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

    use tracing_subscriber::{EnvFilter, fmt::MakeWriter};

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
    fn otlp_uses_explicit_endpoint_sampler_and_resource() {
        const CHILD: &str = "LYRA_OTLP_TEST_CHILD";
        if std::env::var_os(CHILD).is_some() {
            let runtime = tokio::runtime::Builder::new_multi_thread()
                .enable_all()
                .build()
                .unwrap();
            runtime.block_on(assert_export());
            return;
        }
        let output = std::process::Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "logging::tests::otlp_uses_explicit_endpoint_sampler_and_resource",
            ])
            .envs([
                (CHILD, "1"),
                ("RUST_LOG", "off"),
                ("OTEL_TRACES_SAMPLER", "always_off"),
                ("OTEL_SPAN_ATTRIBUTE_COUNT_LIMIT", "0"),
                ("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://127.0.0.1:1"),
                ("OTEL_EXPORTER_OTLP_TRACES_HEADERS", "x-injected=value"),
                ("OTEL_RESOURCE_ATTRIBUTES", "service.name=env-service"),
                ("OTEL_BSP_MAX_QUEUE_SIZE", "0"),
                ("OTEL_BSP_MAX_EXPORT_BATCH_SIZE", "0"),
            ])
            .output()
            .unwrap();
        assert!(
            output.status.success(),
            "{}",
            String::from_utf8_lossy(&output.stdout)
        );
    }

    async fn assert_export() {
        use http_body_util::{BodyExt, Empty};
        use hyper::{Request, Response, body::Incoming, service::service_fn};
        use opentelemetry_proto::tonic::common::v1::any_value::Value as OtlpValue;
        use std::convert::Infallible;

        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let endpoint = format!("http://{}/custom/traces", listener.local_addr().unwrap())
            .parse()
            .unwrap();
        let (sender, receiver) = tokio::sync::oneshot::channel();
        let sender = Arc::new(Mutex::new(Some(sender)));
        let collector = tokio::spawn(async move {
            let (connection, _) = listener.accept().await.unwrap();
            let service = service_fn(move |request: Request<Incoming>| {
                let sender = sender.lock().unwrap().take().unwrap();
                async move {
                    assert_eq!(request.uri().path(), "/custom/traces");
                    assert_eq!(request.headers()["content-type"], "application/x-protobuf");
                    assert!(!request.headers().contains_key("x-injected"));
                    let body = request.into_body().collect().await.unwrap().to_bytes();
                    sender
                        .send(ExportTraceServiceRequest::decode(body).unwrap())
                        .unwrap();
                    Ok::<_, Infallible>(Response::new(Empty::<bytes::Bytes>::new()))
                }
            });
            hyper::server::conn::http1::Builder::new()
                .serve_connection(hyper_util::rt::TokioIo::new(connection), service)
                .await
                .unwrap();
        });
        let provider = init(tracing::Level::INFO, Some(endpoint)).unwrap().unwrap();
        tracing::info_span!("fixture_trace", fixture = "value").in_scope(|| {});
        let shutdown = tokio::task::spawn_blocking(move || provider.shutdown());
        let request = tokio::time::timeout(Duration::from_secs(5), receiver)
            .await
            .unwrap()
            .unwrap();
        shutdown.await.unwrap().unwrap();
        collector.abort();
        let exported = &request.resource_spans[0];
        assert!(
            exported
                .resource
                .as_ref()
                .unwrap()
                .attributes
                .iter()
                .any(|attribute| {
                    attribute.key == "service.name"
                        && attribute.value.as_ref().unwrap().value
                            == Some(OtlpValue::StringValue("tclaw-gateway".into()))
                })
        );
        let span = &exported.scope_spans[0].spans[0];
        assert_eq!(span.name, "fixture_trace");
        assert!(span.attributes.iter().any(|attr| attr.key == "fixture"));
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
