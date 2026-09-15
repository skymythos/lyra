// Error codes mirror the backend catalog in
// control-plane/internal/pkg/apierr/apierr.go (Spec §0.3). The numeric code is
// the contract: the frontend maps it to precise bilingual copy here, and the
// server-provided English message is treated as debug information that is
// never shown to users. Client throws ApiError for non-zero code.

export const ErrorCode = {
  OK: 0,

  UNAUTHENTICATED: 40001,
  INVALID_TOKEN: 40002,
  INVALID_CREDENTIALS: 40003,
  WEAK_PASSWORD: 40005,

  PERMISSION_DENIED: 40301,
  WORKSPACE_FORBIDDEN: 40302,
  ACCOUNT_CLOSED: 40303,
  ACCOUNT_SUSPENDED: 40304,

  RESOURCE_NOT_FOUND: 40401,
  KEY_NOT_FOUND: 40402,
  MEMBER_NOT_FOUND: 40403,
  INVOICE_NOT_FOUND: 40404,
  LOG_NOT_FOUND: 40405,
  RULE_NOT_FOUND: 40406,
  MODEL_NOT_AVAILABLE: 40407,

  CONFLICT: 40901,
  MEMBER_ALREADY_JOINED: 40903,
  KEY_NAME_TAKEN: 40904,
  ROUTING_WEIGHTS_INVALID: 40905,
  ROUTING_MODE_LOCKED: 40906,
  PLATFORM_CREATOR_PROTECTED: 40907,
  ROUTING_FALLBACK_INVALID: 40908,
  KEY_OWNER_INACTIVE: 40909,
  BOOTSTRAP_COMPLETED: 40910,
  REQUEST_IN_PROGRESS: 40911,
  EMAIL_TAKEN: 40912,
  PROJECT_KEY_EXISTS: 40913,
  IDEMPOTENCY_PAYLOAD_MISMATCH: 40914,
  SELF_SUSPENSION_FORBIDDEN: 40915,
  USER_KEY_EXISTS: 40916,

  VALIDATION_FAILED: 42201,
  LIMIT_EXCEEDS_BUDGET: 42202,
  EXPORT_TYPE_UNSUPPORTED: 42203,
  PROVIDER_HAS_OFFERS: 42204,
  REDIRECT_UNSAFE: 42205,
  PROVIDER_HAS_LEDGER: 42206,
  MODEL_HAS_OFFERS: 42207,
  OFFER_HAS_RECORDS: 42208,
  PROVIDER_PROTOCOL_IN_USE: 42209,
  MODEL_PROTOCOL_UNSUPPORTED: 42210,
  PAYLOAD_TOO_LARGE: 41301,

  RATE_LIMITED: 42901,
  EXPORT_LIMIT_REACHED: 42902,

  QUOTA_EXCEEDED: 40201,
  INSUFFICIENT_BALANCE: 40202,
  STRIPE_CHECKOUT_FAILED: 40203,
  API_KEY_REQUIRED: 40204,
  API_KEY_INACTIVE: 40205,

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
  [ErrorCode.PERMISSION_DENIED]: { zh: '没有权限执行此操作', en: 'Permission denied' },
  [ErrorCode.WORKSPACE_FORBIDDEN]: { zh: '无权访问该 workspace', en: 'Workspace access denied' },
  [ErrorCode.ACCOUNT_CLOSED]: {
    zh: '账户已注销，请联系支持团队',
    en: 'This account is closed; contact support'
  },
  [ErrorCode.ACCOUNT_SUSPENDED]: {
    zh: '账户已被停用，请联系管理员恢复',
    en: 'This account is suspended; contact an administrator'
  },
  [ErrorCode.RESOURCE_NOT_FOUND]: { zh: '资源不存在或已被删除', en: 'Not found' },
  [ErrorCode.KEY_NOT_FOUND]: { zh: 'API Key 不存在', en: 'API key not found' },
  [ErrorCode.MEMBER_NOT_FOUND]: { zh: '成员不存在', en: 'Member not found' },
  [ErrorCode.INVOICE_NOT_FOUND]: { zh: '账单不存在', en: 'Invoice not found' },
  [ErrorCode.LOG_NOT_FOUND]: { zh: '日志不存在', en: 'Log entry not found' },
  [ErrorCode.RULE_NOT_FOUND]: { zh: '路由策略不存在', en: 'Routing policy not found' },
  [ErrorCode.MODEL_NOT_AVAILABLE]: {
    zh: '所选模型当前不可用',
    en: 'The selected model is unavailable'
  },
  [ErrorCode.CONFLICT]: {
    zh: '操作与当前状态冲突，请刷新后重试',
    en: 'Conflicts with the current state; refresh and retry'
  },
  [ErrorCode.MEMBER_ALREADY_JOINED]: { zh: '该成员已加入', en: 'Already a member' },
  [ErrorCode.KEY_NAME_TAKEN]: { zh: '密钥名称已被使用', en: 'Key name taken' },
  [ErrorCode.ROUTING_WEIGHTS_INVALID]: { zh: '权重合计必须为 100%', en: 'Weights must sum to 100' },
  [ErrorCode.ROUTING_MODE_LOCKED]: { zh: '路由模式已锁定', en: 'Routing mode is locked' },
  [ErrorCode.PLATFORM_CREATOR_PROTECTED]: {
    zh: '平台创建者不可被停用或降权',
    en: 'The platform creator cannot be suspended or demoted'
  },
  [ErrorCode.ROUTING_FALLBACK_INVALID]: {
    zh: '回退链配置不合法',
    en: 'Invalid fallback chain'
  },
  [ErrorCode.KEY_OWNER_INACTIVE]: {
    zh: '无法启用：所属成员或项目已停用，请先恢复',
    en: 'Cannot enable: its member or project is disabled; restore it first'
  },
  [ErrorCode.BOOTSTRAP_COMPLETED]: {
    zh: '管理员已初始化，请直接登录',
    en: 'Administrator already initialized; please sign in'
  },
  [ErrorCode.REQUEST_IN_PROGRESS]: {
    zh: '相同请求正在处理中，请勿重复提交',
    en: 'The same request is still processing; do not resubmit'
  },
  [ErrorCode.EMAIL_TAKEN]: {
    zh: '该邮箱已被其他账号使用',
    en: 'This email is already used by another account'
  },
  [ErrorCode.PROJECT_KEY_EXISTS]: {
    zh: '该项目已有 API Key',
    en: 'The project already has an API key'
  },
  [ErrorCode.USER_KEY_EXISTS]: {
    zh: '该成员已有个人 API Key',
    en: 'This member already has a personal API key'
  },
  [ErrorCode.IDEMPOTENCY_PAYLOAD_MISMATCH]: {
    zh: '同一幂等键提交了不同的请求内容',
    en: 'This idempotency key was used with a different payload'
  },
  [ErrorCode.SELF_SUSPENSION_FORBIDDEN]: {
    zh: '不能停用当前登录的管理员账户',
    en: 'You cannot suspend your own administrator account'
  },
  [ErrorCode.VALIDATION_FAILED]: { zh: '参数校验失败，请检查输入', en: 'Validation failed' },
  [ErrorCode.LIMIT_EXCEEDS_BUDGET]: { zh: '额度超出预算上限', en: 'Limit exceeds the budget' },
  [ErrorCode.EXPORT_TYPE_UNSUPPORTED]: {
    zh: '不支持的导出格式',
    en: 'Unsupported export format'
  },
  [ErrorCode.PROVIDER_HAS_OFFERS]: {
    zh: '该供应商下仍存在报价，请先删除全部报价',
    en: 'The provider still has offers; delete them first'
  },
  [ErrorCode.REDIRECT_UNSAFE]: { zh: '重定向地址不合法', en: 'Unsafe redirect' },
  [ErrorCode.PROVIDER_HAS_LEDGER]: {
    zh: '该供应商存在资金流水记录，不可删除',
    en: 'The provider has ledger records and cannot be deleted'
  },
  [ErrorCode.MODEL_HAS_OFFERS]: {
    zh: '该模型下仍存在报价，请先删除全部报价',
    en: 'The model still has offers; delete them first'
  },
  [ErrorCode.OFFER_HAS_RECORDS]: {
    zh: '该报价存在预留或结算记录，不可删除，可改为停用',
    en: 'The offer has reservation or settlement records; disable it instead'
  },
  [ErrorCode.PROVIDER_PROTOCOL_IN_USE]: {
    zh: '该协议仍被模型绑定使用，无法移除',
    en: 'The protocol is still used by model bindings'
  },
  [ErrorCode.MODEL_PROTOCOL_UNSUPPORTED]: {
    zh: '该模型协议不受所选供应商支持',
    en: 'The model protocol is not supported by this provider'
  },
  [ErrorCode.PAYLOAD_TOO_LARGE]: { zh: '请求内容过大', en: 'Payload too large' },
  [ErrorCode.RATE_LIMITED]: { zh: '操作过于频繁，请稍后再试', en: 'Rate limited, retry later' },
  [ErrorCode.EXPORT_LIMIT_REACHED]: {
    zh: '导出超出限制，请缩小筛选范围',
    en: 'Export limit reached; narrow the filters'
  },
  [ErrorCode.QUOTA_EXCEEDED]: { zh: 'API Key 消耗超限', en: 'Quota exceeded' },
  [ErrorCode.INSUFFICIENT_BALANCE]: { zh: '余额不足', en: 'Insufficient balance' },
  [ErrorCode.STRIPE_CHECKOUT_FAILED]: {
    zh: '支付发起失败，请稍后重试',
    en: 'Checkout failed; retry later'
  },
  [ErrorCode.API_KEY_REQUIRED]: {
    zh: '所选 API Key 不可用',
    en: 'The selected API key is unavailable'
  },
  [ErrorCode.API_KEY_INACTIVE]: {
    zh: '该 API Key 已停用，请先启用',
    en: 'The API key is disabled; enable it first'
  },
  [ErrorCode.INTERNAL_ERROR]: { zh: '服务异常，请稍后重试', en: 'Internal error' },
  [ErrorCode.UPSTREAM_ERROR]: { zh: '上游供应商错误', en: 'Upstream error' }
}

