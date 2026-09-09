export type LocalizedCopy = (zh: string, en: string) => string

export function scorePassword(password: string): number {
  if (!password) return 0
  let score = 0
  if (password.length >= 8) score++
  if (/[a-z]/.test(password) && /[A-Z]/.test(password)) score++
  if (/\d/.test(password)) score++
  if (/[^A-Za-z0-9]/.test(password)) score++
  return Math.min(score, 4)
}

export function passwordStrengthLabels(copy: LocalizedCopy): string[] {
  return [
    copy('太短', 'Too short'),
    copy('较弱', 'Weak'),
    copy('中等', 'Okay'),
    copy('较强', 'Strong'),
    copy('很强', 'Excellent')
  ]
}
