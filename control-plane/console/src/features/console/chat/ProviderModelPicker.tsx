import '@/components/models/FamilyModelPicker.styles.css'

import { Check, ChevronDown, Search } from 'lucide-react'
import { useMemo, useState } from 'react'

import { Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { SearchBox } from '@/components/ui/forms'
import { Popover, PopoverSurface, PopoverTrigger } from '@/components/ui/popover'
import { mergeClasses } from '@/components/ui/utils'
import { SkeletonBlock, SkeletonLine } from '@/components/common/PageSkeleton'
import { ModelFamilyLogo } from '@/components/models/ModelFamilyLogo'
import { useI18n } from '@/i18n/I18nProvider'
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
  const [requestedProviderId, setRequestedProviderId] = useState(value.providerId)

  const selectedGroup = groups.find(group => group.id === value.providerId)
  const selectedModel = selectedGroup?.models.find(model => model.slug === value.modelSlug)
  const normalizedQuery = query.trim().toLocaleLowerCase()
  const visibleGroups = useMemo(() => {
    if (!normalizedQuery) return groups
    return groups.flatMap(group => {
      const providerMatch = matchesQuery(group.name, normalizedQuery)
      const models = providerMatch
        ? group.models
        : group.models.filter(
            model => matchesQuery(model.slug, normalizedQuery) || matchesQuery(model.name, normalizedQuery)
          )
      return models.length ? [{ ...group, models }] : []
    })
  }, [groups, normalizedQuery])

  const availableIds = new Set(visibleGroups.map(group => group.id))
  const activeProviderId =
    (availableIds.has(requestedProviderId) && requestedProviderId) ||
    (availableIds.has(value.providerId) ? value.providerId : '') ||
    visibleGroups[0]?.id ||
    ''
  const activeGroup = visibleGroups.find(group => group.id === activeProviderId)
  const triggerLabel = selectedModel?.slug || placeholder || copy('选择模型', 'Choose a model')

  const closePicker = () => {
    setOpen(false)
    setQuery('')
  }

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
        if (data.open) {
          setQuery('')
          setRequestedProviderId(value.providerId)
        } else {
          setQuery('')
        }
      }}>
      <PopoverTrigger disableButtonEnhancement>
        <Button
          aria-label={ariaLabel}
          aria-expanded={open}
          className={styles.trigger}
          disabled={disabled}
          iconPosition="after"
          icon={<ChevronDown size={16} />}>
          <span className={styles.triggerLabel}>
            {selectedGroup ? (
              <ModelFamilyLogo className="h-4 w-4 shrink-0" family={selectedGroup.name} />
            ) : null}
            <span className="min-w-0 truncate">{triggerLabel}</span>
          </span>
        </Button>
      </PopoverTrigger>
      <PopoverSurface aria-label={ariaLabel} className={styles.surface}>
        <div className={styles.toolbar} style={{ gridTemplateColumns: 'minmax(0, 1fr)' }}>
          <SearchBox
            aria-label={searchPlaceholder ?? copy('搜索供应商或模型', 'Search provider or model')}
            className={styles.toolbarControl}
            contentBefore={<Search size={16} />}
            placeholder={searchPlaceholder ?? copy('搜索供应商或模型', 'Search provider or model')}
            value={query}
            onChange={(_, data) => setQuery(data.value)}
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
            <div
              aria-label={copy('供应商', 'Providers')}
              className={styles.families}
              role="group">
              {visibleGroups.map(group => (
                <div className={styles.familyRow} key={group.id}>
                  <Button
                    appearance="subtle"
                    aria-pressed={group.id === activeProviderId}
                    className={mergeClasses(
                      styles.familyButton,
                      group.id === activeProviderId && styles.activeFamily
                    )}
                    onClick={() => setRequestedProviderId(group.id)}>
                    <ModelFamilyLogo className="h-4 w-4" family={group.name} />
                    <span className={styles.familyLabel}>{group.name}</span>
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
                  value.providerId === activeGroup.id && value.modelSlug === model.slug
                return (
                  <Button
                    appearance="subtle"
                    aria-selected={isSelected}
                    className={mergeClasses(
                      styles.modelButton,
                      isSelected && styles.selectedModel
                    )}
                    key={model.slug}
                    role="option"
                    title={model.name && model.name !== model.slug ? `${model.slug} · ${model.name}` : model.slug}
                    onClick={() => {
                      onChange({ providerId: activeGroup.id, modelSlug: model.slug })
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
