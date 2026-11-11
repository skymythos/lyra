import { useId } from 'react'
import { Checkbox } from '@/components/ui/forms'
import type { CopyFn } from '@/i18n/I18nProvider'

const PROTOCOLS = [
  'openai_chat_completions',
  'openai_responses',
  'openai_embeddings',
  'anthropic_messages',
  'gemini_generate_content',
  'openai_decisions',
  'typesafe_systemone'
]

export default function ProtocolExposureControl({
  value,
  onChange,
  disabled,
  copy
}: {
  value: string[] | null
  onChange: (value: string[] | null) => void
  disabled?: boolean
  copy: CopyFn
}) {
  const options = [...new Set([...PROTOCOLS, ...(value ?? [])])]
  const name = useId()
  return (
    <fieldset disabled={disabled} className="space-y-3">
      <legend className="text-sm font-medium">{copy('公开协议', 'Exposed protocols')}</legend>
      <p className="text-xs text-ui-muted-foreground">
        {copy(
          '显式配置的协议可使用受支持的转换；决策协议需显式公开并满足报价及上游条件。继承不包含决策协议。',
          'Explicit protocols can use supported conversions. Decision protocols require explicit exposure and eligible offers; inheritance excludes them.'
        )}
      </p>
      <label className="flex items-center gap-2 text-sm">
        <input type="radio" name={name} checked={value === null} onChange={() => onChange(null)} />
        {copy('继承可用上游协议', 'Inherit available upstream protocols')}
      </label>
      <label className="flex items-center gap-2 text-sm">
        <input
          type="radio"
          name={name}
          checked={value !== null}
          onChange={() => onChange(value ?? [])}
        />
        {copy('指定协议（不选择则全部禁用）', 'Select protocols (none disables all)')}
      </label>
      {value !== null ? (
        <div className="flex flex-wrap gap-x-4 gap-y-2">
          {options.map(protocol => (
            <Checkbox
              key={protocol}
              checked={value.includes(protocol)}
              label={protocol}
              onChange={(_, data) =>
                onChange(
                  data.checked === true
                    ? [...value.filter(item => item !== protocol), protocol]
                    : value.filter(item => item !== protocol)
                )
              }
            />
          ))}
        </div>
      ) : null}
    </fieldset>
  )
}
