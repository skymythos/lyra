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
import { decisionModelIssue, flatRetailClearIssue, isSupplyPrice } from './decisionValidation'
import ModalityCheckboxes from './ModalityCheckboxes'
import ProtocolExposureControl from './ProtocolExposureControl'
import { normalizeModalities } from './modelModalities'
import { cacheWriteTtls, ttlRetailClearUnsafe, type TtlRetailPrices } from './cacheWriteTtl'

type Draft = Pick<supply.WorkspaceSupplyModel, 'id' | 'slug' | 'display_name' | 'employee_input_price' | 'employee_output_price' | 'employee_cached_input_price'> & { modalities: string[]; context_window: number; manufacturer: string }
const validPrice = isSupplyPrice

export default function ModelEditorDrawer({ model, onClose, onSaved }: { model?: supply.PlatformModel; onClose: () => void; onSaved: () => void }) {
  const { copy } = useI18n()
  const [draft, setDraft] = useState<Draft>(() => ({ id: model?.model_id ?? '', slug: model?.id ?? '', display_name: model?.display_name ?? '', context_window: model?.context_window ?? 0, employee_input_price: model?.employee_input_price ?? '', employee_output_price: model?.employee_output_price ?? '', employee_cached_input_price: model?.employee_cached_input_price ?? '', modalities: model ? normalizeModalities(model.modalities) : ['text'], manufacturer: model?.manufacturer ?? '' }))
  const [error, setError] = useState('')
  const [flatWriteDraft, setFlatWriteDraft] = useState<string | null | undefined>(undefined)
  const [ttlDraft, setTtlDraft] = useState<TtlRetailPrices>({})
  const [writeDraft, setWriteDraft] = useState<string | null | undefined>(undefined)
  const [protocolDraft, setProtocolDraft] = useState<string[] | null | undefined>(undefined)
  const supplyModelsQuery = useQuery({
    queryKey: ['supply/models', 'protocol-exposure'],
    queryFn: ({ signal }) => supply.workspaceSupplyModels(signal),
    enabled: Boolean(model)
  })
  const managedModel = supplyModelsQuery.data?.items.find(item => item.id === model?.model_id)
  const protocolAvailable = !model || (managedModel !== undefined && 'exposed_protocols' in managedModel)
  const flatWriteAvailable = !model || (managedModel !== undefined && 'employee_cache_write_flat_price' in managedModel)
  const flatWriteValue = flatWriteDraft !== undefined ? flatWriteDraft : managedModel?.employee_cache_write_flat_price ?? null
  const writeAvailable = !model || (managedModel !== undefined && 'employee_cache_write_price' in managedModel)
  const writeValue = writeDraft !== undefined ? writeDraft : managedModel?.employee_cache_write_price ?? null
  const protocolValue = protocolDraft !== undefined ? protocolDraft : managedModel?.exposed_protocols ?? null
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
    if (model && (!managedModel || !Array.isArray(managedModel.offers))) {
      setError(copy('未读取模型报价，无法安全校验。', 'Model offers were not loaded; validation cannot be completed.'))
      return
    }
    const issue = managedModel && decisionModelIssue({offers:managedModel.offers,modalities:draft.modalities,outputPrice:draft.employee_output_price,cacheWritePrice:writeValue})
    if (issue) {
      setError(issue === 'text' ? copy('已有决策报价的模型必须支持文本。', 'Models with decision offers must support text.') : issue === 'output' ? copy('已有决策报价的模型零售输出价必须为零。', 'Models with decision offers require zero retail output price.') : copy('已有 OpenAI Decisions 报价，必须设置零售缓存写入价。', 'OpenAI Decisions offers require a retail cache-write price.'))
      return
    }
    const flatClearIssue = managedModel && flatRetailClearIssue(managedModel.offers, flatWriteDraft)
    if (flatClearIssue) {
      setError(flatClearIssue === 'required' ? copy('已有统一单价报价，不能清空文本缓存写入零售价；0 有效。请先关闭相关报价的统一单价。', 'A flat-priced offer requires a text cache-write retail price; 0 is valid. Disable flat pricing on the affected offers before clearing it.') : copy('报价计价合同未加载，无法安全清空文本缓存写入零售价。', 'Offer pricing contracts were not loaded; the text cache-write retail price cannot be cleared safely.'))
      return
    }
    for (const ttl of cacheWriteTtls) {
      const price = ttlDraft[`employee_cache_write_${ttl}_price`]
      if (price != null && !validPrice(price)) { setError(copy('分档缓存写价格式无效。', 'Invalid tiered cache-write price.')); return }
      if (price === null && managedModel && ttlRetailClearUnsafe(managedModel.offers, ttl)) { setError(copy('已有分档报价或报价合同未知，无法清空该零售价。', 'An active tiered offer or unknown contract prevents clearing this retail price.')); return }
    }
    if (flatWriteDraft != null && !validPrice(flatWriteDraft)) {
      setError(copy('文本缓存写价格式无效。', 'Invalid text cache-write price.'))
      return
    }
    if (writeDraft != null && !validPrice(writeDraft)) {
      setError(copy('缓存写入价格必须为非负十进制，且不能有多余前导零。', 'Cache-write price must be a non-negative decimal without leading zeros.'))
      return
    }
    save.mutate({ ...draft, ...ttlDraft, ...(flatWriteDraft !== undefined ? { employee_cache_write_flat_price: flatWriteDraft } : {}), ...(writeDraft !== undefined ? { employee_cache_write_price: writeDraft } : {}), ...(protocolDraft !== undefined ? { exposed_protocols: protocolDraft } : {}), slug: draft.slug.trim(), display_name: draft.display_name.trim(), manufacturer: draft.manufacturer.trim() })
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
      {protocolAvailable ? <ProtocolExposureControl value={protocolValue} disabled={saving} copy={copy} onChange={setProtocolDraft} /> : <p className="text-sm text-ui-muted-foreground">{supplyModelsQuery.isLoading ? copy('正在读取协议配置…', 'Loading protocol configuration…') : copy('无法读取协议配置；保存其他字段不会更改协议。', 'Protocol configuration is unavailable; saving other fields will not change it.')}</p>}
      <Field label={copy('上下文窗口', 'Context window')}>
        <ContextWindowBar value={draft.context_window} disabled={saving} copy={copy} onChange={context_window => setDraft({ ...draft, context_window })} />
      </Field>
      <section className="border-t border-ui-border pt-5"><h3 className="text-sm font-semibold">{copy('调用价格', 'Calling prices')}</h3><p className="mb-4 mt-1 text-xs text-ui-muted-foreground">{copy('USD / 百万 Token', 'USD / million tokens')}</p><div className="grid gap-4 sm:grid-cols-3">{([['employee_input_price', copy('输入', 'Input')], ['employee_output_price', copy('输出', 'Output')], ['employee_cached_input_price', copy('缓存读取', 'Cache read')]] as const).map(([key, label]) => <Field key={key} label={label} required><Input inputMode="decimal" value={draft[key]} disabled={saving} placeholder="0.00" onChange={(_, data) => setDraft({ ...draft, [key]: data.value })} /></Field>)}</div></section>
      <Field label={copy('30 分钟缓存写入零售价 USD/M', '30-minute cache-write retail price USD/M')} hint={writeAvailable ? copy('留空表示未设置，0 表示免费。', 'Blank means unset; 0 means free.') : copy('未读取缓存写入价格；保存不会更改该字段。', 'Cache-write price unavailable; saving will not change it.')}><Input inputMode="decimal" disabled={saving || !writeAvailable} value={writeValue ?? ''} onChange={(_, data) => setWriteDraft(data.value === '' ? null : data.value)} /></Field>
      <Field label={copy('文本缓存写入零售价 USD/M', 'Text cache-write retail price USD/M')} hint={flatWriteAvailable ? copy('留空未配置；0 表示免费。所有写入不区分 TTL 使用同一单价。', 'Blank is unset; 0 is free. All cache writes use the same price regardless of TTL.') : copy('价格未加载，不能编辑。', 'Price not loaded; editing unavailable.')}><Input inputMode="decimal" disabled={saving || !flatWriteAvailable} value={flatWriteValue ?? ''} onChange={(_,data)=>setFlatWriteDraft(data.value === '' ? null : data.value)} /></Field>
      {cacheWriteTtls.map(ttl => {
        const key = `employee_cache_write_${ttl}_price` as const
        const available = !model || (managedModel !== undefined && key in managedModel)
        return <Field key={ttl} label={copy(`缓存写入 ${ttl} 零售价 USD/M`, `Cache-write ${ttl} retail price USD/M`)} hint={available ? copy('留空未配置；0 有效。', 'Blank is unset; 0 is valid.') : copy('价格未加载，不能编辑。', 'Price not loaded; editing unavailable.')}><Input inputMode="decimal" disabled={saving || !available} value={ttlDraft[key] !== undefined ? ttlDraft[key] ?? '' : managedModel?.[key] ?? ''} onChange={(_, data) => setTtlDraft(previous => ({...previous, [key]: data.value === '' ? null : data.value}))} /></Field>
      })}
    </DrawerBody><DrawerFooter className="border-t border-ui-border"><Button appearance="secondary" type="button" onClick={onClose} disabled={saving}>{copy('取消', 'Cancel')}</Button><Button appearance="primary" type="submit" disabled={saving}>{save.isPending ? copy('保存中…', 'Saving…') : copy('保存模型', 'Save model')}</Button></DrawerFooter></form>
    </OverlayDrawer>
  </>
}
