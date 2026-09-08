import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'

import { formatUsd } from '@/lib/formatCurrency'

import {
  buildModelCostShareSegments,
  formatCostSharePercent,
  type ModelCostShareItem
} from './modelCostShare'

interface ModelCostShareBarsProps {
  items: ModelCostShareItem[]
  locale: 'zh' | 'en'
  totalCostUsd: number
}

export function ModelCostShareBars({ items, locale, totalCostUsd }: ModelCostShareBarsProps) {
  const otherLabel = locale === 'zh' ? '其他模型' : 'Other models'
  const segments = buildModelCostShareSegments(items, totalCostUsd, otherLabel)

  return (
    <div style={{ marginTop: 12, minWidth: 0 }}>
      <div
        style={{
          alignItems: 'baseline',
          display: 'flex',
          justifyContent: 'space-between',
          marginBottom: 12
        }}>
        <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
          {locale === 'zh' ? '总成本' : 'Total cost'}
        </Text>
        <Text
          size={300}
          weight="semibold"
          style={{ fontFamily: tokens.fontFamilyMonospace, fontVariantNumeric: 'tabular-nums' }}>
          {formatUsd(totalCostUsd)}
        </Text>
      </div>

      <div
        aria-label={
          locale === 'zh'
            ? `模型成本占比，总成本 ${formatUsd(totalCostUsd)}`
            : `Model cost share, total cost ${formatUsd(totalCostUsd)}`
        }
        role="list"
        style={{
          display: 'flex',
          flexDirection: 'column',
          gap: 10,
          maxHeight: 220,
          overflowY: 'auto',
          paddingInlineEnd: 8,
          scrollbarGutter: 'stable'
        }}
        tabIndex={0}>
        {segments.map(segment => {
          const percentage = formatCostSharePercent(segment.sharePercent)
          const accessibleLabel = `${segment.label}，${formatUsd(segment.costUsd)}，${percentage}`

          return (
            <div
              key={`${segment.isOther ? 'other' : 'model'}-${segment.label}`}
              aria-label={accessibleLabel}
              role="listitem"
              style={{ display: 'flex', flexDirection: 'column', gap: 5, minWidth: 0 }}>
              <div
                style={{
                  alignItems: 'baseline',
                  display: 'grid',
                  gap: 12,
                  gridTemplateColumns: 'minmax(0, 1fr) auto'
                }}>
                <div style={{ alignItems: 'baseline', display: 'flex', gap: 8, minWidth: 0 }}>
                  <Text
                    size={200}
                    title={segment.label}
                    style={{
                      color: tokens.colorNeutralForeground2,
                      minWidth: 0,
                      overflowWrap: 'anywhere'
                    }}>
                    {segment.label}
                  </Text>
                  <Text
                    size={100}
                    style={{
                      color: tokens.colorNeutralForeground3,
                      flexShrink: 0,
                      fontFamily: tokens.fontFamilyMonospace,
                      fontVariantNumeric: 'tabular-nums'
                    }}>
                    {formatUsd(segment.costUsd)}
                  </Text>
                </div>
                <Text
                  size={200}
                  weight="semibold"
                  style={{ flexShrink: 0, fontVariantNumeric: 'tabular-nums' }}>
                  {percentage}
                </Text>
              </div>

              <div
                aria-label={accessibleLabel}
                aria-valuemax={100}
                aria-valuemin={0}
                aria-valuenow={segment.sharePercent}
                aria-valuetext={percentage}
                role="progressbar"
                style={{
                  backgroundColor: tokens.colorNeutralBackground3,
                  borderRadius: tokens.borderRadiusCircular,
                  height: 8,
                  overflow: 'hidden',
                  width: '100%'
                }}>
                <div
                  aria-hidden="true"
                  style={{
                    backgroundColor: segment.isOther
                      ? tokens.colorNeutralForeground3
                      : tokens.colorBrandForeground1,
                    borderRadius: tokens.borderRadiusCircular,
                    height: '100%',
                    minWidth: segment.sharePercent > 0 ? 2 : 0,
                    width: `${Math.min(100, Math.max(0, segment.sharePercent))}%`
                  }}
                />
              </div>
            </div>
          )
        })}
      </div>
    </div>
  )
}
