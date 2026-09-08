use thiserror::Error;
use url::Url;

use crate::adapters::platform_http::{PlatformHttpClient, PlatformHttpError};

#[derive(Clone, Copy, Debug, Error, Eq, PartialEq)]
pub(crate) enum BatchCapabilityError {
    #[error("usage report URL must be an absolute HTTP URL ending in /report")]
    InvalidUrl,
    #[error("usage batch capability probe transport failed")]
    Transport,
    #[error("usage batch capability probe was inconclusive")]
    Inconclusive,
}

pub(crate) async fn probe_batch_report_capability(
    client: &PlatformHttpClient,
    batch_url: &str,
) -> Result<bool, BatchCapabilityError> {
    let response = client
        .post_json_with_headers(
            batch_url,
            &serde_json::json!({"reports": []}),
            None,
            &[("x-usage-batch-probe", "1")],
        )
        .await
        .map_err(|_: PlatformHttpError| BatchCapabilityError::Transport)?;
    match response.status.as_u16() {
        200 | 204 | 400 | 422 => Ok(true),
        404 | 405 => Ok(false),
        _ => Err(BatchCapabilityError::Inconclusive),
    }
}

pub(crate) fn resolve_batch_report_url(
    report_url: &str,
    override_url: &str,
) -> Result<String, BatchCapabilityError> {
    let explicit = !override_url.trim().is_empty();
    let target = if explicit { override_url } else { report_url }.trim();
    let mut parsed = Url::parse(target).map_err(|_| BatchCapabilityError::InvalidUrl)?;
    if !matches!(parsed.scheme(), "http" | "https") || parsed.host_str().is_none() {
        return Err(BatchCapabilityError::InvalidUrl);
    }
    if explicit {
        return Ok(parsed.into());
    }
    let path = parsed.path();
    let prefix = path
        .strip_suffix("/report")
        .ok_or(BatchCapabilityError::InvalidUrl)?;
    parsed.set_path(&format!("{prefix}/batchreport"));
    Ok(parsed.into())
}

#[cfg(test)]
mod tests {
    use std::{convert::Infallible, time::Duration};

    use bytes::Bytes;
    use http_body_util::{BodyExt, Full};
    use hyper::{Request, Response, StatusCode, body::Incoming, service::service_fn};
    use hyper_util::rt::TokioIo;
    use tokio::net::TcpListener;

    use super::*;
    use crate::adapters::platform_http::PlatformHttpClient;

    #[test]
    fn derives_standard_batch_endpoint_and_preserves_explicit_override() {
        assert_eq!(
            resolve_batch_report_url(
                "https://platform.example/inner/api/v1/gateway/usage/report?region=us",
                "",
            )
            .expect("standard report URL"),
            "https://platform.example/inner/api/v1/gateway/usage/batchreport?region=us"
        );
        assert_eq!(
            resolve_batch_report_url(
                "https://platform.example/inner/api/v1/gateway/usage/report",
                "https://override.example/custom/batch",
            )
            .expect("explicit override"),
            "https://override.example/custom/batch"
        );
        assert!(resolve_batch_report_url("https://platform.example/not-reporting", "").is_err());
    }

    #[tokio::test]
    async fn probe_uses_non_recording_header_and_accepts_compatibility_status() {
        let listener = TcpListener::bind("127.0.0.1:0").await.expect("bind");
        let address = listener.local_addr().expect("address");
        let server = tokio::spawn(async move {
            let (stream, _) = listener.accept().await.expect("accept");
            let service = service_fn(|request: Request<Incoming>| async move {
                assert_eq!(
                    request
                        .headers()
                        .get("x-usage-batch-probe")
                        .and_then(|value| value.to_str().ok()),
                    Some("1")
                );
                assert_eq!(
                    request
                        .into_body()
                        .collect()
                        .await
                        .expect("body")
                        .to_bytes(),
                    Bytes::from_static(br#"{"reports":[]}"#)
                );
                Ok::<_, Infallible>(
                    Response::builder()
                        .status(StatusCode::UNPROCESSABLE_ENTITY)
                        .body(Full::new(Bytes::new()))
                        .expect("response"),
                )
            });
            hyper::server::conn::http1::Builder::new()
                .serve_connection(TokioIo::new(stream), service)
                .await
                .expect("serve");
        });
        let client = PlatformHttpClient::new(None, Duration::from_secs(1), 4096).expect("client");

        assert!(
            probe_batch_report_capability(&client, &format!("http://{address}/batchreport"))
                .await
                .expect("conclusive probe")
        );
        drop(client);
        server.await.expect("server");
    }
}