export function errorMessage(code: number, locale: 'zh-CN' | 'en-US' = 'zh-CN'): string {
  const i18n = ERROR_I18N[code]
  if (!i18n) return `Error ${code}`
  return locale === 'zh-CN' ? i18n.zh : i18n.en
}

/** Matches the `copy` function provided by useI18n. */
export type BilingualCopy = (zh: string, en: string) => string

/** errorMessage resolved through the i18n `copy` function instead of a locale string. */
export function errorCopy(code: number, copy: BilingualCopy): string {
  const i18n = ERROR_I18N[code]
  if (!i18n) return `Error ${code}`
  return copy(i18n.zh, i18n.en)
}

/**
 * User-facing text for a failed request, shown in the shared error dialog.
 * The numeric code is the only contract: it maps to the precise bilingual
 * copy in ERROR_I18N above (fine-grained codes carry the specific reason,
 * e.g. PLATFORM_CREATOR_PROTECTED). The server-provided English message is
 * debug information and is never shown. Non-API failures (network errors,
 * local exceptions) show `fallback`.
 */
export function requestErrorMessage(
  caught: unknown,
  locale: 'zh-CN' | 'en-US' = 'zh-CN',
  fallback?: string
): string {
  if (caught instanceof ApiError) {
    return errorMessage(caught.code, locale)
  }
  return fallback ?? errorMessage(ErrorCode.INTERNAL_ERROR, locale)
}

