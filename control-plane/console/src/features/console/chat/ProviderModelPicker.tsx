import '@/components/models/FamilyModelPicker.styles.css'

import { Check, ChevronDown, Search } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'

import { Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { SearchBox } from '@/components/ui/forms'
import { SegmentedControl } from '@/components/ui/segmented'
import { Popover, PopoverSurface, PopoverTrigger } from '@/components/ui/popover'
import { mergeClasses } from '@/components/ui/utils'
import { SkeletonBlock, SkeletonLine } from '@/components/common/PageSkeleton'
import { ModelFamilyLogo } from '@/components/models/ModelFamilyLogo'
import { useI18n } from '@/i18n/I18nProvider'
import { supplyManufacturers } from '@/api/endpoints/workspaceSupply'
import type { ChatProviderGroup, ChatSelection } from '@/api/endpoints/chat'

const styles = {
  trigger: 'apigo-components-models-familymodelpicker-0-trigger',
  triggerLabel: 'apigo-components-models-familymodelpicker-1-triggerLabel',
  surface: 'apigo-components-models-familymodelpicker-2-surface',
  toolbar: 'apigo-components-models-familymodelpicker-3-toolbar',
  toolbarControl: 'apigo-components-models-familymodelpicker-4-toolbarControl',
  picker: 'apigo-components-models-familymodelpicker-7-picker',
  families: 'apigo-components-models-familymodelpicker-8-families',
  familyRow: 'apigo-components-models-familymodelpicker-9-familyRow',
  familyButton: 'apigo-components-models-familymodelpicker-10-familyButton',
  activeFamily: 'apigo-components-models-familymodelpicker-11-activeFamily',
  familyLabel: 'apigo-components-models-familymodelpicker-12-familyLabel',
  familyCount: 'apigo-components-models-familymodelpicker-13-familyCount',
  models: 'apigo-components-models-familymodelpicker-15-models',
  modelButton: 'apigo-components-models-familymodelpicker-16-modelButton',
  modelText: 'apigo-components-models-familymodelpicker-17-modelText',
  selectedModel: 'apigo-components-models-familymodelpicker-20-selectedModel',
  state: 'apigo-components-models-familymodelpicker-21-state'
} as const

function matchesQuery(haystack: string, query: string): boolean {
  return haystack.toLocaleLowerCase().includes(query)
}

type PickerMode = 'provider' | 'manufacturer'

interface PickerGroup {
  id: string
  name: string
  logoFamily: string
  models: ChatProviderGroup['models']
}

export interface ProviderModelPickerProps {
  groups: ChatProviderGroup[]
  value: ChatSelection
  onChange: (selection: ChatSelection) => void
  ariaLabel: string
  placeholder?: string
  searchPlaceholder?: string
  noModelsLabel?: string
  noResultsLabel?: string
  loadingLabel?: string
  errorLabel?: string
  loading?: boolean
  error?: boolean
  disabled?: boolean
}

export function ProviderModelPicker({
  groups,
  value,
  onChange,
  ariaLabel,
  placeholder,
  searchPlaceholder,
  noModelsLabel,
  noResultsLabel,
  loadingLabel,
  errorLabel,
  loading = false,
  error = false,
  disabled = false
}: ProviderModelPickerProps) {
  const { copy } = useI18n()
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  // Maker dimension is the default view; the channel view stays one toggle away.
  const [mode, setMode] = useState<PickerMode>('manufacturer')
  const [requestedGroupId, setRequestedGroupId] = useState<string>()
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

  // Manufacturer view: one group per original creator, models deduplicated
  // across providers. The chat request accepts an optional provider_id, so
  // prefer the current provider when it offers the selected model.
  const { manufacturerGroups, firstProviderBySlug } = useMemo(() => {
    const byManufacturer = new Map<string, PickerGroup>()
    const firstProvider = new Map<string, string>()
    for (const group of groups) {
      for (const model of group.models) {
        if (!firstProvider.has(model.slug)) firstProvider.set(model.slug, group.id)
        const manufacturer = model.manufacturer?.trim() || ''
        const existing = byManufacturer.get(manufacturer)
        if (existing) {
          if (!existing.models.some(item => item.slug === model.slug)) {
            existing.models.push(model)
          }
        } else {
          byManufacturer.set(manufacturer, {
            id: manufacturer,
            name: manufacturer,
            logoFamily: manufacturer,
            models: [model]
          })
        }
      }
    }
    const ordered = [...byManufacturer.values()].sort((a, b) => {
      if (!a.id) return 1
      if (!b.id) return -1
      return a.id.localeCompare(b.id)
    })
    return { manufacturerGroups: ordered, firstProviderBySlug: firstProvider }
  }, [groups])

  const selectedGroup = groups.find(group => group.id === value.providerId)
  const selectedModel = selectedGroup?.models.find(model => model.slug === value.modelSlug)
  const selectedGroupId =
    mode === 'provider' ? value.providerId : (selectedModel?.manufacturer?.trim() ?? '')
  const normalizedQuery = query.trim().toLocaleLowerCase()

  const visibleGroups = useMemo<PickerGroup[]>(() => {
    const source: PickerGroup[] =
      mode === 'provider'
        ? groups.map(group => ({ ...group, logoFamily: group.name }))
        : manufacturerGroups
    if (!normalizedQuery) return source
    return source.flatMap(group => {
      const groupMatch = matchesQuery(group.name, normalizedQuery)
      const models = groupMatch
        ? group.models
        : group.models.filter(
            model =>
              matchesQuery(model.slug, normalizedQuery) || matchesQuery(model.name, normalizedQuery)
          )
      return models.length ? [{ ...group, models }] : []
    })
  }, [groups, manufacturerGroups, mode, normalizedQuery])

  const activeGroup =
    visibleGroups.find(group => group.id === requestedGroupId) ??
    visibleGroups.find(group => group.id === selectedGroupId) ??
    visibleGroups[0]
  const activeGroupId = activeGroup?.id
  const triggerLabel = selectedModel?.slug || placeholder || copy('选择模型', 'Choose a model')

  const closePicker = () => {
    setOpen(false)
    setQuery('')
  }

  const groupListLabel =
    mode === 'provider' ? copy('供应商', 'Providers') : copy('生产厂商', 'Manufacturers')

  return (
    <Popover
      open={open}
      positioning={{
        align: 'start',
        autoSize: 'height',
        offset: 8,
        overflowBoundaryPadding: 16,
        position: 'below'
      }}
      trapFocus
      onOpenChange={(_, data) => {
        setOpen(data.open)
        setQuery('')
        if (data.open) setRequestedGroupId(undefined)
      }}>
      <PopoverTrigger disableButtonEnhancement>
        <Button
          appearance="subtle"
          aria-label={ariaLabel}
          title={triggerLabel}
          aria-expanded={open}
          className={styles.trigger}
          disabled={disabled}
          iconPosition="after"
          icon={<ChevronDown size={16} />}>
          <span className={styles.triggerLabel}>
            {selectedModel?.manufacturer ? (
              <ModelFamilyLogo
                className="h-4 w-4 shrink-0"
                family={selectedModel.manufacturer}
                src={logoByManufacturer.get(selectedModel.manufacturer)}
              />
            ) : null}
            <span className="min-w-0 truncate">{triggerLabel}</span>
          </span>
        </Button>
      </PopoverTrigger>
      <PopoverSurface
        aria-label={ariaLabel}
        className={mergeClasses(styles.surface, 'chat-model-menu')}>
        <div className={mergeClasses(styles.toolbar, 'chat-model-search')}>
          <SearchBox
            aria-label={
              searchPlaceholder ??
              (mode === 'provider'
                ? copy('搜索供应商或模型', 'Search provider or model')
                : copy('搜索厂商或模型', 'Search manufacturer or model'))
            }
            className={styles.toolbarControl}
            contentBefore={<Search size={16} />}
            placeholder={
              searchPlaceholder ??
              (mode === 'provider'
                ? copy('搜索供应商或模型', 'Search provider or model')
                : copy('搜索厂商或模型', 'Search manufacturer or model'))
            }
            value={query}
            onChange={(_, data) => setQuery(data.value)}
          />
          <SegmentedControl
            ariaLabel={copy('分组方式', 'Group by')}
            className="w-32 shrink-0"
            options={[
              { value: 'manufacturer' as const, label: copy('厂商', 'Maker') },
              { value: 'provider' as const, label: copy('渠道', 'Channel') }
            ]}
            value={mode}
            onSelect={nextMode => {
              setMode(nextMode)
              setRequestedGroupId(undefined)
            }}
          />
        </div>

        {loading ? (
          <div
            aria-busy="true"
            aria-label={loadingLabel ?? copy('加载模型中…', 'Loading models…')}
            className="grid min-h-[220px] grid-cols-[9rem_minmax(0,1fr)] gap-4 p-4">
            <div className="space-y-3 border-r border-ink-100 pr-4">
              {[0, 1, 2, 3].map(item => (
                <SkeletonLine className="w-full" key={item} />
              ))}
            </div>
            <div className="space-y-3">
              {[0, 1, 2, 3, 4].map(item => (
                <div className="flex items-center gap-3" key={item}>
                  <SkeletonBlock className="h-8 w-8 rounded-md" />
                  <SkeletonLine className={item % 2 === 0 ? 'w-2/3' : 'w-1/2'} />
                </div>
              ))}
            </div>
          </div>
        ) : error && groups.length === 0 ? (
          <Text className={styles.state}>
            {errorLabel ?? copy('聊天模型列表暂不可用。', 'The chat model list is unavailable.')}
          </Text>
        ) : visibleGroups.length === 0 ? (
          <Text className={styles.state}>
            {normalizedQuery
              ? (noResultsLabel ?? copy('没有匹配的模型', 'No matching models'))
              : (noModelsLabel ?? copy('暂无可用模型', 'No models available'))}
          </Text>
        ) : (
          <div className={styles.picker}>
            <div aria-label={groupListLabel} className={styles.families} role="group">
              {visibleGroups.map(group => (
                <div className={styles.familyRow} key={group.id || 'unidentified'}>
                  <Button
                    appearance="subtle"
                    aria-pressed={group.id === activeGroupId}
                    className={mergeClasses(
                      styles.familyButton,
                      group.id === activeGroupId && styles.activeFamily
                    )}
                    onClick={() => setRequestedGroupId(group.id)}>
                    {group.logoFamily ? (
                      <ModelFamilyLogo
                        className="h-4 w-4"
                        family={group.logoFamily}
                        src={logoByManufacturer.get(group.logoFamily) ?? undefined}
                      />
                    ) : (
                      <span
                        aria-hidden
                        className="h-4 w-4 shrink-0 rounded-full border border-dashed border-ink-200"
                      />
                    )}
                    <span className={styles.familyLabel}>
                      {group.name || copy('未识别', 'Unidentified')}
                    </span>
                    <span className={styles.familyCount}>{group.models.length}</span>
                  </Button>
                </div>
              ))}
            </div>
            <div
              aria-label={`${ariaLabel}: ${activeGroup?.name ?? ''}`}
              className={styles.models}
              role="listbox">
              {activeGroup?.models.map(model => {
                const isSelected =
                  value.modelSlug === model.slug &&
                  (mode === 'manufacturer' || value.providerId === activeGroup.id)
                return (
                  <Button
                    appearance="subtle"
                    aria-selected={isSelected}
                    className={mergeClasses(styles.modelButton, isSelected && styles.selectedModel)}
                    key={model.slug}
                    role="option"
                    title={
                      model.name && model.name !== model.slug
                        ? `${model.slug} · ${model.name}`
                        : model.slug
                    }
                    onClick={() => {
                      const providerId =
                        mode === 'provider'
                          ? activeGroup.id
                          : selectedGroup?.models.some(item => item.slug === model.slug)
                            ? selectedGroup.id
                            : firstProviderBySlug.get(model.slug)
                      if (!providerId) return
                      onChange({ providerId, modelSlug: model.slug })
                      closePicker()
                    }}>
                    <span className={styles.modelText}>{model.slug}</span>
                    {isSelected ? <Check aria-hidden size={16} /> : null}
                  </Button>
                )
              })}
            </div>
          </div>
        )}
      </PopoverSurface>
    </Popover>
  )
}
