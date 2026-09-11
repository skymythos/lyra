import { useState, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  Check,
  Copy,
  Pencil,
  Plus,
  RotateCcw,
  Search
} from 'lucide-react'

import { platformModels, type PlatformModel } from '@/api/endpoints/workspaceSupply'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/forms'
import { MessageBar, MessageBarBody } from '@/components/ui/display'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { usePlatform } from '@/state/PlatformContext'
import {
  filterCatalog,
  priceLabel,
  protocolNames,
  type CatalogSort,
  type PriceKey
} from './platformModelCatalog'
import ModelEditorDrawer from './ModelEditorDrawer'

export default function PlatformModelsView() {
  const { copy } = useI18n()
  const { isAdmin } = usePlatform()
  const client = useQueryClient()
  const [editing, setEditing] = useState<PlatformModel | 'new' | null>(null)
  const [search, setSearch] = useState('')
  const [providers, setProviders] = useState<string[]>([])
  const [protocols, setProtocols] = useState<string[]>([])
  const [minInput, setMinInput] = useState(0)
  const [sort, setSort] = useState<CatalogSort>('id')
  const [descending, setDescending] = useState(false)
  const [copied, setCopied] = useState('')
  const [copyError, setCopyError] = useState(false)
  const query = useQuery({
    queryKey: ['platform/models'],
    queryFn: ({ signal }) => platformModels(signal)
  })
  const models = query.data?.items ?? []
  const providerOptions = [
    ...new Map(models.flatMap(model => model.providers.map(provider => [provider.id, provider.name]))).entries()
  ]
  const protocolOptions = [...new Set(models.flatMap(model => model.protocols))]
  const visible = filterCatalog(models, {
    search,
    providers,
    protocols,
    minInput,
    sort,
    descending
  })
  const toggle = (values: string[], value: string) =>
    values.includes(value) ? values.filter(v => v !== value) : [...values, value]
  const reset = () => {
    setSearch('')
    setProviders([])
    setProtocols([])
    setMinInput(0)
  }
  const changeSort = (next: CatalogSort) => {
    setDescending(sort === next ? !descending : false)
    setSort(next)
  }
  const sortIcon = (key: CatalogSort) =>
    sort === key ? (
      descending ? (
        <ArrowDown size={13} />
      ) : (
        <ArrowUp size={13} />
      )
    ) : (
      <ArrowUpDown size={13} className="opacity-40" />
    )
  const prices: { key: PriceKey; label: string }[] = [
    { key: 'employee_input_price', label: copy('输入', 'Input') },
    { key: 'employee_output_price', label: copy('输出', 'Output') },
    { key: 'employee_cached_input_price', label: copy('缓存读取', 'Cache read') }
  ]

  return (
    <>
      <ConsolePageHeader
        title={copy('模型目录', 'Model catalog')}
        actions={
          isAdmin ? (
            <Button appearance="primary" icon={<Plus />} onClick={() => setEditing('new')}>
              {copy('添加逻辑模型', 'Add logical model')}
            </Button>
          ) : undefined
        }
      />
      <ConsoleSection fillViewport>
        <div className="mx-auto w-full max-w-[1440px] py-2 lg:py-5">
          <p className="mb-8 text-sm leading-6 text-ui-muted-foreground">
              {copy('每行一个稳定逻辑模型 ID；调用价格在此统一配置，供应商绑定在供应商页管理。', 'One stable logical model ID per row. Configure calling prices here and provider bindings on provider pages.')}
          </p>
          <div className="grid min-w-0 gap-8 lg:grid-cols-[176px_minmax(0,1fr)]">
            <aside
              aria-label={copy('模型筛选', 'Model filters')}
              className="grid content-start gap-6 border-b border-ui-border pb-6 sm:grid-cols-3 lg:grid-cols-1 lg:border-b-0 lg:border-r lg:pb-0 lg:pr-6">
              <FilterGroup title={copy('供应商', 'Providers')}>
                {providerOptions.length ? (
                  providerOptions.map(([id, name]) => (
                    <FilterChip
                      key={id}
                      selected={providers.includes(id)}
                      onClick={() => setProviders(toggle(providers, id))}>
                      {name}
                    </FilterChip>
                  ))
                ) : (
                  <span className="text-xs text-ui-muted-foreground">
                    {copy('暂无供应商', 'No providers')}
                  </span>
                )}
              </FilterGroup>
              <FilterGroup title={copy('API 协议', 'API protocols')}>
                {protocolOptions.map(protocol => (
                  <FilterChip
                    key={protocol}
                    selected={protocols.includes(protocol)}
                    onClick={() => setProtocols(toggle(protocols, protocol))}>
                    {protocolNames[protocol] ?? protocol}
                  </FilterChip>
                ))}
              </FilterGroup>
              <FilterGroup title={copy('输入容量', 'Input capacity')}>
                {[0, 16000, 64000, 128000, 256000, 1000000].map(value => <FilterChip key={value} selected={minInput === value} onClick={() => setMinInput(value)}>{value === 0 ? copy('不限', 'Any') : value === 1000000 ? '1M+' : `${value / 1000}K+`}</FilterChip>)}
              </FilterGroup>
              <div>
                <Button appearance="subtle" size="small" icon={<RotateCcw />} onClick={reset}>
                  {copy('重置筛选', 'Reset filters')}
                </Button>
              </div>
            </aside>
            <div className="min-w-0">
              <div className="mb-6 flex flex-wrap items-center gap-4">
                <Input
                  aria-label={copy('搜索模型', 'Search models')}
                  placeholder={copy(
                    '搜索逻辑模型 ID、名称、供应商或协议…',
                    'Search logical model ID, name, provider or protocol…'
                  )}
                  contentBefore={<Search size={16} />}
                  value={search}
                  onChange={(_, data) => setSearch(data.value)}
                  className="min-w-[180px] flex-1"
                />
                <span className="shrink-0 text-xs text-ui-muted-foreground" role="status">
                  {copy(
                    `${visible.length} 个模型 · USD / 百万 Token`,
                    `${visible.length} models · USD / million tokens`
                  )}
                </span>
              </div>
              {query.isError ? (
                <MessageBar intent="error">
                  <MessageBarBody>
                    {copy('模型目录暂不可用。', 'The model catalog is unavailable.')}{' '}
                    <Button size="small" appearance="subtle" onClick={() => void query.refetch()}>
                      {copy('重试', 'Retry')}
                    </Button>
                  </MessageBarBody>
                </MessageBar>
              ) : null}
              {copyError ? (
                <p role="alert" className="mb-3 text-sm text-ui-destructive">
                  {copy(
                    '复制失败，请手动选择模型 ID。',
                    'Copy failed. Select the model ID manually.'
                  )}
                </p>
              ) : null}
              <div className="relative overflow-x-auto" aria-label={copy('模型价格表', 'Model price table')}>
                <table className="w-full min-w-[760px] border-collapse text-sm">
                  <thead className="border-y border-ui-border bg-ui-muted/40 text-xs text-ui-muted-foreground">
                    <tr>
                      <th
                        className="px-3 py-3 text-left font-medium"
                        aria-sort={
                          sort === 'id' ? (descending ? 'descending' : 'ascending') : 'none'
                        }>
                        <button
                          className="inline-flex items-center gap-2 whitespace-nowrap"
                          onClick={() => changeSort('id')}>
                          {copy('逻辑模型 ID', 'Logical model ID')}
                          {sortIcon('id')}
                        </button>
                      </th>
                      <th className="whitespace-nowrap px-3 py-3 text-right font-medium">{copy('输入容量', 'Input capacity')}</th>
                      <th className="whitespace-nowrap px-3 py-3 text-left font-medium">{copy('供应商绑定', 'Provider bindings')}</th>
                      {prices.map(price => (
                        <th
                          key={price.key}
                          className="px-3 py-3 text-right font-medium"
                          aria-sort={
                            sort === price.key ? (descending ? 'descending' : 'ascending') : 'none'
                          }>
                          <button
                            className="inline-flex items-center justify-end gap-1.5 whitespace-nowrap"
                            onClick={() => changeSort(price.key)}>
                            {price.label}
                            {sortIcon(price.key)}
                          </button>
                        </th>
                      ))}
                      {isAdmin ? (
                        <th className="px-3 py-3">
                          <span className="sr-only">{copy('操作', 'Actions')}</span>
                        </th>
                      ) : null}
                    </tr>
                  </thead>
                  <tbody>
                    {query.isLoading
                      ? Array.from({ length: 4 }, (_, index) => (
                          <tr key={index}>
                            <td colSpan={isAdmin ? 7 : 6} className="p-4">
                              <div className="h-9 animate-pulse rounded bg-ui-muted" />
                              <span className="sr-only">{copy('正在加载…', 'Loading…')}</span>
                            </td>
                          </tr>
                        ))
                      : visible.map(model => (
                          <tr
                            key={model.id}
                            className="border-b border-ui-border/70 transition-colors hover:bg-ui-muted/25">
                            <td className="px-3 py-4 align-middle">
                              <div className="flex items-center gap-2">
                                <span className="whitespace-nowrap font-mono text-[13px] font-semibold">
                                  {model.id}
                                </span>
                                <button
                                  className="inline-flex size-6 shrink-0 items-center justify-center rounded text-ui-muted-foreground hover:bg-ui-muted hover:text-ui-foreground focus-visible:ring-2"
                                  aria-label={copy(`复制 ${model.id}`, `Copy ${model.id}`)}
                                  onClick={async () => {
                                    try {
                                      await navigator.clipboard.writeText(model.id)
                                      setCopied(model.id)
                                      setCopyError(false)
                                    } catch {
                                      setCopyError(true)
                                    }
                                  }}>
                                  {copied === model.id ? <Check size={13} /> : <Copy size={13} />}
                                </button>
                              </div>
                              <div className="mt-1 text-xs text-ui-muted-foreground">{model.display_name}</div>
                            </td>
                            <td className="whitespace-nowrap px-3 py-4 text-right align-middle font-mono text-xs text-ui-muted-foreground">{model.max_input_tokens ? model.max_input_tokens.toLocaleString() : '—'}</td>
                            <td className="px-3 py-4 align-middle text-xs text-ui-muted-foreground">{model.providers.length ? model.providers.map(provider => <div key={provider.id} className="mb-1 last:mb-0"><span className="font-medium text-ui-foreground">{provider.name}</span>{!provider.enabled ? <span className="ml-2">{copy('停用', 'Disabled')}</span> : null}</div>) : copy('尚未绑定供应商', 'No provider binding')}</td>
                            {prices.map(price => (
                              <td
                                key={price.key}
                                className="whitespace-nowrap px-3 py-4 text-right align-middle font-mono text-[13px] tabular-nums">
                                {priceLabel(model[price.key])}
                              </td>
                            ))}
                            {isAdmin ? (
                              <td className="px-2 py-4 align-middle">
                                <div className="flex items-center justify-end">
                                  <Button
                                    appearance="subtle"
                                    size="small"
                                    icon={<Pencil size={14} />}
                                    aria-label={copy(`编辑 ${model.id}`, `Edit ${model.id}`)}
                                    onClick={() => setEditing(model)}>
                                    {copy('编辑', 'Edit')}
                                  </Button>
                                </div>
                              </td>
                            ) : null}
                          </tr>
                        ))}
                    {!query.isLoading && !query.isError && !visible.length ? (
                      <tr>
                        <td
                          colSpan={isAdmin ? 7 : 6}
                          className="px-4 py-14 text-center text-ui-muted-foreground">
                          <p>
                            {models.length
                              ? copy('没有符合筛选条件的模型。', 'No models match these filters.')
                              : copy('尚未添加逻辑模型。', 'No logical models have been added.')}
                          </p>
                          {models.length ? (
                            <Button
                              appearance="subtle"
                              size="small"
                              className="mt-3"
                              onClick={reset}>
                              {copy('清除筛选', 'Clear filters')}
                            </Button>
                          ) : null}
                        </td>
                      </tr>
                    ) : null}
                  </tbody>
                </table>
              </div>
            </div>
          </div>
        </div>
      </ConsoleSection>
      {isAdmin && editing ? (
        <ModelEditorDrawer
          model={editing === 'new' ? undefined : editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null)
            void client.invalidateQueries({ queryKey: ['platform/models'] })
            void client.invalidateQueries({ queryKey: ['workspace/supply/models'] })
          }}
        />
      ) : null}
    </>
  )
}

function FilterGroup({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section>
      <h2 className="mb-3 text-[11px] font-semibold tracking-wider text-ui-muted-foreground">
        {title}
      </h2>
      <div className="flex flex-wrap gap-2">{children}</div>
    </section>
  )
}

function FilterChip({
  selected,
  children,
  onClick
}: {
  selected: boolean
  children: ReactNode
  onClick: () => void
}) {
  return (
    <button
      aria-pressed={selected}
      onClick={onClick}
      className={`max-w-full truncate rounded border px-2 py-1 text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ui-ring ${selected ? 'border-ui-primary/50 bg-ui-primary/10 text-ui-primary' : 'border-ui-border text-ui-muted-foreground hover:border-ui-muted-foreground hover:text-ui-foreground'}`}>
      {children}
    </button>
  )
}