/** requestErrorMessage resolved through the i18n `copy` function. */
export function requestErrorCopy(
  caught: unknown,
  copy: BilingualCopy,
  fallback?: { zh: string; en: string }
): string {
  if (caught instanceof ApiError) {
    return errorCopy(caught.code, copy)
  }
  return fallback ? copy(fallback.zh, fallback.en) : errorCopy(ErrorCode.INTERNAL_ERROR, copy)
}

// Enum labels emitted by the backend (apierr.Code.String), used by the chat
// SSE `error` event instead of the numeric code.
const ERROR_NAME_TO_CODE: Record<string, number> = {
  UNAUTHENTICATED: ErrorCode.UNAUTHENTICATED,
  INVALID_TOKEN: ErrorCode.INVALID_TOKEN,
  INVALID_CREDENTIALS: ErrorCode.INVALID_CREDENTIALS,
  WEAK_PASSWORD: ErrorCode.WEAK_PASSWORD,
  PERMISSION_DENIED: ErrorCode.PERMISSION_DENIED,
  ACCOUNT_CLOSED: ErrorCode.ACCOUNT_CLOSED,
  ACCOUNT_SUSPENDED: ErrorCode.ACCOUNT_SUSPENDED,
  RESOURCE_NOT_FOUND: ErrorCode.RESOURCE_NOT_FOUND,
  KEY_NOT_FOUND: ErrorCode.KEY_NOT_FOUND,
  MEMBER_NOT_FOUND: ErrorCode.MEMBER_NOT_FOUND,
  INVOICE_NOT_FOUND: ErrorCode.INVOICE_NOT_FOUND,
  LOG_NOT_FOUND: ErrorCode.LOG_NOT_FOUND,
  RULE_NOT_FOUND: ErrorCode.RULE_NOT_FOUND,
  MODEL_NOT_AVAILABLE: ErrorCode.MODEL_NOT_AVAILABLE,
  CONFLICT: ErrorCode.CONFLICT,
  MEMBER_ALREADY_JOINED: ErrorCode.MEMBER_ALREADY_JOINED,
  KEY_NAME_TAKEN: ErrorCode.KEY_NAME_TAKEN,
  ROUTING_WEIGHTS_INVALID: ErrorCode.ROUTING_WEIGHTS_INVALID,
  ROUTING_MODE_LOCKED: ErrorCode.ROUTING_MODE_LOCKED,
  PLATFORM_CREATOR_PROTECTED: ErrorCode.PLATFORM_CREATOR_PROTECTED,
  ROUTING_FALLBACK_INVALID: ErrorCode.ROUTING_FALLBACK_INVALID,
  KEY_OWNER_INACTIVE: ErrorCode.KEY_OWNER_INACTIVE,
  BOOTSTRAP_COMPLETED: ErrorCode.BOOTSTRAP_COMPLETED,
  REQUEST_IN_PROGRESS: ErrorCode.REQUEST_IN_PROGRESS,
  EMAIL_TAKEN: ErrorCode.EMAIL_TAKEN,
  PROJECT_KEY_EXISTS: ErrorCode.PROJECT_KEY_EXISTS,
  USER_KEY_EXISTS: ErrorCode.USER_KEY_EXISTS,
  IDEMPOTENCY_PAYLOAD_MISMATCH: ErrorCode.IDEMPOTENCY_PAYLOAD_MISMATCH,
  SELF_SUSPENSION_FORBIDDEN: ErrorCode.SELF_SUSPENSION_FORBIDDEN,
  VALIDATION_FAILED: ErrorCode.VALIDATION_FAILED,
  LIMIT_EXCEEDS_BUDGET: ErrorCode.LIMIT_EXCEEDS_BUDGET,
  EXPORT_TYPE_UNSUPPORTED: ErrorCode.EXPORT_TYPE_UNSUPPORTED,
  PROVIDER_HAS_OFFERS: ErrorCode.PROVIDER_HAS_OFFERS,
  PROVIDER_HAS_LEDGER: ErrorCode.PROVIDER_HAS_LEDGER,
  MODEL_HAS_OFFERS: ErrorCode.MODEL_HAS_OFFERS,
  OFFER_HAS_RECORDS: ErrorCode.OFFER_HAS_RECORDS,
  PROVIDER_PROTOCOL_IN_USE: ErrorCode.PROVIDER_PROTOCOL_IN_USE,
  MODEL_PROTOCOL_UNSUPPORTED: ErrorCode.MODEL_PROTOCOL_UNSUPPORTED,
  PAYLOAD_TOO_LARGE: ErrorCode.PAYLOAD_TOO_LARGE,
  RATE_LIMITED: ErrorCode.RATE_LIMITED,
  EXPORT_LIMIT_REACHED: ErrorCode.EXPORT_LIMIT_REACHED,
  INSUFFICIENT_BALANCE: ErrorCode.INSUFFICIENT_BALANCE,
  STRIPE_CHECKOUT_FAILED: ErrorCode.STRIPE_CHECKOUT_FAILED,
  API_KEY_REQUIRED: ErrorCode.API_KEY_REQUIRED,
  API_KEY_INACTIVE: ErrorCode.API_KEY_INACTIVE,
  INTERNAL_ERROR: ErrorCode.INTERNAL_ERROR,
  UPSTREAM_ERROR: ErrorCode.UPSTREAM_ERROR
}

/** Maps a backend enum label (e.g. "INSUFFICIENT_BALANCE") to bilingual copy. */
export function errorCopyByName(name: string, copy: BilingualCopy): string {
  const code = ERROR_NAME_TO_CODE[name]
  if (code == null) return errorCopy(ErrorCode.INTERNAL_ERROR, copy)
  return errorCopy(code, copy)
}
