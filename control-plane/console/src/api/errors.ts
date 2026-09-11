// Error codes mirror Spec §0.3. Client throws ApiError for non-zero code.

export const ErrorCode = {
  OK: 0,

  UNAUTHENTICATED: 40001,
  INVALID_TOKEN: 40002,
  INVALID_CREDENTIALS: 40003,
  WEAK_PASSWORD: 40005,

  PERMISSION_DENIED: 40301,
  WORKSPACE_FORBIDDEN: 40302,

  RESOURCE_NOT_FOUND: 40401,
  KEY_NOT_FOUND: 40402,
  MEMBER_NOT_FOUND: 40403,
  LOG_NOT_FOUND: 40405,
  RULE_NOT_FOUND: 40406,

  CONFLICT: 40901,
  MEMBER_ALREADY_JOINED: 40903,
  KEY_NAME_TAKEN: 40904,
  ROUTING_WEIGHTS_INVALID: 40905,
  ROUTING_MODE_LOCKED: 40906,
  ROUTING_FALLBACK_INVALID: 40908,

  VALIDATION_FAILED: 42201,
  LIMIT_EXCEEDS_BUDGET: 42202,
  REDIRECT_UNSAFE: 42205,

  RATE_LIMITED: 42901,

  QUOTA_EXCEEDED: 40201,
  API_KEY_REQUIRED: 40204,

  INTERNAL_ERROR: 50001,
  UPSTREAM_ERROR: 50201
} as const

export type ErrorCodeValue = (typeof ErrorCode)[keyof typeof ErrorCode]

export class ApiError extends Error {
  code: number
  details: Record<string, unknown>

  constructor(code: number, message: string, details: Record<string, unknown> = {}) {
    super(message)
    this.name = 'ApiError'
    this.code = code
    this.details = details
  }

  is(code: ErrorCodeValue): boolean {
    return this.code === code
  }
}

const ERROR_I18N: Record<number, { zh: string; en: string }> = {
  [ErrorCode.UNAUTHENTICATED]: { zh: '请先登录', en: 'Please sign in' },
  [ErrorCode.INVALID_TOKEN]: { zh: '登录已过期，请重新登录', en: 'Session expired' },
  [ErrorCode.INVALID_CREDENTIALS]: { zh: '邮箱或密码错误', en: 'Invalid email or password' },
  [ErrorCode.WEAK_PASSWORD]: {
    zh: '密码强度不足（至少 8 位含字母和数字）',
    en: 'Password too weak'
  },
  [ErrorCode.PERMISSION_DENIED]: { zh: '没有权限', en: 'Permission denied' },
  [ErrorCode.WORKSPACE_FORBIDDEN]: { zh: '无权访问该 workspace', en: 'Workspace access denied' },
  [ErrorCode.RESOURCE_NOT_FOUND]: { zh: '资源不存在', en: 'Not found' },
  [ErrorCode.CONFLICT]: { zh: '操作冲突', en: 'Conflict' },
  [ErrorCode.MEMBER_ALREADY_JOINED]: { zh: '该成员已加入', en: 'Already a member' },
  [ErrorCode.KEY_NAME_TAKEN]: { zh: '密钥名称已被使用', en: 'Key name taken' },
  [ErrorCode.ROUTING_WEIGHTS_INVALID]: { zh: '权重合计必须为 100%', en: 'Weights must sum to 100' },
  [ErrorCode.VALIDATION_FAILED]: { zh: '参数校验失败', en: 'Validation failed' },
  [ErrorCode.REDIRECT_UNSAFE]: { zh: '重定向地址不合法', en: 'Unsafe redirect' },
  [ErrorCode.RATE_LIMITED]: { zh: '操作过于频繁，请稍后再试', en: 'Rate limited, retry later' },
  [ErrorCode.QUOTA_EXCEEDED]: { zh: 'API Key 消耗超限', en: 'Quota exceeded' },
  [ErrorCode.API_KEY_REQUIRED]: {
    zh: '所选 API Key 不可用',
    en: 'The selected API key is unavailable'
  },
  [ErrorCode.INTERNAL_ERROR]: { zh: '服务异常，请稍后重试', en: 'Internal error' },
  [ErrorCode.UPSTREAM_ERROR]: { zh: '上游供应商错误', en: 'Upstream error' }
}

export function errorMessage(code: number, locale: 'zh-CN' | 'en-US' = 'zh-CN'): string {
  const i18n = ERROR_I18N[code]
  if (!i18n) return `Error ${code}`
  return locale === 'zh-CN' ? i18n.zh : i18n.en
}
