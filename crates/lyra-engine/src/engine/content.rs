use super::{Engine, Invocation, Role};
use serde::Serialize;
use serde_json::Value;
use std::{io, sync::Mutex};

pub(crate) const MAX_CONTENT_BYTES: usize = 256 * 1024;

pub(crate) trait ContentWriter: Send + Sync {
    fn write(&self, snapshot: ContentSnapshot);
}

pub struct InvocationContent {
    identity: ContentIdentity,
    request: Mutex<Option<Value>>,
}

#[derive(Clone, Serialize)]
pub(crate) struct ContentIdentity {
    pub api_key_id: u64,
    pub execution_id: String,
    pub parent_request_id: String,
    pub request_id: String,
    pub model: String,
    pub role: Role,
}

#[derive(Clone, Serialize)]
pub(crate) struct CandidateIdentity {
    pub request_id: String,
    pub model: String,
}

#[derive(Serialize)]
pub(crate) struct ContentCandidate {
    #[serde(flatten)]
    pub identity: CandidateIdentity,
    pub output: String,
}

#[derive(Serialize)]
pub(crate) struct ContentSnapshot {
    #[serde(flatten)]
    pub identity: ContentIdentity,
    pub request: Value,
    pub output: String,
    pub redacted: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub original_request: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub candidates: Option<Vec<ContentCandidate>>,
}

impl InvocationContent {
    pub(crate) fn new(api_key_id: u64, invocation: &Invocation) -> Self {
        Self {
            identity: ContentIdentity {
                api_key_id,
                execution_id: invocation.execution_id.clone(),
                parent_request_id: invocation.parent_request_id.clone(),
                request_id: invocation.attempt_id.clone(),
                model: invocation.model.clone(),
                role: invocation.role,
            },
            request: Mutex::default(),
        }
    }

    pub(crate) fn record_request(&self, request: &Value) {
        if request.is_object()
            && fits_content_bytes(request)
            && let Ok(mut saved) = self.request.lock()
        {
            *saved = Some(request.clone());
        }
    }

    pub(crate) fn candidate(&self) -> CandidateIdentity {
        CandidateIdentity {
            request_id: self.identity.request_id.clone(),
            model: self.identity.model.clone(),
        }
    }
}

impl Engine {
    pub(crate) fn content_capture_enabled(&self) -> bool {
        self.content_writer.is_some()
    }

    pub(crate) fn record_content(
        &self,
        content: &InvocationContent,
        output: &str,
        original_request: Option<&Value>,
        candidates: &[CandidateIdentity],
        candidate_outputs: &[String],
    ) {
        let Some(writer) = &self.content_writer else {
            return;
        };
        let is_synthesizer = content.identity.role == Role::Synthesizer;
        if is_synthesizer
            && (original_request.is_none() || candidates.len() != candidate_outputs.len())
        {
            return;
        }
        let output_bytes = candidate_outputs
            .iter()
            .fold(output.len(), |bytes, item| bytes.saturating_add(item.len()));
        if output_bytes > MAX_CONTENT_BYTES {
            return;
        }
        let Some(request) = content.request.lock().ok().and_then(|mut body| body.take()) else {
            return;
        };
        writer.write(ContentSnapshot {
            identity: content.identity.clone(),
            request,
            output: output.into(),
            redacted: false,
            original_request: original_request.cloned(),
            candidates: is_synthesizer.then(|| {
                candidates
                    .iter()
                    .cloned()
                    .zip(candidate_outputs.iter().cloned())
                    .map(|(identity, output)| ContentCandidate { identity, output })
                    .collect()
            }),
        });
    }
}

pub(crate) fn fits_content_bytes(value: &impl Serialize) -> bool {
    struct Budget(usize);

    impl io::Write for Budget {
        fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
            if bytes.len() > self.0 {
                return Err(io::ErrorKind::FileTooLarge.into());
            }
            self.0 -= bytes.len();
            Ok(bytes.len())
        }

        fn flush(&mut self) -> io::Result<()> {
            Ok(())
        }
    }

    serde_json::to_writer(Budget(MAX_CONTENT_BYTES), value).is_ok()
}

#[cfg(test)]
#[derive(Default)]
pub(crate) struct TestContentWriter(pub Mutex<Vec<ContentSnapshot>>);

#[cfg(test)]
impl ContentWriter for TestContentWriter {
    fn write(&self, snapshot: ContentSnapshot) {
        self.0.lock().unwrap().push(snapshot);
    }
}
