export interface LocalizedStatusText {
  zh: string
  en: string
}

export interface LlmRequestFailureStatus {
  title: LocalizedStatusText
  explanation: LocalizedStatusText
}

const FAILURE_STATUSES: Record<string, LlmRequestFailureStatus> = {
  stream_interrupted: {
    title: { zh: '响应流意外中断', en: 'Response stream interrupted' },
    explanation: {
      zh: '上游连接在收到明确的完成标记前结束，已返回的内容可能不完整。',
      en: 'The upstream connection ended before a completion marker arrived; returned content may be incomplete.'
    }
  },
  idle_timeout: {
    title: { zh: '响应流等待超时', en: 'Response stream timed out' },
    explanation: {
      zh: '上游在允许的帧间等待时间内没有继续返回有效数据。',
      en: 'The upstream did not send another valid frame within the allowed idle period.'
    }
  },
  cancelled_by_client: {
    title: { zh: '客户端已取消', en: 'Cancelled by client' },
    explanation: {
      zh: '浏览器或调用方在模型完成输出前主动停止或断开了请求。',
      en: 'The browser or caller stopped or disconnected before generation completed.'
    }
  },
  transport_error: {
    title: { zh: '上游传输错误', en: 'Upstream transport error' },
    explanation: {
      zh: 'Gateway 与上游服务之间的网络连接建立或传输失败。',
      en: 'The network connection between the Gateway and upstream service failed.'
    }
  },
  upstream_error: {
    title: { zh: '上游流式错误', en: 'Upstream stream error' },
    explanation: {
      zh: '上游以错误事件结束了流式响应，即使 HTTP 响应头此前为 200。',
      en: 'The upstream ended the stream with an error event even though its HTTP headers were 200.'
    }
  }
}

export function llmRequestFailureStatus(errorCode: string | null): LlmRequestFailureStatus {
  const normalized = errorCode?.trim().toLowerCase() ?? ''
  const known = FAILURE_STATUSES[normalized]
  if (known) return known

  const httpMatch = /^http_(\d{3})$/.exec(normalized)
  if (httpMatch) {
    const statusCode = httpMatch[1]
    return {
      title: { zh: `上游 HTTP ${statusCode}`, en: `Upstream HTTP ${statusCode}` },
      explanation: {
        zh: `上游服务以 HTTP ${statusCode} 拒绝或未完成本次请求。`,
        en: `The upstream service rejected or did not complete this request with HTTP ${statusCode}.`
      }
    }
  }

  return {
    title: { zh: '请求未成功', en: 'Request did not succeed' },
    explanation: {
      zh: '服务端记录了非成功终态；请结合请求 ID 和原始错误码继续排查。',
      en: 'The server recorded a non-success terminal state; use the request ID and raw error code for diagnosis.'
    }
  }
}
