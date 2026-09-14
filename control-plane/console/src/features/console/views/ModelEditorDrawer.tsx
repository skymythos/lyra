import { useState, type FormEvent } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { X } from 'lucide-react'

import { apikeyList } from '@/api/endpoints/apikey'
import * as supply from '@/api/endpoints/workspaceSupply'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/forms'
import { MessageBar, MessageBarBody } from '@/components/ui/display'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { DialogDescription, DrawerBody, DrawerFooter, DrawerHeader, DrawerHeaderTitle, OverlayDrawer } from '@/components/ui/dialog'
import { useI18n } from '@/i18n/I18nProvider'

import ModalityCheckboxes from './ModalityCheckboxes'
import { normalizeModalities } from './modelModalities'

type Draft = Pick<supply.WorkspaceSupplyModel, 'id' | 'slug' | 'display_name' | 'employee_input_price' | 'employee_output_price' | 'employee_cached_input_price'> & { modalities: string[] }
const validPrice = (value: string) => /^\d+(\.\d+)?$/.test(value)

export default function ModelEditorDrawer({ model, onClose, onSaved }: { model?: supply.PlatformModel; onClose: () => void; onSaved: () => void }) {
  const { copy } = useI18n()
  const [draft, setDraft] = useState<Draft>(() => ({ id: model?.model_id ?? '', slug: model?.id ?? '', display_name: model?.display_name ?? '', employee_input_price: model?.employee_input_price ?? '', employee_output_price: model?.employee_output_price ?? '', employee_cached_input_price: model?.employee_cached_input_price ?? '', modalities: model ? normalizeModalities(model.modalities) : ['text'] }))
  const [error, setError] = useState('')
  const [opError, setOpError] = useState('')
  const [keyID, setKeyID] = useState('')
  const keys = useQuery({ queryKey: ['model-editor/api-keys'], queryFn: () => apikeyList({ page: 1, page_size: 100 }), enabled: Boolean(model) })
  const save = useMutation({ mutationFn: (value: Draft) => supply.workspaceSupplyUpsertModel(value), onSuccess: onSaved, onError: () => setOpError(copy('保存失败，请检查模型配置后重试。', 'Save failed. Check the model configuration and retry.')) })
  const reset = useMutation({ mutationFn: () => supply.workspaceSupplyResetModelAffinity({ key_id: keyID, model_id: model!.model_id }), onSuccess: () => setKeyID(''), onError: () => setOpError(copy('重置失败，请稍后重试。', 'Could not reset the assignment. Try again later.')) })
  const saving = save.isPending || reset.isPending
  const submit = (event: FormEvent) => {
    event.preventDefault(); setError('')
    if (!draft.slug.trim() || !draft.display_name.trim() || draft.modalities.length === 0 || ![draft.employee_input_price, draft.employee_output_price, draft.employee_cached_input_price].every(validPrice)) {
      setError(copy('请填写稳定模型 ID、显示名称、至少一种模态和三项非负价格。', 'Enter a stable model ID, display name, at least one modality and three non-negative prices.'))
      return
    }
    save.mutate({ ...draft, slug: draft.slug.trim(), display_name: draft.display_name.trim() })
  }
  return <>
    <OverlayDrawer open onOpenChange={(_, data) => !data.open && !saving && onClose()}>
    <DrawerHeader><div className="flex items-center justify-between gap-4"><DrawerHeaderTitle>{model ? copy('编辑模型展示名', 'Edit model display name') : copy('添加模型展示名', 'Add model display name')}</DrawerHeaderTitle><Button appearance="subtle" icon={<X />} aria-label={copy('关闭', 'Close')} onClick={onClose} disabled={saving} /></div><DialogDescription className="mt-2">{copy('模型 ID 是稳定调用 ID；供应商和上游模型在供应商页单独绑定。', 'The model ID is the stable calling ID. Providers and upstream models are bound separately on provider pages.')}</DialogDescription></DrawerHeader>
    <form className="flex min-h-0 flex-1 flex-col" onSubmit={submit}><DrawerBody className="space-y-6">
      {error ? <MessageBar intent="error"><MessageBarBody>{error}</MessageBarBody></MessageBar> : null}
      <Field label={copy('模型 ID', 'Model ID')} required hint={copy('不含供应商前缀，创建后不可修改。', 'No provider prefix. It cannot be changed after creation.')}><Input value={draft.slug} disabled={Boolean(model) || saving} placeholder="model-id" onChange={(_, data) => setDraft({ ...draft, slug: data.value })} /></Field>
      <Field label={copy('显示名称', 'Display name')} required><Input value={draft.display_name} disabled={saving} onChange={(_, data) => setDraft({ ...draft, display_name: data.value })} /></Field>
      <Field label={copy('输入模态', 'Input modalities')} required hint={copy('至少选择一种；决定该模型可接收的内容类型。', 'Select at least one; this decides which content types the model accepts.')}><ModalityCheckboxes value={draft.modalities} copy={copy} onChange={modalities => setDraft({ ...draft, modalities })} /></Field>
      <section className="border-t border-ui-border pt-5"><h3 className="text-sm font-semibold">{copy('调用价格', 'Calling prices')}</h3><p className="mb-4 mt-1 text-xs text-ui-muted-foreground">{copy('USD / 百万 Token，适用于所有供应商绑定。', 'USD / million tokens, applied to every provider binding.')}</p><div className="grid gap-4 sm:grid-cols-3">{([['employee_input_price', copy('输入', 'Input')], ['employee_output_price', copy('输出', 'Output')], ['employee_cached_input_price', copy('缓存读取', 'Cache read')]] as const).map(([key, label]) => <Field key={key} label={label} required><Input inputMode="decimal" value={draft[key]} disabled={saving} placeholder="0.00" onChange={(_, data) => setDraft({ ...draft, [key]: data.value })} /></Field>)}</div></section>
      {model ? <section className="border-t border-ui-border pt-5"><h3 className="text-sm font-semibold">{copy('重新分配', 'Reassign')}</h3><p className="mb-4 mt-1 text-xs text-ui-muted-foreground">{copy('为选定 API 密钥清除该模型的当前分配；下一次调用会重新选择可用供应商。', 'Clear this model assignment for a selected API key. Its next call selects an available provider again.')}</p><div className="flex flex-wrap items-end gap-3"><Field className="min-w-[220px] flex-1" label={copy('API 密钥', 'API key')}><select className="h-9 w-full rounded-ui-md border border-ui-input bg-ui-background px-3 text-sm" value={keyID} disabled={saving || keys.isLoading} onChange={event => setKeyID(event.target.value)}><option value="">{keys.isLoading ? copy('正在读取…', 'Loading…') : copy('选择 API 密钥', 'Select an API key')}</option>{keys.data?.items.filter(key => key.status === 'active').map(key => <option key={key.id} value={key.id}>{key.name} · {key.request_prefix}</option>)}</select></Field><Button appearance="secondary" type="button" disabled={!keyID || saving} onClick={() => { setError(''); reset.mutate() }}>{reset.isPending ? copy('重置中…', 'Resetting…') : copy('重新分配', 'Reassign')}</Button></div></section> : null}
    </DrawerBody><DrawerFooter className="border-t border-ui-border"><Button appearance="secondary" type="button" onClick={onClose} disabled={saving}>{copy('取消', 'Cancel')}</Button><Button appearance="primary" type="submit" disabled={saving}>{save.isPending ? copy('保存中…', 'Saving…') : copy('保存模型', 'Save model')}</Button></DrawerFooter></form>
    </OverlayDrawer>
    <ErrorDialog error={opError || null} onClose={() => setOpError('')} />
  </>
}
