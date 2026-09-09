import type { ReactNode } from 'react'

import './ConsolePanel.css'
import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'

interface KpiCardProps {
  label: ReactNode
  value: ReactNode
  hint?: ReactNode
  tone?: 'default' | 'warn' | 'danger' | 'success'
}

const TONE_STROKE: Record<NonNullable<KpiCardProps['tone']>, string | undefined> = {
  default: undefined,
  success: tokens.colorStatusSuccessBorder1,
  warn: tokens.colorStatusWarningBorder1,
  danger: tokens.colorStatusDangerBorder1
}

export function KpiCard({ label, value, hint, tone = 'default' }: KpiCardProps) {
  const stroke = TONE_STROKE[tone]
  return (
    <div className="workspace-metric">
      <Text
        className="locale-uppercase workspace-metric__label"
        size={100}
        weight="semibold"
        style={{
          letterSpacing: '0.16em',
          textTransform: 'uppercase',
          color: tokens.colorNeutralForeground3
        }}>
        {stroke ? <span aria-hidden="true" className="workspace-metric__status" style={{ color: stroke }} /> : null}
        {label}
      </Text>
      <Text
        as="p"
        size={700}
        weight="semibold"
        style={{
          margin: 0,
          fontVariantNumeric: 'tabular-nums',
          color: tokens.colorNeutralForeground1
        }}>
        {value}
      </Text>
      {hint ? (
        <Text size={200} style={{ color: tokens.colorNeutralForeground4 }}>
          {hint}
        </Text>
      ) : null}
    </div>
  )
}
