import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { lyraModels, setLyraModelStatus, upsertLyraModel, type LyraModel, type LyraModelInput, type LyraProtocol } from '@/api/endpoints/lyra'
import { workspaceSupplyModels, workspaceSupplyProviders } from '@/api/endpoints/workspaceSupply'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/forms'
import { MessageBar, MessageBarBody } from '@/components/ui/display'
import { ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { availableLyraModels } from './lyraModelAvailability'

const PROTOCOLS: { id: LyraProtocol; label: string }[] = [
  { id: 'openai_chat_completions', label: 'OpenAI Chat Completions' },
  { id: 'openai_responses', label: 'OpenAI Responses' },
  { id: 'anthropic_messages', label: 'Anthropic Messages' }
]
const selectClass = 'h-9 w-full rounded-ui-md border border-ui-input bg-ui-background px-3 text-sm text-ui-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ui-ring'
const blank = (): LyraModelInput => ({ slug: '', name: '', description: '', mode: 'composition', enabled: true, api_protocols: ['openai_chat_completions'], protocol_compositions: {}, router_models: {} })

export default function LyraModelsView() {
  const { copy } = useI18n()
  const client = useQueryClient()
  const [draft, setDraft] = useState<LyraModelInput | null>(null)
  const [editing, setEditing] = useState(false)
  const [error, setError] = useState('')
  const list = useQuery({ queryKey: ['lyra/models'], queryFn: ({ signal }) => lyraModels(signal) })
  const models = useQuery({ queryKey: ['supply/models'], queryFn: ({ signal }) => workspaceSupplyModels(signal) })
  const providers = useQuery({ queryKey: ['supply/providers'], queryFn: ({ signal }) => workspaceSupplyProviders(signal) })
  const refresh = async () => { await Promise.all(['lyra/models', 'chat/model-list', 'platform/models'].map(key => client.invalidateQueries({ queryKey: [key] }))) }
  const save = useMutation({ mutationFn: upsertLyraModel, onSuccess: async () => { setDraft(null); setError(''); await refresh() }, onError: e => setError(e instanceof Error ? e.message : copy('保存失败。', 'Save failed.')) })
  const status = useMutation({ mutationFn: ({ slug, enabled }: { slug: string; enabled: boolean }) => setLyraModelStatus(slug, enabled), onSuccess: refresh, onError: e => setError(e instanceof Error ? e.message : copy('更新状态失败。', 'Status update failed.')) })
  const startEdit = (model: LyraModel) => {
    setError(''); setEditing(true)
    setDraft({ slug: model.slug, name: model.name, description: model.description, mode: model.mode, enabled: model.enabled, api_protocols: model.api_protocols, protocol_compositions: model.protocol_compositions ?? {}, router_models: model.router_models ?? {} })
  }
  const available = (protocol: LyraProtocol) => availableLyraModels(models.data?.items ?? [], providers.data?.items ?? [], protocol)
  const submit = (event: FormEvent) => {
    event.preventDefault()
    if (!draft) return
    if (!draft.slug.trim() || !draft.name.trim() || !draft.api_protocols.length) { setError(copy('请填写模型 ID、名称并至少选择一种协议。', 'Enter a model ID and name and select at least one protocol.')); return }
    for (const protocol of draft.api_protocols) {
      const valid = new Set(available(protocol).map(model => model.slug))
      const composition = draft.protocol_compositions?.[protocol]
      if (draft.mode === 'composition' && (!composition || !valid.has(composition.synthesizer_model) || composition.candidate_models.length > 4 || composition.candidate_models.some(id => !valid.has(id)))) { setError(copy('请为每种接口选择可用的综合模型和最多四个候选模型。', 'Select an available synthesizer and up to four candidates for each API.')); return }
      if (draft.mode === 'auto' && !valid.has(draft.router_models?.[protocol] ?? '')) { setError(copy('请为每种接口选择可用的路由模型。', 'Select an available router model for each API.')); return }
    }
    setError('')
    save.mutate({ ...draft, slug: draft.slug.trim(), name: draft.name.trim(), description: draft.description.trim(), protocol_compositions: draft.mode === 'composition' ? Object.fromEntries(draft.api_protocols.map(p => [p, draft.protocol_compositions?.[p]])) : {}, router_models: draft.mode === 'auto' ? Object.fromEntries(draft.api_protocols.map(p => [p, draft.router_models?.[p]])) : {} })
  }
  const loading = list.isLoading || models.isLoading || providers.isLoading
  const failed = list.isError || models.isError || providers.isError
  return <ConsoleSection fillViewport><div className="mx-auto w-full max-w-[1200px] px-2 py-4 lg:px-6 lg:py-10">
    <div className="mb-8 flex flex-wrap items-end justify-between gap-4"><div><h1 className="text-3xl font-bold text-ui-foreground">{copy('Lyra 模型', 'Lyra models')}</h1><p className="mt-2 text-sm text-ui-muted-foreground">{copy('组合现有模型，或让 Auto 为请求选择模型。', 'Combine existing models or let Auto select a model for each request.')}</p></div>{!draft && <Button appearance="primary" icon={<Plus />} onClick={() => { setEditing(false); setError(''); setDraft(blank()) }}>{copy('创建 Lyra 模型', 'Create Lyra model')}</Button>}</div>
    {error && <MessageBar intent="error"><MessageBarBody>{error}</MessageBarBody></MessageBar>}
    {loading ? <p className="mt-6">{copy('加载中…', 'Loading…')}</p> : failed ? <div className="mt-6"><MessageBar intent="error"><MessageBarBody>{copy('无法加载模型或供给。', 'Unable to load models or supply.')} <Button appearance="subtle" onClick={() => { void list.refetch(); void models.refetch(); void providers.refetch() }}>{copy('重试', 'Retry')}</Button></MessageBarBody></MessageBar></div> : draft ? <form onSubmit={submit} className="mt-6 max-w-3xl space-y-6">
      <h2 className="text-xl font-semibold">{editing ? copy('编辑模型', 'Edit model') : copy('创建模型', 'Create model')}</h2>
      <Field label={copy('模型 ID', 'Model ID')} required hint={copy('调用时使用 lyra/ 前缀；创建后不可更改。', 'The invocation ID uses the lyra/ prefix and cannot be changed after creation.')}><Input value={draft.slug} disabled={editing || save.isPending} placeholder="my-model" onChange={(_, data) => setDraft({ ...draft, slug: data.value })} /></Field>
      <Field label={copy('名称', 'Name')} required><Input value={draft.name} disabled={save.isPending} onChange={(_, data) => setDraft({ ...draft, name: data.value })} /></Field>
      <Field label={copy('描述', 'Description')}><Input value={draft.description} disabled={save.isPending} onChange={(_, data) => setDraft({ ...draft, description: data.value })} /></Field>
      <fieldset disabled={save.isPending} className="space-y-3"><legend className="mb-2 text-sm font-medium">{copy('工作方式', 'Mode')}</legend><label className="mr-6 inline-flex items-center gap-2"><input type="radio" name="mode" checked={draft.mode === 'composition'} onChange={() => setDraft({ ...draft, mode: 'composition' })} />{copy('组合', 'Composition')}</label><label className="inline-flex items-center gap-2"><input type="radio" name="mode" checked={draft.mode === 'auto'} onChange={() => setDraft({ ...draft, mode: 'auto' })} />Auto</label><p className="text-sm text-ui-muted-foreground">{draft.mode === 'composition' ? copy('候选模型并行处理，综合模型生成最终回答。', 'Candidates work in parallel and the synthesizer produces the final answer.') : copy('路由模型从保存时的可用供给模型中选择；新增供给后请重新保存。', 'The router chooses from supply models available when saved. Save again after adding supply.')}</p></fieldset>
      <fieldset disabled={save.isPending} className="space-y-3"><legend className="mb-2 text-sm font-medium">{copy('支持的接口', 'Supported APIs')}</legend>{PROTOCOLS.map(({ id, label }) => <label key={id} className="mr-5 inline-flex items-center gap-2"><input type="checkbox" checked={draft.api_protocols.includes(id)} onChange={event => setDraft({ ...draft, api_protocols: event.target.checked ? [...draft.api_protocols, id] : draft.api_protocols.filter(p => p !== id) })} />{label}</label>)}</fieldset>
      {PROTOCOLS.filter(p => draft.api_protocols.includes(p.id)).map(({ id, label }) => {
        const choices = available(id)
        const current = draft.protocol_compositions?.[id] ?? { candidate_models: [], synthesizer_model: '' }
        const setComposition = (value: typeof current) => setDraft({ ...draft, protocol_compositions: { ...draft.protocol_compositions, [id]: value } })
        return <section key={id} className="space-y-4 border-t border-ui-border pt-5"><h3 className="font-semibold">{label}</h3>{!choices.length && <p className="text-sm text-ui-muted-foreground">{copy('没有支持此接口的可用供给模型。请先配置供应商和模型。', 'No available supply models support this API. Configure a provider and model first.')}</p>}
          {draft.mode === 'auto' ? <label className="block space-y-2 text-sm"><span>{copy('路由模型', 'Router model')}</span><select className={selectClass} value={draft.router_models?.[id] ?? ''} onChange={event => setDraft({ ...draft, router_models: { ...draft.router_models, [id]: event.target.value } })}><option value="">{copy('选择模型', 'Select a model')}</option>{choices.map(model => <option key={model.slug} value={model.slug}>{model.display_name || model.slug} ({model.slug})</option>)}</select></label> : <><label className="block space-y-2 text-sm"><span>{copy('综合模型', 'Synthesizer')}</span><select className={selectClass} value={current.synthesizer_model} onChange={event => setComposition({ ...current, synthesizer_model: event.target.value })}><option value="">{copy('选择模型', 'Select a model')}</option>{choices.map(model => <option key={model.slug} value={model.slug}>{model.display_name || model.slug} ({model.slug})</option>)}</select></label><fieldset className="space-y-2"><legend className="mb-2 text-sm">{copy('候选模型（最多四个，可不选）', 'Candidate models (up to four, optional)')}</legend>{choices.map(model => <label key={model.slug} className="flex items-center gap-2 text-sm"><input type="checkbox" checked={current.candidate_models.includes(model.slug)} disabled={!current.candidate_models.includes(model.slug) && current.candidate_models.length >= 4} onChange={event => setComposition({ ...current, candidate_models: event.target.checked ? [...current.candidate_models, model.slug] : current.candidate_models.filter(v => v !== model.slug) })} />{model.display_name || model.slug} <span className="text-ui-muted-foreground">{model.slug}</span></label>)}</fieldset></>}
        </section>
      })}
      <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={draft.enabled} onChange={event => setDraft({ ...draft, enabled: event.target.checked })} />{copy('启用模型', 'Enable model')}</label>
      <div className="flex gap-3 border-t border-ui-border pt-5"><Button type="submit" appearance="primary" disabled={save.isPending}>{save.isPending ? copy('保存中…', 'Saving…') : copy('保存模型', 'Save model')}</Button><Button type="button" appearance="secondary" disabled={save.isPending} onClick={() => { setDraft(null); setError('') }}>{copy('取消', 'Cancel')}</Button></div>
    </form> : <div className="mt-6 overflow-x-auto"><table className="w-full min-w-[600px] border-collapse text-left text-sm"><thead><tr className="border-b border-ui-border text-ui-muted-foreground"><th className="py-3">{copy('名称 / ID', 'Name / ID')}</th><th>{copy('模式', 'Mode')}</th><th>{copy('状态', 'Status')}</th><th>{copy('操作', 'Actions')}</th></tr></thead><tbody>{list.data?.items.map(model => <tr key={model.slug} className="border-b border-ui-border"><td className="py-4"><div className="font-medium">{model.name}</div><div className="text-ui-muted-foreground">{model.slug}</div></td><td>{model.mode === 'auto' ? 'Auto' : copy('组合', 'Composition')}</td><td>{model.enabled ? copy('已启用', 'Enabled') : copy('已停用', 'Disabled')}</td><td><div className="flex gap-2"><Button appearance="subtle" onClick={() => startEdit(model)}>{copy('编辑', 'Edit')}</Button><Button appearance="subtle" disabled={status.isPending} onClick={() => status.mutate({ slug: model.slug, enabled: !model.enabled })}>{model.enabled ? copy('停用', 'Disable') : copy('启用', 'Enable')}</Button></div></td></tr>)}</tbody></table>{!list.data?.items.length && <p className="py-8 text-sm text-ui-muted-foreground">{copy('还没有 Lyra 模型。创建一个模型以开始使用。', 'No Lyra models yet. Create one to get started.')}</p>}</div>}
  </div></ConsoleSection>
}
