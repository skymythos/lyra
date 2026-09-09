import { Check, ChevronDown, Copy } from 'lucide-react'
import { useId, useMemo, useState } from 'react'

import { Button } from '@/components/ui/button'
import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'

import type { ProviderUsage } from '@/api/types'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import { formatProviderUsageJson } from '@/lib/providerUsage'

const mono: React.CSSProperties = {
  fontFamily: 'var(--font-mono)',
  fontVariantNumeric: 'tabular-nums'
}

export function ProviderUsagePanel({
  exactJson,
  style,
  usage
}: {
  exactJson: string | null
  style?: React.CSSProperties
  usage: ProviderUsage | null
}) {
  const { copy } = useI18n()
  const contentId = useId()
  const [expanded, setExpanded] = useState(false)
  const [copyStatus, setCopyStatus] = useState<'idle' | 'copied' | 'failed'>('idle')
  const json = useMemo(
    () => (usage ? formatProviderUsageJson(usage, exactJson) : ''),
    [exactJson, usage]
  )
  const hasSnapshot = Boolean(usage)

  async function handleCopy() {
    if (!json) return
    const result = await copyTextToClipboard(json)

    setCopyStatus(result.ok ? 'copied' : 'failed')
    window.setTimeout(() => setCopyStatus('idle'), 1600)
  }

  return (
    <section
      aria-label={copy('模型厂商原始用量', 'Provider-native usage')}
      style={{
        marginTop: 20,
        overflow: 'hidden',
        border: `1px solid ${tokens.colorNeutralStroke2}`,
        borderRadius: tokens.borderRadiusMedium,
        background: tokens.colorNeutralBackground2,
        ...style
      }}>
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          flexWrap: 'wrap',
          gap: '10px 16px',
          padding: '12px 16px',
          borderBottom:
            expanded && hasSnapshot ? `1px solid ${tokens.colorNeutralStroke2}` : undefined
        }}>
        <div style={{ display: 'grid', minWidth: 220, flex: '1 1 280px', gap: 3 }}>
          <Text as="h3" size={300} weight="semibold" style={{ margin: 0 }}>
            {copy('模型厂商原始用量', 'Provider-native usage')}
          </Text>
          <Text as="p" size={200} style={{ margin: 0, color: tokens.colorNeutralForeground3 }}>
            {hasSnapshot
              ? copy('模型供应商返回的上游用量', 'Upstream usage returned by the model provider')
              : copy('本次请求没有上游用量信息', 'No upstream usage is available for this request')}
          </Text>
        </div>
        {hasSnapshot ? (
          <Button
            appearance="subtle"
            size="small"
            aria-expanded={expanded}
            aria-controls={contentId}
            icon={
              <ChevronDown
                size={16}
                style={{
                  transform: expanded ? 'rotate(180deg)' : undefined,
                  transition: 'transform 120ms ease'
                }}
              />
            }
            iconPosition="after"
            onClick={() => setExpanded(current => !current)}>
            {expanded ? copy('收起详情', 'Collapse') : copy('展开详情', 'Details')}
          </Button>
        ) : null}
      </div>

      {expanded && usage ? (
        <div id={contentId} style={{ display: 'grid', gap: 12, padding: 16 }}>
          <Text
            as="p"
            size={200}
            style={{
              margin: 0,
              color: tokens.colorNeutralForeground3,
              lineHeight: tokens.lineHeightBase300
            }}>
            {copy(
              '字段名称由模型供应商提供；费用以计费明细为准。',
              'Field names are provided by the model provider. Charges follow the billing breakdown.'
            )}
          </Text>

          <div
            aria-label={copy('原始用量 JSON 操作', 'Provider usage JSON actions')}
            style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-end' }}>
            <Button
              appearance="subtle"
              size="small"
              icon={copyStatus === 'copied' ? <Check size={14} /> : <Copy size={14} />}
              onClick={() => void handleCopy()}>
              {copyStatus === 'copied'
                ? copy('已复制', 'Copied')
                : copyStatus === 'failed'
                  ? copy('复制失败', 'Copy failed')
                  : copy('复制 JSON', 'Copy JSON')}
            </Button>
          </div>

          <pre
            style={{
              ...mono,
              maxHeight: 360,
              margin: 0,
              overflow: 'auto',
              border: `1px solid ${tokens.colorNeutralStroke2}`,
              borderRadius: tokens.borderRadiusMedium,
              background: tokens.colorNeutralBackground1,
              padding: 12,
              color: tokens.colorNeutralForeground1,
              fontSize: 12,
              lineHeight: 1.6,
              whiteSpace: 'pre'
            }}>
            {json}
          </pre>
        </div>
      ) : null}
    </section>
  )
}
