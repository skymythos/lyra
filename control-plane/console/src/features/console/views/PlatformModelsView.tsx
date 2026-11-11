import { useEffect, useState, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Table } from 'tdesign-react'
import {
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  AudioLines,
  Check,
  ChevronDown,
  Copy,
  FileText,
  Image,
  Plus,
  RotateCcw,
  Search,
  Type,
  Video
} from 'lucide-react'

import { platformModels, supplyManufacturers, type PlatformModel } from '@/api/endpoints/workspaceSupply'
import { ModelFamilyLogo } from '@/components/models/ModelFamilyLogo'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/forms'
import { SegmentedControl } from '@/components/ui/segmented'
import { TablePager } from '@/features/console/components/TablePager'
import { MessageBar, MessageBarBody } from '@/components/ui/display'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { Tooltip } from '@/components/ui/tooltip'
import { ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { usePlatform } from '@/state/PlatformContext'
import {
  filterCatalog,
  priceLabel,
  protocolNames,
  type CatalogSort,
  type PriceKey
} from './platformModelCatalog'
import {
  MODEL_MODALITIES,
  MODALITY_LABEL,
  normalizeModalities,
  type ModelModality
} from './modelModalities'
import ModelEditorDrawer from './ModelEditorDrawer'

export default function PlatformModelsView() {
  const { copy } = useI18n()
  const { isAdmin } = usePlatform()
  const client = useQueryClient()
  const [editing, setEditing] = useState<PlatformModel | 'new' | null>(null)
  const [search, setSearch] = useState('')
  const [providers, setProviders] = useState<string[]>([])
  const [protocols, setProtocols] = useState<string[]>([])
  const [modalities, setModalities] = useState<string[]>([])
  const [minInput, setMinInput] = useState(0)
  const [sort, setSort] = useState<CatalogSort>('id')
  const [descending, setDescending] = useState(false)
  const [byManufacturer, setByManufacturer] = useState(false)
  const [collapsedManufacturers, setCollapsedManufacturers] = useState<string[]>([])
  // Client-side pagination styled after workspace/api-keys; filters restart
  // at the first page.
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [copied, setCopied] = useState('')
  const [copyError, setCopyError] = useState(false)
  const query = useQuery({
    queryKey: ['platform/models'],
    queryFn: ({ signal }) => platformModels(signal)
  })
  // Manufacturer logos come from the backend dictionary (manufacturers.yaml);
  // the built-in family map stays as fallback while it loads.
  const manufacturersQuery = useQuery({
    queryKey: ['supply/manufacturers'],
    queryFn: ({ signal }) => supplyManufacturers(signal)
  })
  const logoByManufacturer = new Map(
    (manufacturersQuery.data?.manufacturers ?? [])
      .filter(entry => entry.logo)
      .map(entry => [entry.key, entry.logo])
  )
  const models = query.data?.items ?? []
  const providerOptions = [
    ...new Map(models.flatMap(model => model.providers.map(provider => [provider.id, provider.name]))).entries()
  ]
  const protocolOptions = [...new Set(models.flatMap(model => model.protocols))]
  const visible = filterCatalog(models, {
    search,
    providers,
    protocols,
    modalities,
    minInput,
    sort,
    descending
  })
  // Pagination applies to the filtered model list; the manufacturer grouping
  // then builds sections from the current page's slice.
  const pageCount = Math.max(1, Math.ceil(visible.length / pageSize))
  const activePage = Math.min(page, pageCount)
  const paged = visible.slice((activePage - 1) * pageSize, activePage * pageSize)
  useEffect(() => {
    setPage(1)
  }, [search, providers, protocols, modalities, minInput])
  // Grouped rendering inserts a manufacturer section header before each
  // block of rows; unidentified models collect in a trailing group.
  type CatalogRow =
    | { kind: 'manufacturer'; manufacturer: string; count: number }
    | { kind: 'model'; model: PlatformModel }
  const rows: CatalogRow[] = byManufacturer
    ? Object.entries(
        paged.reduce<Record<string, PlatformModel[]>>((groups, model) => {
          const key = model.manufacturer?.trim() || ''
          ;(groups[key] ??= []).push(model)
          return groups
        }, {})
      )
        .sort(([a], [b]) => (!a ? 1 : !b ? -1 : a.localeCompare(b)))
        .flatMap(([manufacturer, groupModels]) => [
          { kind: 'manufacturer' as const, manufacturer, count: groupModels.length },
          // Collapsed groups keep their header row so they can be expanded again.
          ...(collapsedManufacturers.includes(manufacturer)
            ? []
            : groupModels.map(model => ({ kind: 'model' as const, model })))
        ])
    : paged.map(model => ({ kind: 'model' as const, model }))
  const toggle = (values: string[], value: string) =>
    values.includes(value) ? values.filter(v => v !== value) : [...values, value]
  const reset = () => {
    setSearch('')
    setProviders([])
    setProtocols([])
    setModalities([])
    setMinInput(0)
    setPage(1)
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
      <ConsoleSection fillViewport>
        <div className="mx-auto w-full max-w-[1600px] px-2 py-4 lg:px-6 lg:py-10">
          <div className="mb-12 flex flex-wrap items-end justify-between gap-6">
            <div>
              <h1 className="text-4xl font-bold tracking-tight text-ui-foreground lg:text-[44px] lg:leading-[1.1]">
                {copy('模型列表', 'Model list')}
              </h1>
            </div>
            {isAdmin ? (
              <Button appearance="primary" icon={<Plus />} onClick={() => setEditing('new')}>
                {copy('添加模型展示名', 'Add model display name')}
              </Button>
            ) : null}
          </div>
          <div className="grid min-w-0 gap-10 lg:grid-cols-[220px_minmax(0,1fr)]">
            <aside
              aria-label={copy('模型筛选', 'Model filters')}
              className="grid content-start gap-10 border-b border-ui-border pb-8 sm:grid-cols-2 lg:grid-cols-1 lg:border-b-0 lg:border-r lg:pb-0 lg:pr-10">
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
              <FilterGroup title={copy('模态', 'Modalities')}>
                {MODEL_MODALITIES.map(modality => (
                  <FilterChip
                    key={modality}
                    selected={modalities.includes(modality)}
                    onClick={() => setModalities(toggle(modalities, modality))}>
                    <span className="inline-flex items-center gap-1.5">
                      <ModalityIcon modality={modality} />
                      {copy(...MODALITY_LABEL[modality])}
                    </span>
                  </FilterChip>
                ))}
              </FilterGroup>
              <FilterGroup title={copy('上下文窗口', 'Context Window')}>
                {[0, 16000, 64000, 128000, 256000, 1000000].map(value => <FilterChip key={value} selected={minInput === value} onClick={() => setMinInput(value)}>{value === 0 ? copy('不限', 'Any') : value === 1000000 ? '1M+' : `${value / 1000}K+`}</FilterChip>)}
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
              <div>
                <Button appearance="subtle" size="small" icon={<RotateCcw />} onClick={reset}>
                  {copy('重置筛选', 'Reset filters')}
                </Button>
              </div>
            </aside>
            <div className="min-w-0">
              <div className="workspace-panel mb-8">
                <div className="flex flex-wrap items-center gap-6">
                <Input
                  aria-label={copy('搜索模型', 'Search models')}
                  placeholder={copy(
                    '搜索模型展示名、ID、供应商或协议…',
                    'Search model display name, ID, provider or protocol…'
                  )}
                  contentBefore={<Search size={16} />}
                  value={search}
                  onChange={(_, data) => setSearch(data.value)}
                  className="min-w-[200px] flex-1"
                  size="large"
                />
                <span
                  className="shrink-0 text-[11px] font-semibold uppercase tracking-[0.18em] text-ui-muted-foreground"
                  role="status">
                  {copy(`${visible.length} 个模型`, `${visible.length} models`)}
                </span>
                <SegmentedControl
                  ariaLabel={copy('视图切换', 'View switcher')}
                  className="w-40 shrink-0"
                  options={[
                    { value: 'flat' as const, label: copy('平铺', 'Flat') },
                    { value: 'manufacturer' as const, label: copy('按厂商', 'By manufacturer') }
                  ]}
                  value={byManufacturer ? 'manufacturer' : 'flat'}
                  onSelect={next => setByManufacturer(next === 'manufacturer')}
                />
                </div>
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
                <ErrorDialog
                  error={copy(
                    '复制失败，请手动选择模型 ID。',
                    'Copy failed. Select the model ID manually.'
                  )}
                  onClose={() => setCopyError(false)}
                />
              ) : null}
              <div className="relative overflow-x-auto" aria-label={copy('模型价格表', 'Model price table')}>
                <Table<CatalogRow & { tableKey: string }>
                  rowKey="tableKey"
                  tableLayout="fixed"
                  style={{ minWidth: 760 }}
                  rowClassName={({ row }) => row.kind === 'manufacturer' ? 'bg-ui-muted' : ''}
                  data={
                    query.isLoading
                      ? []
                      : rows.map(row => ({
                          ...row,
                          tableKey:
                            row.kind === 'manufacturer'
                              ? `manufacturer-${row.manufacturer}`
                              : `model-${row.model.id}`
                        }))
                  }
                  rowspanAndColspan={rows.some(row => row.kind === 'manufacturer') ? ({ row, colIndex }) =>
                    row.kind === 'manufacturer' && colIndex === 0
                      ? { colspan: isAdmin ? 8 : 7 }
                      : {}
                  : undefined}
                  empty={
                    query.isLoading ? (
                      <div className="p-4">
                        <div className="h-9 animate-pulse rounded bg-ui-muted" />
                        <span className="sr-only">{copy('正在加载…', 'Loading…')}</span>
                      </div>
                    ) : query.isError ? null : (
                      <div className="px-4 py-14 text-center text-ui-muted-foreground">
                        <p>
                          {models.length
                            ? copy('没有符合筛选条件的模型。', 'No models match these filters.')
                            : copy(
                                '尚未添加模型展示名。',
                                'No model display names have been added.'
                              )}
                        </p>
                        {models.length ? (
                          <Button appearance="subtle" size="small" className="mt-3" onClick={reset}>
                            {copy('清除筛选', 'Clear filters')}
                          </Button>
                        ) : null}
                      </div>
                    )
                  }
                  columns={[
                    {
                      colKey: 'id',
                      width: '21%',
                      attrs: ({ type }) =>
                        type === 'th'
                          ? {
                              'aria-sort':
                                sort === 'id' ? (descending ? 'descending' : 'ascending') : 'none'
                            }
                          : {},
                      title: (
                        <button
                          className="inline-flex items-center gap-2 whitespace-nowrap uppercase tracking-[0.14em]"
                          onClick={() => changeSort('id')}>
                          {copy('模型 ID', 'Model ID')}
                          {sortIcon('id')}
                        </button>
                      ),
                      cell: ({ row }) =>
                        row.kind === 'manufacturer' ? (
                          <button
                            type="button"
                            className="flex w-full items-center gap-2.5 text-left"
                            aria-expanded={!collapsedManufacturers.includes(row.manufacturer)}
                            onClick={() =>
                              setCollapsedManufacturers(current =>
                                toggle(current, row.manufacturer)
                              )
                            }>
                            <ChevronDown
                              aria-hidden
                              className={`h-3.5 w-3.5 shrink-0 text-ui-muted-foreground transition-transform ${collapsedManufacturers.includes(row.manufacturer) ? '-rotate-90' : ''}`}
                            />
                            {row.manufacturer ? (
                              <ModelFamilyLogo
                                family={row.manufacturer}
                                className="h-5 w-5"
                                alt={row.manufacturer}
                                src={logoByManufacturer.get(row.manufacturer) ?? undefined}
                              />
                            ) : null}
                            <span className="text-[13px] font-semibold text-ui-foreground">
                              {row.manufacturer || copy('未识别厂商', 'Unidentified manufacturer')}
                            </span>
                            <span className="text-xs text-ui-muted-foreground">{row.count}</span>
                          </button>
                        ) : (
                          <>
                            <div className="flex items-center gap-2">
                              {row.model.manufacturer ? (
                                <Tooltip content={row.model.manufacturer}>
                                  <span className="inline-flex shrink-0">
                                    <ModelFamilyLogo
                                      family={row.model.manufacturer}
                                      className="h-4 w-4"
                                      alt={row.model.manufacturer}
                                      src={
                                        logoByManufacturer.get(row.model.manufacturer) ?? undefined
                                      }
                                    />
                                  </span>
                                </Tooltip>
                              ) : null}
                              <span className="whitespace-nowrap font-mono text-sm font-semibold">
                                {row.model.id}
                              </span>
                              <button
                                className="inline-flex size-6 shrink-0 items-center justify-center rounded text-ui-muted-foreground hover:bg-ui-muted hover:text-ui-foreground focus-visible:ring-2"
                                aria-label={copy(`复制 ${row.model.id}`, `Copy ${row.model.id}`)}
                                onClick={async () => {
                                  try {
                                    await navigator.clipboard.writeText(row.model.id)
                                    setCopied(row.model.id)
                                    setCopyError(false)
                                  } catch {
                                    setCopyError(true)
                                  }
                                }}>
                                {copied === row.model.id ? <Check size={13} /> : <Copy size={13} />}
                              </button>
                            </div>
                            <div className="mt-1 text-xs text-ui-muted-foreground">
                              {row.model.display_name}
                            </div>
                          </>
                        )
                    },
                    {
                      colKey: 'features',
                      width: '14%',
                      title: copy('特性', 'Features'),
                      cell: ({ row }) =>
                        row.kind === 'model' ? (
                          <div className="flex items-center gap-2 text-ui-muted-foreground">
                            {normalizeModalities(row.model.modalities).map(modality => (
                              <Tooltip key={modality} content={copy(...MODALITY_LABEL[modality])}>
                                <span className="inline-flex">
                                  <ModalityIcon modality={modality} />
                                </span>
                              </Tooltip>
                            ))}
                          </div>
                        ) : null
                    },
                    {
                      colKey: 'capacity',
                      width: '9%',
                      title: copy('输入容量', 'Input capacity'),
                      cell: ({ row }) =>
                        row.kind === 'model'
                          ? row.model.context_window || row.model.max_input_tokens
                            ? formatTokenCapacity(
                                (row.model.context_window || row.model.max_input_tokens)!
                              )
                            : '—'
                          : null
                    },
                    {
                      colKey: 'providers',
                      width: '18%',
                      title: copy('供应商绑定', 'Provider bindings'),
                      cell: ({ row }) =>
                        row.kind === 'model'
                          ? row.model.providers.length
                            ? row.model.providers.map(provider => (
                                <div key={provider.id} className="mb-1 last:mb-0">
                                  <span className="font-medium text-ui-foreground">
                                    {provider.name}
                                  </span>
                                  {!provider.enabled ? (
                                    <span className="ml-2 text-ui-destructive">
                                      {copy('停用', 'Disabled')}
                                    </span>
                                  ) : null}
                                </div>
                              ))
                            : copy('尚未绑定供应商', 'No provider binding')
                          : null
                    },
                    ...prices.map(price => ({
                      colKey: price.key,
                      width: '10%',
                      attrs: ({ type }: { type: string }) =>
                        type === 'th'
                          ? {
                              'aria-sort':
                                sort === price.key
                                  ? descending
                                    ? 'descending'
                                    : 'ascending'
                                  : 'none'
                            }
                          : {},
                      title: (
                        <button
                          className="inline-flex items-center gap-1.5 whitespace-nowrap uppercase tracking-[0.14em]"
                          onClick={() => changeSort(price.key)}>
                          {price.label}
                          {sortIcon(price.key)}
                        </button>
                      ),
                      cell: ({ row }: { row: CatalogRow }) =>
                        row.kind === 'model' ? priceLabel(row.model[price.key]) : null
                    })),
                    ...(isAdmin
                      ? [
                          {
                            colKey: 'actions',
                            width: '8%',
                            title: copy('操作', 'Actions'),
                            cell: ({ row }: { row: CatalogRow }) =>
                              row.kind === 'model' ? (
                                <Button
                                  variant="link"
                                  size="small"
                                  className="h-auto px-0 hover:no-underline hover:opacity-80"
                                  aria-label={copy(`编辑 ${row.model.id}`, `Edit ${row.model.id}`)}
                                  onClick={() => row.kind === 'model' && setEditing(row.model)}>
                                  {copy('编辑', 'Edit')}
                                </Button>
                              ) : null
                          }
                        ]
                      : [])
                  ]}
                />
              </div>
              <TablePager
                page={activePage}
                pageSize={pageSize}
                pageSizeOptions={[10, 20]}
                total={visible.length}
                unitLabel={{ zh: '个模型', en: 'models' }}
                onPage={setPage}
                onPageSize={setPageSize}
                onRefresh={() => void query.refetch()}
                isRefreshing={query.isFetching}
              />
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

const MODALITY_ICONS: Record<ModelModality, typeof Type> = {
  text: Type,
  image: Image,
  file: FileText,
  audio: AudioLines,
  video: Video
}

// Context windows read better in compact units: 128000 -> 128K, 8192 -> 8.2K,
// 1000000 -> 1M. One decimal at most, trailing zeros dropped.
function formatTokenCapacity(value: number): string {
  const compact = (scaled: number, unit: string) => {
    const rounded = Math.round(scaled * 10) / 10
    return `${Number.isInteger(rounded) ? rounded : rounded.toFixed(1)}${unit}`
  }
  if (value >= 1_000_000) return compact(value / 1_000_000, 'M')
  if (value >= 1_000) return compact(value / 1_000, 'K')
  return value.toString()
}

function ModalityIcon({ modality }: { modality: string }) {
  const Icon = MODALITY_ICONS[modality as ModelModality] ?? Type
  return <Icon size={14} aria-hidden />
}

function FilterGroup({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section>
      <h2 className="mb-4 text-[11px] font-semibold uppercase tracking-[0.18em] text-ui-muted-foreground">
        {title}
      </h2>
      <div className="flex flex-wrap gap-2.5">{children}</div>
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
      className={`max-w-full truncate rounded-md border px-3 py-1.5 text-[13px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ui-ring ${selected ? 'border-ui-primary/50 bg-ui-primary/10 text-ui-primary-text' : 'border-ui-border text-ui-muted-foreground hover:border-ui-muted-foreground hover:text-ui-foreground'}`}>
      {children}
    </button>
  )
}
