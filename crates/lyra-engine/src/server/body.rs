//! JSON bodies also hold a drain lease until Hyper consumes them or the client disconnects.
use super::{drain::Guard, request_logging::RequestLog};
use axum::{
    body::{Body, BodyDataStream},
    response::Response,
};
use futures_util::StreamExt;
use std::sync::Arc;
struct BodyState {
    body: BodyDataStream,
    guard: Arc<Guard>,
    log: RequestLog,
    status: u16,
    bytes: usize,
    completed: bool,
}
impl Drop for BodyState {
    fn drop(&mut self) {
        self.guard.cancel.cancel();
        if !self.completed {
            self.log.fail("response_write_failed");
            self.log.finish(self.status, self.bytes, "interrupted");
        }
    }
}
pub(super) fn logged(response: Response, guard: Arc<Guard>, log: RequestLog) -> Response {
    let (parts, body) = response.into_parts();
    let state = BodyState {
        body: body.into_data_stream(),
        guard,
        log,
        status: parts.status.as_u16(),
        bytes: 0,
        completed: false,
    };
    let stream = futures_util::stream::unfold(state, |mut state| async move {
        match state.body.next().await {
            Some(Ok(bytes)) => {
                state.bytes += bytes.len();
                Some((Ok::<_, axum::Error>(bytes), state))
            }
            Some(Err(error)) => {
                state.log.fail("response_write_failed");
                Some((Err(error), state))
            }
            None => {
                state.completed = true;
                state.log.finish(state.status, state.bytes, "completed");
                None
            }
        }
    });
    Response::from_parts(parts, Body::from_stream(stream))
}
