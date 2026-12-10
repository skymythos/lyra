//! Streaming text, reasoning, and terminal-state ordering for the three public protocols.
use super::{projection, stream::State, wire::*};
use crate::engine::{EngineError, RunResult};
use serde_json::{Value, json};
impl State {
    pub(super) fn standard_delta(&mut self, kind: &str, text: &str) -> Result<(), EngineError> {
        match self.path.as_str() {
            "/v1/responses" => self.response_delta(kind, text),
            "/v1/messages" => {
                if kind == "reasoning" {
                    return self.emit(
                        "lyra.reasoning.delta",
                        json!({"type":"lyra.reasoning_delta","delta":text}),
                    );
                }
                self.start_message()?;
                self.emit("content_block_delta",json!({"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":text}}))
            }
            _ => {
                if self.created == 0 {
                    self.created = chrono::Utc::now().timestamp();
                }
                let mut delta = json!({"role":"assistant"});
                delta[if kind == "reasoning" {
                    "reasoning_content"
                } else {
                    "content"
                }] = json!(text);
                self.emit("",json!({"id":self.execution_id,"object":"chat.completion.chunk","created":self.created,"model":self.model,"choices":[{"index":0,"delta":delta,"finish_reason":null}]}))
            }
        }
    }
    fn start_message(&mut self) -> Result<(), EngineError> {
        if self.message_started {
            return Ok(());
        }
        self.emit("message_start",json!({"type":"message_start","message":{"id":self.execution_id,"type":"message","role":"assistant","model":self.model,"content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":0,"output_tokens":0}}}))?;
        self.emit("content_block_start",json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}))?;
        self.message_started = true;
        Ok(())
    }
    pub(super) fn close_message(&mut self) -> Result<(), EngineError> {
        if self.message_started && !self.message_closed {
            self.emit(
                "content_block_stop",
                json!({"type":"content_block_stop","index":0}),
            )?;
            self.message_closed = true;
        }
        Ok(())
    }
    pub(super) fn finish(
        &mut self,
        result: &RunResult,
        usage: &Value,
        session: &str,
    ) -> Result<(), EngineError> {
        if self.closed {
            return Ok(());
        }
        if self.private {
            self.emit("result", projection::result(result))?;
            self.closed = true;
            return Ok(());
        }
        self.reconcile(&result.execution, None)?;
        if self.execution_id.is_empty() {
            self.execution_id.clone_from(&result.execution.id);
        }
        let incomplete_details = result.responses_incomplete_details.as_ref();
        if !self.final_output {
            if !result.reasoning.is_empty() {
                self.standard_delta("reasoning", &result.reasoning)?;
            }
            if !result.output.is_empty()
                || self.path != "/v1/responses"
                || incomplete_details.is_none()
            {
                self.standard_delta("content", &result.output)?;
            }
        } else if self.path == "/v1/responses"
            && incomplete_details.is_some()
            && !self.native_final
            && self.response_reasoning.is_empty()
            && !result.reasoning.is_empty()
        {
            self.standard_delta("reasoning", &result.reasoning)?;
        }
        self.native_buf.clear();
        if self.progress && !self.collaboration && result.metadata.mode == "auto_v1" {
            self.emit("lyra.progress",json!({"type":"lyra.progress","execution_id":result.execution.id,"routing":result.metadata}))?;
        }
        if !session.is_empty() {
            self.emit("lyra.session", json!({"session_id":session}))?;
        }
        if self.path == "/v1/messages" {
            self.close_message()?;
        }
        if let Some((event, mut terminal)) = self.native_terminal.take() {
            if self.path == "/v1/responses" {
                if terminal["response"].is_object() {
                    terminal["response"]["usage"] = projection::native_usage(&self.path, usage);
                    if event == "response.incomplete" {
                        terminal["response"]["status"] = json!("incomplete");
                    }
                }
            } else {
                terminal["usage"] = projection::native_usage(&self.path, usage);
            }
            self.emit(&event, terminal)?;
            self.final_marker()?;
        } else {
            self.projected_terminal(usage, incomplete_details)?;
        }
        self.closed = true;
        Ok(())
    }
    fn final_marker(&mut self) -> Result<(), EngineError> {
        if self.path == "/v1/messages" {
            self.emit("message_stop", json!({"type":"message_stop"}))?;
        } else if self.path == "/v1/chat/completions" {
            self.write(b"data: [DONE]\n\n".to_vec())?;
        }
        Ok(())
    }
    fn projected_terminal(
        &mut self,
        usage: &Value,
        incomplete_details: Option<&Value>,
    ) -> Result<(), EngineError> {
        match self.path.as_str() {
            "/v1/responses" => self.finish_response(usage, incomplete_details),
            "/v1/messages" => {
                self.emit("message_delta",json!({"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":projection::native_usage(&self.path,usage)}))?;
                self.final_marker()
            }
            _ => {
                self.emit("",json!({"id":self.execution_id,"object":"chat.completion.chunk","created":self.created,"model":self.model,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":usage}))?;
                self.final_marker()
            }
        }
    }
    pub(super) fn stream_error(
        &mut self,
        code: &str,
        execution: &crate::engine::Execution,
    ) -> Result<(), EngineError> {
        if self.closed {
            return Ok(());
        }
        if self.error.as_ref().is_some_and(|e|matches!(e,EngineError::Internal(v) if v == "public_stream_limit" || v == "native_frame_limit")) {self.error = None;self.business_bytes = self.business_bytes.saturating_sub(self.reserve());}
        self.reconcile(execution, Some(&EngineError::RequiredStageFailed))?;
        let message = error_message(code);
        let value = if self.private {
            json!({"version":1,"execution":projection::snapshot(execution),"error":{"code":code}})
        } else {
            match self.path.as_str() {
                "/v1/responses" => {
                    json!({"type":"error","code":code,"message":message,"param":null})
                }
                "/v1/messages" => {
                    json!({"type":"error","error":{"type":"api_error","message":message}})
                }
                _ => json!({"error":{"message":message,"type":"api_error","code":code}}),
            }
        };
        let event = if self.private || self.path != "/v1/chat/completions" {
            "error"
        } else {
            ""
        };
        self.emit(event, value)?;
        self.closed = true;
        Ok(())
    }
    fn start_response(&mut self) -> Result<(), EngineError> {
        if !self.response_started {
            self.emit("response.created",json!({"type":"response.created","response":{"id":self.execution_id,"object":"response","created_at":chrono::Utc::now().timestamp(),"status":"in_progress","model":self.model,"output":[]}}))?;
            self.response_started = true;
        }
        Ok(())
    }
    fn response_delta(&mut self, kind: &str, text: &str) -> Result<(), EngineError> {
        self.start_response()?;
        if kind == "reasoning" {
            self.reasoning_delta(text)
        } else {
            self.text_delta(text)
        }
    }
    fn reasoning_delta(&mut self, text: &str) -> Result<(), EngineError> {
        let id = format!("{}_reasoning", self.execution_id);
        let index = match self.reasoning_index {
            Some(i) => i,
            None => {
                let index = self.next_index;
                self.next_index += 1;
                self.emit("response.output_item.added",json!({"type":"response.output_item.added","output_index":index,"item":{"id":id,"type":"reasoning","summary":[]}}))?;
                self.emit("response.reasoning_summary_part.added",json!({"type":"response.reasoning_summary_part.added","item_id":id,"output_index":index,"summary_index":0,"part":{"type":"summary_text","text":""}}))?;
                self.reasoning_index = Some(index);
                index
            }
        };
        self.emit("response.reasoning_summary_text.delta",json!({"type":"response.reasoning_summary_text.delta","item_id":id,"output_index":index,"summary_index":0,"delta":text}))?;
        self.response_reasoning.push_str(text);
        Ok(())
    }
    fn text_delta(&mut self, text: &str) -> Result<(), EngineError> {
        let id = format!("{}_message", self.execution_id);
        let index = match self.text_index {
            Some(i) => i,
            None => {
                let index = self.next_index;
                self.next_index += 1;
                self.emit("response.output_item.added",json!({"type":"response.output_item.added","output_index":index,"item":{"id":id,"type":"message","role":"assistant","status":"in_progress","content":[]}}))?;
                self.emit("response.content_part.added",json!({"type":"response.content_part.added","item_id":id,"output_index":index,"content_index":0,"part":{"type":"output_text","text":"","annotations":[],"logprobs":[]}}))?;
                self.text_index = Some(index);
                index
            }
        };
        self.emit("response.output_text.delta",json!({"type":"response.output_text.delta","item_id":id,"output_index":index,"content_index":0,"delta":text,"logprobs":[]}))?;
        self.response_text.push_str(text);
        Ok(())
    }
    fn finish_response(
        &mut self,
        usage: &Value,
        incomplete_details: Option<&Value>,
    ) -> Result<(), EngineError> {
        self.start_response()?;
        let (event, status) = if incomplete_details.is_some() {
            ("response.incomplete", "incomplete")
        } else {
            ("response.completed", "completed")
        };
        let mut items = vec![Value::Null; self.next_index];
        if let Some(index) = self.reasoning_index {
            items[index] = self.finish_reasoning(index)?;
        }
        if let Some(index) = self.text_index {
            items[index] = self.finish_text(index, status)?;
        }
        let mut response = json!({"id":self.execution_id,"object":"response","created_at":chrono::Utc::now().timestamp(),"status":status,"model":self.model,"output":items,"usage":projection::native_usage(&self.path,usage)});
        if let Some(details) = incomplete_details {
            response["incomplete_details"] = details.clone();
        }
        self.emit(event, json!({"type":event,"response":response}))
    }
    fn finish_reasoning(&mut self, index: usize) -> Result<Value, EngineError> {
        let id = format!("{}_reasoning", self.execution_id);
        let text = self.response_reasoning.clone();
        let part = json!({"type":"summary_text","text":text});
        let item = json!({"id":id,"type":"reasoning","summary":[part]});
        self.emit("response.reasoning_summary_text.done",json!({"type":"response.reasoning_summary_text.done","item_id":id,"output_index":index,"summary_index":0,"text":text}))?;
        self.emit("response.reasoning_summary_part.done",json!({"type":"response.reasoning_summary_part.done","item_id":id,"output_index":index,"summary_index":0,"part":part}))?;
        self.emit(
            "response.output_item.done",
            json!({"type":"response.output_item.done","output_index":index,"item":item}),
        )?;
        Ok(item)
    }
    fn finish_text(&mut self, index: usize, status: &str) -> Result<Value, EngineError> {
        let id = format!("{}_message", self.execution_id);
        let text = self.response_text.clone();
        let part = json!({"type":"output_text","text":text,"annotations":[],"logprobs":[]});
        let item =
            json!({"id":id,"type":"message","role":"assistant","status":status,"content":[part]});
        self.emit("response.output_text.done",json!({"type":"response.output_text.done","item_id":id,"output_index":index,"content_index":0,"text":text,"logprobs":[]}))?;
        self.emit("response.content_part.done",json!({"type":"response.content_part.done","item_id":id,"output_index":index,"content_index":0,"part":part}))?;
        self.emit(
            "response.output_item.done",
            json!({"type":"response.output_item.done","output_index":index,"item":item}),
        )?;
        Ok(item)
    }
}
