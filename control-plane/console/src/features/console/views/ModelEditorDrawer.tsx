import { useState, type FormEvent } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { X } from 'lucide-react'

import * as supply from '@/api/endpoints/workspaceSupply'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/forms'
import { Dropdown, Option } from '@/components/ui/select'
import { MessageBar, MessageBarBody } from '@/components/ui/display'
import { DrawerBody, DrawerFooter, DrawerHeader, DrawerHeaderTitle, OverlayDrawer } from '@/components/ui/dialog'
import { useI18n } from '@/i18n/I18nProvider'

import ContextWindowBar from './ContextWindowBar'
import ModalityCheckboxes from './ModalityCheckboxes'
import { normalizeModalities } from './modelModalities'

type Draft = Pick<supply.WorkspaceSupplyModel, 'id' | 'slug' | 'display_name' | 'employee_input_price' | 'employee_output_price' | 'employee_cached_input_price'> & { modalities: string[]; context_window: number; manufacturer: string }
const validPrice = (value: string) => /^\d+(\.\d+)?$/.test(value)

export default function ModelEditorDrawer({ model, onClose, onSaved }: { model?: supply.PlatformModel; onClose: () => void; onSaved: () => void }) {
  const { copy } = useI18n()
  const [draft, setDraft] = useState<Draft>(() => ({ id: model?.model_id ?? '', slug: model?.id ?? '', display_name: model?.display_name ?? '', context_window: model?.context_window ?? 0, employee_input_price: model?.employee_input_price ?? '', employee_output_price: model?.employee_output_price ?? '', employee_cached_input_price: model?.employee_cached_input_price ?? '', modalities: model ? normalizeModalities(model.modalities) : ['text'], manufacturer: model?.manufacturer ?? '' }))
  const [error, setError] = useState('')
  const manufacturersQuery = useQuery({
    queryKey: ['supply/manufacturers'],
    queryFn: ({ signal }) => supply.supplyManufacturers(signal)
  })
  // Keep an out-of-dictionary stored value selectable instead of silently
  // dropping it when the operator saves an unrelated field.
  const manufacturerOptions = [
    ...new Set(
      [
        ...(manufacturersQuery.data?.manufacturers ?? []).map(entry => entry.key),
        draft.manufacturer
      ].filter(Boolean)
    )
  ]
  // Success and failure toasts fire inside the endpoint wrapper.
  const save = useMutation({
    mutationFn: (value: Draft) => supply.workspaceSupplyUpsertModel(value),
    onSuccess: onSaved
  })
  const saving = save.isPending
  const submit = (event: FormEvent) => {
    event.preventDefault(); setError('')
    if (!draft.slug.trim() || !draft.display_name.trim() || draft.modalities.length === 0 || ![draft.employee_input_price, draft.employee_output_price, draft.employee_cached_input_price].every(validPrice)) {
      setError(copy('请填写稳定模型 ID、显示名称、至少一种模态和三项非负价格。', 'Enter a stable model ID, display name, at least one modality and three non-negative prices.'))
      return
    }
    save.mutate({ ...draft, slug: draft.slug.trim(), display_name: draft.display_name.trim(), manufacturer: draft.manufacturer.trim() })
  }
  return <>
    <OverlayDrawer open onOpenChange={(_, data) => !data.open && !saving && onClose()}>
    <DrawerHeader><div className="flex items-center justify-between gap-4"><DrawerHeaderTitle>{model ? copy('编辑模型展示名', 'Edit model display name') : copy('添加模型展示名', 'Add model display name')}</DrawerHeaderTitle><Button appearance="subtle" icon={<X />} aria-label={copy('关闭', 'Close')} onClick={onClose} disabled={saving} /></div></DrawerHeader>
    <form className="flex min-h-0 flex-1 flex-col" onSubmit={submit}><DrawerBody className="space-y-6">
      {error ? <MessageBar intent="error"><MessageBarBody>{error}</MessageBarBody></MessageBar> : null}
      <Field label={copy('模型 ID', 'Model ID')} required hint={copy('不含供应商前缀，创建后不可修改。', 'No provider prefix. It cannot be changed after creation.')}><Input value={draft.slug} disabled={Boolean(model) || saving} placeholder="model-id" onChange={(_, data) => setDraft({ ...draft, slug: data.value })} /></Field>
      <Field label={copy('显示名称', 'Display name')} required><Input value={draft.display_name} disabled={saving} onChange={(_, data) => setDraft({ ...draft, display_name: data.value })} /></Field>
      <Field label={copy('生产厂商', 'Manufacturer')} hint={copy('模型的原厂；留空表示未识别，手动选择后不会被自动推断覆盖。', "The model's original creator. Empty means unidentified; a manual choice is never overwritten by inference.")}>
        <Dropdown
          disabled={saving}
          value={draft.manufacturer}
          selectedOptions={draft.manufacturer ? [draft.manufacturer] : []}
          placeholder={copy('未识别', 'Unidentified')}
          onOptionSelect={(_, data) =>
            setDraft({ ...draft, manufacturer: data.optionValue === draft.manufacturer ? '' : data.optionValue ?? '' })
          }>
          <Option value="">{copy('未识别', 'Unidentified')}</Option>
          {manufacturerOptions.map(manufacturer => (
            <Option key={manufacturer} value={manufacturer}>{manufacturer}</Option>
          ))}
        </Dropdown>
      </Field>
      <Field label={copy('输入模态', 'Input modalities')} required hint={copy('至少选择一种；决定该模型可接收的内容类型。', 'Select at least one; this decides which content types the model accepts.')}><ModalityCheckboxes value={draft.modalities} copy={copy} onChange={modalities => setDraft({ ...draft, modalities })} /></Field>
      <Field label={copy('上下文窗口', 'Context window')}>
        <ContextWindowBar value={draft.context_window} disabled={saving} copy={copy} onChange={context_window => setDraft({ ...draft, context_window })} />
      </Field>
      <section className="border-t border-ui-border pt-5"><h3 className="text-sm font-semibold">{copy('调用价格', 'Calling prices')}</h3><p className="mb-4 mt-1 text-xs text-ui-muted-foreground">{copy('USD / 百万 Token', 'USD / million tokens')}</p><div className="grid gap-4 sm:grid-cols-3">{([['employee_input_price', copy('输入', 'Input')], ['employee_output_price', copy('输出', 'Output')], ['employee_cached_input_price', copy('缓存读取', 'Cache read')]] as const).map(([key, label]) => <Field key={key} label={label} required><Input inputMode="decimal" value={draft[key]} disabled={saving} placeholder="0.00" onChange={(_, data) => setDraft({ ...draft, [key]: data.value })} /></Field>)}</div></section>
    </DrawerBody><DrawerFooter className="border-t border-ui-border"><Button appearance="secondary" type="button" onClick={onClose} disabled={saving}>{copy('取消', 'Cancel')}</Button><Button appearance="primary" type="submit" disabled={saving}>{save.isPending ? copy('保存中…', 'Saving…') : copy('保存模型', 'Save model')}</Button></DrawerFooter></form>
    </OverlayDrawer>
  </>
}
