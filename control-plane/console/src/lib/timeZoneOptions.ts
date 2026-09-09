import { isValidIanaTimeZone } from './timeZone'
import { IANA_TIME_ZONES } from './ianaTimeZones'

const COMMON_TIME_ZONES = [
  'Asia/Shanghai',
  'Asia/Hong_Kong',
  'Asia/Tokyo',
  'Asia/Seoul',
  'Asia/Singapore',
  'Asia/Bangkok',
  'Asia/Kolkata',
  'Asia/Dubai',
  'Europe/London',
  'Europe/Paris',
  'Europe/Berlin',
  'America/New_York',
  'America/Chicago',
  'America/Denver',
  'America/Los_Angeles',
  'America/Toronto',
  'America/Vancouver',
  'America/Sao_Paulo',
  'Australia/Sydney',
  'Pacific/Auckland',
  'UTC'
] as const

const cityNames: Record<string, [string, string]> = {
  'Asia/Shanghai': ['上海', 'Shanghai'],
  'Asia/Hong_Kong': ['香港', 'Hong Kong'],
  'Asia/Tokyo': ['东京', 'Tokyo'],
  'Asia/Seoul': ['首尔', 'Seoul'],
  'Asia/Singapore': ['新加坡', 'Singapore'],
  'Asia/Bangkok': ['曼谷', 'Bangkok'],
  'Asia/Kolkata': ['加尔各答', 'Kolkata'],
  'Asia/Dubai': ['迪拜', 'Dubai'],
  'Europe/London': ['伦敦', 'London'],
  'Europe/Paris': ['巴黎', 'Paris'],
  'Europe/Berlin': ['柏林', 'Berlin'],
  'America/New_York': ['纽约', 'New York'],
  'America/Chicago': ['芝加哥', 'Chicago'],
  'America/Denver': ['丹佛', 'Denver'],
  'America/Los_Angeles': ['洛杉矶', 'Los Angeles'],
  'America/Toronto': ['多伦多', 'Toronto'],
  'America/Vancouver': ['温哥华', 'Vancouver'],
  'America/Sao_Paulo': ['圣保罗', 'São Paulo'],
  'Australia/Sydney': ['悉尼', 'Sydney'],
  'Pacific/Auckland': ['奥克兰', 'Auckland'],
  UTC: ['协调世界时', 'UTC']
}

type IntlWithTimeZones = typeof Intl & {
  supportedValuesOf?: (key: 'timeZone') => string[]
}

export function getTimeZoneOptions(currentTimeZone?: string): string[] {
  const supported =
    (Intl as IntlWithTimeZones).supportedValuesOf?.('timeZone').filter(isValidIanaTimeZone) ??
    IANA_TIME_ZONES
  const all = new Set<string>(COMMON_TIME_ZONES)
  supported.forEach(timeZone => all.add(timeZone))
  if (currentTimeZone && isValidIanaTimeZone(currentTimeZone)) all.add(currentTimeZone)

  const commonOrder = new Map<string, number>(
    COMMON_TIME_ZONES.map((timeZone, index) => [timeZone, index])
  )
  return [...all].sort((left, right) => {
    const leftCommon = commonOrder.get(left)
    const rightCommon = commonOrder.get(right)
    if (leftCommon != null || rightCommon != null) {
      if (leftCommon == null) return 1
      if (rightCommon == null) return -1
      return leftCommon - rightCommon
    }
    return left.localeCompare(right)
  })
}

function getUtcOffset(timeZone: string, date: Date): string {
  const part = new Intl.DateTimeFormat('en-US', {
    timeZone,
    timeZoneName: 'longOffset'
  })
    .formatToParts(date)
    .find(item => item.type === 'timeZoneName')?.value

  if (!part || part === 'GMT') return 'UTC+00:00'
  return part.replace('GMT', 'UTC').replace('-', '−')
}

export function formatTimeZoneOption(
  timeZone: string,
  language: 'zh' | 'en',
  date = new Date()
): string {
  const fallbackCity = timeZone.split('/').at(-1)?.replaceAll('_', ' ') ?? timeZone
  const city = cityNames[timeZone]?.[language === 'zh' ? 0 : 1] ?? fallbackCity
  return `${city} · ${getUtcOffset(timeZone, date)} (${timeZone})`
}
