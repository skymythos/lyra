import { ErrorCode, errorMessage } from '../api/errors'
import type { Locale } from '../i18n/locale'
import type { OAuthFlow } from './oauthFlow'

type OAuthCallbackContext = Pick<OAuthFlow, 'intent' | 'provider'>

const PROVIDER_NAMES: Record<OAuthCallbackContext['provider'], string> = {
  google: 'Google',
  github: 'GitHub'
}

export function oauthCallbackErrorMessage(
  code: number,
  locale: Locale,
  context: OAuthCallbackContext | null
): string {
  if (code !== ErrorCode.INVALID_CREDENTIALS) {
    return errorMessage(code, locale === 'zh' ? 'zh-CN' : 'en-US')
  }

  if (!context) {
    return locale === 'zh'
      ? '第三方身份验证失败，请重新发起登录。'
      : 'OAuth verification failed. Please start sign-in again.'
  }

  const provider = PROVIDER_NAMES[context.provider]
  if (locale === 'zh') {
    const action = context.intent === 'link' ? '账户关联' : '登录'
    return `${provider} 身份验证失败，请重新发起${action}。`
  }

  const action = context.intent === 'link' ? 'account linking' : 'sign-in'
  return `${provider} verification failed. Please start ${action} again.`
}
