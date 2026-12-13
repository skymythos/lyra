import { useQuery } from '@tanstack/react-query'
import { AudioLines, Bot, Brain, Image, Layers, MessageSquare, Scale } from 'lucide-react'
import { useId, useMemo, useState, type ReactNode } from 'react'

import { supplyManufacturers, type ProviderCatalogModel } from '@/api/endpoints/workspaceSupply'
import { ModelFamilyLogo } from '@/components/models/ModelFamilyLogo'
import { getFamilyLogoSource } from '@/components/models/familyLogoMetadata'
import { Badge, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { Checkbox, SearchBox } from '@/components/ui/forms'
import { SegmentedControl } from '@/components/ui/segmented'
import { Tooltip } from '@/components/ui/tooltip'
import {
  buildCatalogGroups,
  catalogSelectionState,
  classifyCatalogModelType,
  invertCatalogIds,
  toggleCatalogIds,
  type CatalogGroupMode,
  type CatalogImportFilter,
  type CatalogModelType
} from '@/features/console/state/catalogModelPicker'
import { priceLabel } from './platformModelCatalog'

type CopyFn = (zh: string, en: string) => string

const CATALOG_TYPE_ICONS: Record<CatalogModelType, ReactNode> = {
  chat: <MessageSquare aria-hidden className="size-4 shrink-0 text-ui-muted-foreground" />,
  reasoning: <Brain aria-hidden className="size-4 shrink-0 text-ui-muted-foreground" />,
  embedding: <Layers aria-hidden className="size-4 shrink-0 text-ui-muted-foreground" />,
  multimodal: <Image aria-hidden className="size-4 shrink-0 text-ui-muted-foreground" />,
  audio: <AudioLines aria-hidden className="size-4 shrink-0 text-ui-muted-foreground" />,
  decision: <Scale aria-hidden className="size-4 shrink-0 text-ui-muted-foreground" />
}

function CatalogBrandLogo({
  manufacturer,
  logoByManufacturer,
  size = 'sm'
}: {
  manufacturer: string
  logoByManufacturer: ReadonlyMap<string, string>
  size?: 'sm' | 'md'
}) {
  const [failed, setFailed] = useState(false)
  const key = manufacturer.trim()
  const explicitSrc = key ? logoByManufacturer.get(key) : undefined
  const resolved = explicitSrc || (key ? getFamilyLogoSource(key) : null)
  const sizeClass = size === 'md' ? 'size-5' : 'size-4'

  if (resolved && !failed) {
    return (
      <span
        className={`inline-flex ${sizeClass} shrink-0 items-center justify-center`}
        onError={() => setFailed(true)}>
        <ModelFamilyLogo family={key} src={explicitSrc} className={`${sizeClass} shrink-0`} />
      </span>
    )
  }

  return (
    <span
      aria-hidden
      className={`inline-flex ${sizeClass} shrink-0 items-center justify-center rounded-[4px] bg-ui-secondary text-[10px] font-semibold text-ui-secondary-foreground`}>
      {key ? key[0].toUpperCase() : <Bot className="size-3" />}
    </span>
  )
}

export interface CatalogModelPickerProps {
  models: readonly ProviderCatalogModel[]
  selected: ReadonlySet<string>
  onChange: (next: Set<string>) => void
  copy: CopyFn
  /** Upstream model IDs already bound to the provider; marked imported and excluded from selection. */
  importedIds?: ReadonlySet<string>
  /** Enables imported vs. unimported status badges and filter controls. */
  showImportStatus?: boolean
}

/**
 * Grouped, searchable upstream model picker with manufacturer logos,
 * imported/unimported filtering, and per-category batch selection / inversion.
 */
export function CatalogModelPicker({
  models,
  selected,
  onChange,
  copy,
  importedIds,
  showImportStatus = false
}: CatalogModelPickerProps) {
  const listInstanceId = useId()
  const [query, setQuery] = useState('')
  const [groupMode, setGroupMode] = useState<CatalogGroupMode>('manufacturer')
  const [importFilter, setImportFilter] = useState<CatalogImportFilter>('all')
  const [requestedGroupKey, setRequestedGroupKey] = useState('')

  const manufacturersQuery = useQuery({
    queryKey: ['supply/manufacturers'],
    queryFn: ({ signal }) => supplyManufacturers(signal)
  })
  const logoByManufacturer = useMemo(
    () =>
      new Map(
        (manufacturersQuery.data?.manufacturers ?? [])
          .filter(entry => entry.logo)
          .map(entry => [entry.key, entry.logo])
      ),
    [manufacturersQuery.data]
  )

  const typeLabels: Record<CatalogModelType, string> = useMemo(
    () => ({
      chat: copy('文本对话', 'Chat'),
      reasoning: copy('深度推理', 'Reasoning'),
      embedding: copy('向量嵌入', 'Embedding'),
      multimodal: copy('图像与视频', 'Image & Video'),
      audio: copy('语音与音频', 'Audio & Speech'),
      decision: copy('结构化决策', 'Decision')
    }),
    [copy]
  )

  const groupLabels: Record<string, string> = useMemo(
    () => ({
      ...typeLabels,
      __other__: copy('其他厂商', 'Other')
    }),
    [copy, typeLabels]
  )

  const importedTotal = useMemo(
    () => (importedIds ? models.filter(model => importedIds.has(model.id)).length : 0),
    [importedIds, models]
  )
  const unimportedTotal = models.length - importedTotal

  const groups = useMemo(
    () =>
      buildCatalogGroups(models, groupMode, query, groupLabels, {
        importedIds,
        importFilter: showImportStatus ? importFilter : 'all'
      }),
    [groupLabels, groupMode, importFilter, importedIds, models, query, showImportStatus]
  )

  const activeGroup = useMemo(
    () => groups.find(group => group.key === requestedGroupKey) ?? groups[0] ?? null,
    [groups, requestedGroupKey]
  )

  const visibleSelectableIds = useMemo(
    () => groups.flatMap(group => group.selectableIds),
    [groups]
  )
  const visibleState = catalogSelectionState(visibleSelectableIds, selected)
  const visibleSelectedCount = visibleSelectableIds.filter(id => selected.has(id)).length

  const activeGroupState = activeGroup
    ? catalogSelectionState(activeGroup.selectableIds, selected)
    : false
  const activeSelectedCount = activeGroup
    ? activeGroup.selectableIds.filter(id => selected.has(id)).length
    : 0
  const activeAllSelected =
    activeGroup !== null && activeGroup.selectableIds.length > 0 && activeGroupState === true

  const renderGroupIcon = (key: string) => {
    if (groupMode === 'type') {
      return CATALOG_TYPE_ICONS[key as CatalogModelType] ?? CATALOG_TYPE_ICONS.chat
    }
    return (
      <CatalogBrandLogo
        manufacturer={key === '__other__' ? '' : key}
        logoByManufacturer={logoByManufacturer}
      />
    )
  }

  return (
    <div className="flex min-h-0 flex-col gap-3">
      <div className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_auto]">
        <SearchBox
          aria-label={copy('搜索模型名、ID 或厂商', 'Search model name, ID, or vendor')}
          placeholder={copy('搜索模型名、ID 或厂商', 'Search model name, ID, or vendor')}
          value={query}
          onChange={(_, data) => setQuery(data.value)}
        />
        <SegmentedControl<CatalogGroupMode>
          ariaLabel={copy('聚合方式', 'Group by')}
          size="sm"
          className="sm:w-52"
          value={groupMode}
          onSelect={nextMode => {
            setGroupMode(nextMode)
            setRequestedGroupKey('')
          }}
          options={[
            { value: 'manufacturer', label: copy('按模型厂商', 'By vendor') },
            { value: 'type', label: copy('按模型类型', 'By type') }
          ]}
        />
      </div>

      {showImportStatus ? (
        <div
          role="group"
          aria-label={copy('导入状态筛选', 'Filter by import status')}
          className="flex flex-wrap items-center gap-1.5">
          {(
            [
              { key: 'all', label: copy(`全部 (${models.length})`, `All (${models.length})`) },
              {
                key: 'unimported',
                label: copy(`未导入 (${unimportedTotal})`, `Not imported (${unimportedTotal})`)
              },
              {
                key: 'imported',
                label: copy(`已导入 (${importedTotal})`, `Imported (${importedTotal})`)
              }
            ] as const
          ).map(tab => {
            const active = importFilter === tab.key
            return (
              <Button
                key={tab.key}
                type="button"
                size="small"
                appearance={active ? 'secondary' : 'subtle'}
                aria-pressed={active}
                onClick={() => setImportFilter(tab.key)}>
                {tab.label}
              </Button>
            )
          })}
        </div>
      ) : null}

      <div className="flex flex-wrap items-center justify-between gap-2">
        <Checkbox
          disabled={visibleSelectableIds.length === 0}
          checked={visibleState}
          onCheckedChange={() => onChange(toggleCatalogIds(selected, visibleSelectableIds))}
          label={copy(
            `全选未导入（${visibleSelectedCount}/${visibleSelectableIds.length}）`,
            `Select available (${visibleSelectedCount}/${visibleSelectableIds.length})`
          )}
        />
        <div className="flex items-center gap-1">
          <Button
            type="button"
            appearance="subtle"
            size="small"
            disabled={visibleSelectableIds.length === 0}
            onClick={() => onChange(invertCatalogIds(selected, visibleSelectableIds))}>
            {copy('反选未导入', 'Invert available')}
          </Button>
          <Button
            type="button"
            appearance="subtle"
            size="small"
            disabled={selected.size === 0}
            onClick={() => onChange(new Set())}>
            {copy('清空', 'Clear')}
          </Button>
        </div>
      </div>

      {groups.length === 0 || !activeGroup ? (
        <div className="flex h-48 items-center justify-center rounded-ui-md border border-ui-border px-4 text-center">
          <Text size={200} className="text-ui-muted-foreground">
            {copy('当前筛选条件下没有匹配的模型。', 'No models match the current filter.')}
          </Text>
        </div>
      ) : (
        <div className="grid h-[min(24rem,48dvh)] grid-cols-1 overflow-hidden rounded-ui-md border border-ui-border sm:grid-cols-[14.5rem_minmax(0,1fr)]">
          {/* Left vendor/type category list */}
          <div
            role="group"
            aria-label={copy('模型分类', 'Model categories')}
            className="thin-scroll flex min-h-0 max-h-40 flex-col gap-1 overflow-y-auto overscroll-contain border-b border-ui-border bg-ui-muted/30 p-2 sm:max-h-none sm:border-r sm:border-b-0">
            {groups.map(group => {
              const isActive = group.key === activeGroup.key
              const groupState = catalogSelectionState(group.selectableIds, selected)
              const groupSelectedCount = group.selectableIds.filter(id => selected.has(id)).length
              const groupHasSelectable = group.selectableIds.length > 0
              return (
                <div
                  key={group.key}
                  className={
                    'grid grid-cols-[minmax(0,1fr)_auto] items-center gap-1 rounded-ui-sm pr-1 transition-colors ' +
                    (isActive ? 'bg-ui-accent text-ui-foreground' : 'hover:bg-ui-accent/50')
                  }>
                  <button
                    type="button"
                    aria-pressed={isActive}
                    onClick={() => setRequestedGroupKey(group.key)}
                    className="flex min-h-9 min-w-0 cursor-pointer items-center gap-2 px-2 text-left text-sm">
                    {renderGroupIcon(group.key)}
                    <span className="min-w-0 flex-1 truncate font-medium">{group.label}</span>
                    <span className="shrink-0 font-mono text-xs text-ui-muted-foreground">
                      {showImportStatus
                        ? groupHasSelectable
                          ? `${groupSelectedCount}/${group.selectableIds.length}`
                          : copy(`已导${group.importedCount}`, `${group.importedCount}`)
                        : `${groupSelectedCount}/${group.ids.length}`}
                    </span>
                  </button>
                  <Checkbox
                    disabled={!groupHasSelectable}
                    aria-label={copy(
                      `全选或取消 ${group.label} 未导入模型`,
                      `Toggle available in ${group.label}`
                    )}
                    checked={groupHasSelectable ? groupState : false}
                    onCheckedChange={() => onChange(toggleCatalogIds(selected, group.selectableIds))}
                  />
                </div>
              )
            })}
          </div>

          {/* Right active category model list */}
          <div className="flex min-h-0 flex-col overflow-hidden">
            <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-ui-border bg-ui-background px-3 py-2">
              <div className="flex min-w-0 items-center gap-2">
                {renderGroupIcon(activeGroup.key)}
                <Text size={200} weight="semibold" className="truncate">
                  {activeGroup.label}
                </Text>
                <Text size={200} className="shrink-0 font-mono text-ui-muted-foreground">
                  {showImportStatus && activeGroup.importedCount > 0
                    ? copy(
                        `待选 ${activeSelectedCount}/${activeGroup.selectableIds.length} · 已导入 ${activeGroup.importedCount}`,
                        `${activeSelectedCount}/${activeGroup.selectableIds.length} · ${activeGroup.importedCount} imported`
                      )
                    : `${activeSelectedCount}/${activeGroup.selectableIds.length}`}
                </Text>
              </div>
              <div className="flex items-center gap-1">
                <Button
                  type="button"
                  appearance="subtle"
                  size="small"
                  disabled={activeGroup.selectableIds.length === 0}
                  onClick={() => onChange(toggleCatalogIds(selected, activeGroup.selectableIds))}>
                  {activeAllSelected
                    ? copy('取消本类', 'Deselect category')
                    : copy('全选本类', 'Select category')}
                </Button>
                <Button
                  type="button"
                  appearance="subtle"
                  size="small"
                  disabled={activeGroup.selectableIds.length === 0}
                  onClick={() => onChange(invertCatalogIds(selected, activeGroup.selectableIds))}>
                  {copy('反选本类', 'Invert category')}
                </Button>
              </div>
            </div>

            <div className="thin-scroll flex min-h-0 flex-1 flex-col divide-y divide-ui-border/60 overflow-y-auto overscroll-contain">
              {activeGroup.models.map((model, index) => {
                const checkboxId = `${listInstanceId}-${activeGroup.key}-${index}`
                const isImported = Boolean(importedIds?.has(model.id))
                const isChecked = !isImported && selected.has(model.id)
                const manufacturer = model.manufacturer?.trim() || ''
                const hasPrice = model.input_price != null || model.output_price != null
                const modelType = classifyCatalogModelType(model)
                const statusBadge = !showImportStatus ? null : isImported ? (
                  <Badge appearance="tint" color="success">
                    {copy('已导入', 'Imported')}
                  </Badge>
                ) : model.protocols.length === 0 ? (
                  <Tooltip
                    content={copy(
                      '目录未确认可用协议。导入前请选择供应商已确认支持的协议。',
                      'The catalog has no confirmed protocols. Select the protocols your provider supports before importing.'
                    )}>
                    <Badge appearance="tint" color="informative">
                      {copy('协议待确认', 'Confirm protocols')}
                    </Badge>
                  </Tooltip>
                ) : (
                  <Badge appearance="tint" color="informative">
                    {copy('未导入', 'Not imported')}
                  </Badge>
                )

                return (
                  <div
                    key={model.id}
                    className={
                      'flex min-h-[44px] items-center gap-2.5 px-3 py-2 transition-colors ' +
                      (isImported ? 'bg-ui-muted/20 opacity-70' : 'hover:bg-ui-accent/40')
                    }>
                    <Checkbox
                      id={checkboxId}
                      disabled={isImported}
                      checked={isChecked}
                      onCheckedChange={checked => {
                        if (isImported) return
                        const next = new Set(selected)
                        if (checked === true) next.add(model.id)
                        else next.delete(model.id)
                        onChange(next)
                      }}
                    />
                    <label
                      htmlFor={checkboxId}
                      className={
                        'flex min-w-0 flex-1 items-center justify-between gap-3 ' +
                        (isImported ? 'cursor-default' : 'cursor-pointer')
                      }>
                      <span className="flex min-w-0 items-center gap-2.5">
                        <CatalogBrandLogo
                          size="md"
                          manufacturer={manufacturer}
                          logoByManufacturer={logoByManufacturer}
                        />
                        <span className="flex min-w-0 flex-col">
                          <span className="truncate text-sm font-medium text-ui-foreground">
                            {model.name}
                          </span>
                          <span className="truncate font-mono text-xs text-ui-muted-foreground">
                            {model.id}
                            {manufacturer ? ` · ${manufacturer}` : ''}
                          </span>
                        </span>
                      </span>
                      <span className="flex shrink-0 items-center gap-2">
                        {model.context_window ? (
                          <span className="hidden font-mono text-xs text-ui-muted-foreground sm:inline">
                            {model.context_window.toLocaleString()}
                          </span>
                        ) : null}
                        {hasPrice ? (
                          <span className="font-mono text-xs text-ui-muted-foreground">
                            {`${priceLabel(model.input_price ?? '0')} / ${priceLabel(model.output_price ?? '0')}`}
                          </span>
                        ) : null}
                        {groupMode === 'manufacturer' ? (
                          <Badge appearance="tint" color="subtle">
                            {typeLabels[modelType]}
                          </Badge>
                        ) : null}
                        {statusBadge}
                      </span>
                    </label>
                  </div>
                )
              })}
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
