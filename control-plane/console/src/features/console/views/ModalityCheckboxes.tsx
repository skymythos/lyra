import { Checkbox } from '@/components/ui/forms'
import type { CopyFn } from '@/i18n/I18nProvider'

import { MODEL_MODALITIES, MODALITY_LABEL } from './modelModalities'

export default function ModalityCheckboxes({
  value,
  copy,
  onChange
}: {
  value: string[]
  copy: CopyFn
  onChange: (modalities: string[]) => void
}) {
  return (
    <div className="flex flex-wrap gap-x-4 gap-y-2">
      {MODEL_MODALITIES.map(modality => (
        <Checkbox
          key={modality}
          checked={value.includes(modality)}
          onChange={(_, data) =>
            onChange(
              data.checked === true
                ? [...value.filter(item => item !== modality), modality]
                : value.filter(item => item !== modality)
            )
          }
          label={copy(...MODALITY_LABEL[modality])}
        />
      ))}
    </div>
  )
}
