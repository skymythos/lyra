// Error codes mirror Spec §0.3. Client throws ApiError for non-zero code.

export const ErrorCode = {
  OK: 0,

  UNAUTHENTICATED: 40001,
  INVALID_TOKEN: 40002,
  INVALID_CREDENTIALS: 40003,
  EMAIL_ALREADY_EXISTS: 40004,
  WEAK_PASSWORD: 40005,
  CONFIRM_TOKEN_INVALID: 40006,
  MFA_CHALLENGE_INVALID: 40007,
  MFA_CODE_INVALID: 40008,

  PERMISSION_DENIED: 40301,
  WORKSPACE_FORBIDDEN: 40302,

  RESOURCE_NOT_FOUND: 40401,
  KEY_NOT_FOUND: 40402,
  MEMBER_NOT_FOUND: 40403,
  INVOICE_NOT_FOUND: 40404,
  LOG_NOT_FOUND: 40405,
  RULE_NOT_FOUND: 40406,
  NOTIFICATION_NOT_FOUND: 40408,

  CONFLICT: 40901,
  EMAIL_ALREADY_INVITED: 40902,
  MEMBER_ALREADY_JOINED: 40903,
  KEY_NAME_TAKEN: 40904,
  ROUTING_WEIGHTS_INVALID: 40905,
  ROUTING_MODE_LOCKED: 40906,
  OAUTH_LINK_REQUIRED: 40907,
  ROUTING_FALLBACK_INVALID: 40908,
  OAUTH_IDENTITY_ALREADY_LINKED: 40909,
  OAUTH_PROVIDER_ALREADY_LINKED: 40910,
  LAST_LOGIN_METHOD: 40911,
  MFA_ALREADY_ENABLED: 40912,
  MFA_NOT_ENABLED: 40913,

  VALIDATION_FAILED: 42201,
  LIMIT_EXCEEDS_BUDGET: 42202,
  EXPORT_TYPE_UNSUPPORTED: 42203,
  INVITE_TOKEN_INVALID: 42204,
  REDIRECT_UNSAFE: 42205,
  VERIFICATION_CODE_INVALID: 42206,
  ENTERPRISE_INVITE_INVALID: 42207,

  RATE_LIMITED: 42901,
  EXPORT_LIMIT_REACHED: 42902,

  QUOTA_EXCEEDED: 40201,
  INSUFFICIENT_BALANCE: 40202,
  STRIPE_CHECKOUT_FAILED: 40203,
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
  [ErrorCode.EMAIL_ALREADY_EXISTS]: { zh: '邮箱已注册', en: 'Email already registered' },
  [ErrorCode.WEAK_PASSWORD]: {
    zh: '密码强度不足（至少 8 位含字母和数字）',
    en: 'Password too weak'
  },
  [ErrorCode.CONFIRM_TOKEN_INVALID]: {
    zh: '重置链接错误、已过期或已使用',
    en: 'Reset link invalid, expired, or already used'
  },
  [ErrorCode.MFA_CHALLENGE_INVALID]: {
    zh: '2FA 验证请求已过期，请重新登录',
    en: 'Two-factor verification expired. Sign in again.'
  },
  [ErrorCode.MFA_CODE_INVALID]: {
    zh: '身份验证器验证码或恢复码无效',
    en: 'Invalid authenticator or recovery code'
  },
  [ErrorCode.PERMISSION_DENIED]: { zh: '没有权限', en: 'Permission denied' },
  [ErrorCode.WORKSPACE_FORBIDDEN]: { zh: '无权访问该 workspace', en: 'Workspace access denied' },
  [ErrorCode.RESOURCE_NOT_FOUND]: { zh: '资源不存在', en: 'Not found' },
  [ErrorCode.CONFLICT]: { zh: '操作冲突', en: 'Conflict' },
  [ErrorCode.EMAIL_ALREADY_INVITED]: { zh: '该邮箱已被邀请', en: 'Email already invited' },
  [ErrorCode.MEMBER_ALREADY_JOINED]: { zh: '该成员已加入', en: 'Already a member' },
  [ErrorCode.KEY_NAME_TAKEN]: { zh: '密钥名称已被使用', en: 'Key name taken' },
  [ErrorCode.ROUTING_WEIGHTS_INVALID]: { zh: '权重合计必须为 100%', en: 'Weights must sum to 100' },
  [ErrorCode.OAUTH_LINK_REQUIRED]: {
    zh: '该邮箱已有账户，请先使用现有方式登录，再到账户安全页绑定此登录方式',
    en: 'An account already uses this email. Sign in first, then link this provider in Security.'
  },
  [ErrorCode.OAUTH_IDENTITY_ALREADY_LINKED]: {
    zh: '该登录身份已绑定其他账户',
    en: 'This sign-in identity is linked to another account'
  },
  [ErrorCode.OAUTH_PROVIDER_ALREADY_LINKED]: {
    zh: '当前账户已绑定该登录平台',
    en: 'This provider is already linked to the account'
  },
  [ErrorCode.LAST_LOGIN_METHOD]: {
    zh: '不能移除最后一种登录方式',
    en: 'The last sign-in method cannot be removed'
  },
  [ErrorCode.MFA_ALREADY_ENABLED]: {
    zh: '2FA 已经启用',
    en: 'Two-factor authentication is already enabled'
  },
  [ErrorCode.MFA_NOT_ENABLED]: {
    zh: '2FA 尚未启用',
    en: 'Two-factor authentication is not enabled'
  },
  [ErrorCode.VALIDATION_FAILED]: { zh: '参数校验失败', en: 'Validation failed' },
  [ErrorCode.VERIFICATION_CODE_INVALID]: {
    zh: '验证码错误、已过期或已使用',
    en: 'Verification code invalid, expired, or already used'
  },
  [ErrorCode.ENTERPRISE_INVITE_INVALID]: {
    zh: '激活信息不匹配。请确认邀请码和申请邮箱来自同一申请，并检查邀请码是否已使用或过期。',
    en: 'Activation details do not match. Confirm the invite code and application email belong to the same application, and check whether the invite was used or expired.'
  },
  [ErrorCode.INVITE_TOKEN_INVALID]: { zh: '邀请链接无效或已过期', en: 'Invite invalid or expired' },
  [ErrorCode.REDIRECT_UNSAFE]: { zh: '重定向地址不合法', en: 'Unsafe redirect' },
  [ErrorCode.RATE_LIMITED]: { zh: '操作过于频繁，请稍后再试', en: 'Rate limited, retry later' },
  [ErrorCode.EXPORT_LIMIT_REACHED]: { zh: '导出次数已达上限', en: 'Export limit reached' },
  [ErrorCode.QUOTA_EXCEEDED]: { zh: 'API Key 消耗超限', en: 'Quota exceeded' },
  [ErrorCode.INSUFFICIENT_BALANCE]: { zh: '账户余额不足', en: 'Insufficient balance' },
  [ErrorCode.STRIPE_CHECKOUT_FAILED]: { zh: '支付会话创建失败', en: 'Stripe checkout failed' },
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
