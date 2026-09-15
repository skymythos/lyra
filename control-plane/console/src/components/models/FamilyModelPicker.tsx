import './FamilyModelPicker.styles.css'
import { Check, ChevronDown, Search } from 'lucide-react'
import { useMemo, useState } from 'react'

import { Badge, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { Checkbox, SearchBox } from '@/components/ui/forms'
import { Dropdown, Option } from '@/components/ui/select'
import { Popover, PopoverSurface, PopoverTrigger } from '@/components/ui/popover'
import { mergeClasses } from '@/components/ui/utils'
import { tokens } from '@/components/ui/tokens'

import { useI18n } from '@/i18n/I18nProvider'
import { SkeletonBlock, SkeletonLine } from '@/components/common/PageSkeleton'
import { ModelFamilyLogo } from './ModelFamilyLogo'
import {
  effectiveFamilyModelScopeValues,
  filterModelsByFacets,
  groupModelsByFamily,
  toggleFamilyInScope,
  toggleFamilyModelInScope,
  type FamilyModelScope,
  type FamilyModelOption
} from './familyModelOptions'

const useStyles = () =>
  ({
    trigger: 'apigo-components-models-familymodelpicker-0-trigger',
    triggerLabel: 'apigo-components-models-familymodelpicker-1-triggerLabel',
    surface: 'apigo-components-models-familymodelpicker-2-surface',
    toolbar: 'apigo-components-models-familymodelpicker-3-toolbar',
    toolbarControl: 'apigo-components-models-familymodelpicker-4-toolbarControl',
    scopeBar: 'apigo-components-models-familymodelpicker-5-scopeBar',
    allButton: 'apigo-components-models-familymodelpicker-6-allButton',
    picker: 'apigo-components-models-familymodelpicker-7-picker',
    families: 'apigo-components-models-familymodelpicker-8-families',
    familyRow: 'apigo-components-models-familymodelpicker-9-familyRow',
    familyButton: 'apigo-components-models-familymodelpicker-10-familyButton',
    activeFamily: 'apigo-components-models-familymodelpicker-11-activeFamily',
    familyLabel: 'apigo-components-models-familymodelpicker-12-familyLabel',
    familyCount: 'apigo-components-models-familymodelpicker-13-familyCount',
    familyCheckbox: 'apigo-components-models-familymodelpicker-14-familyCheckbox',
    models: 'apigo-components-models-familymodelpicker-15-models',
    modelButton: 'apigo-components-models-familymodelpicker-16-modelButton',
    modelText: 'apigo-components-models-familymodelpicker-17-modelText',
    modelMeta: 'apigo-components-models-familymodelpicker-18-modelMeta',
    disabledModel: 'apigo-components-models-familymodelpicker-19-disabledModel',
    selectedModel: 'apigo-components-models-familymodelpicker-20-selectedModel',
    state: 'apigo-components-models-familymodelpicker-21-state',
    footer: 'apigo-components-models-familymodelpicker-22-footer'
  }) as const

export interface FamilyModelPickerSingleSelection {
  mode: 'single'
  value: string
  onChange: (modelSlug: string) => void
}

export interface FamilyModelPickerMultipleSelection {
  mode: 'multiple'
  value: FamilyModelScope
  onChange: (scope: FamilyModelScope) => void
  allowEmpty?: boolean
  maxSelected?: number
  onRejectEmpty?: () => void
}

export interface FamilyModelPickerFacet {
  key: string
  label: string
  allLabel: string
  options: readonly { label: string; value: string }[]
}

export interface FamilyModelPickerProps<T extends FamilyModelOption = FamilyModelOption> {
  models: readonly T[]
  selection: FamilyModelPickerSingleSelection | FamilyModelPickerMultipleSelection
  ariaLabel: string
  placeholder?: string
  searchPlaceholder?: string
  allModelsLabel?: string
  noModelsLabel?: string
  noResultsLabel?: string
  loadingLabel?: string
  errorLabel?: string
  loading?: boolean
  error?: boolean
  disabled?: boolean
  isModelDisabled?: (model: T) => boolean
  disabledModelLabel?: string
  className?: string
  facets?: readonly FamilyModelPickerFacet[]
}

export function FamilyModelPicker<T extends FamilyModelOption>({
  models,
  selection,
  ariaLabel,
  placeholder,
  searchPlaceholder,
  allModelsLabel,
  noModelsLabel,
  noResultsLabel,
  loadingLabel,
  errorLabel,
  loading = false,
  error = false,
  disabled = false,
  isModelDisabled,
  disabledModelLabel,
  className,
  facets = []
}: FamilyModelPickerProps<T>) {
  const styles = useStyles()
  const { copy } = useI18n()
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [requestedFamily, setRequestedFamily] = useState('')
  const [activeModelSlug, setActiveModelSlug] = useState('')
  const [facetValues, setFacetValues] = useState<Record<string, string>>({})
  const facetModels = useMemo(
    () => filterModelsByFacets(models, facetValues),
    [facetValues, models]
  )
  const groups = useMemo(() => groupModelsByFamily(facetModels, query), [facetModels, query])
  const selectedValueList =
    selection.mode === 'multiple'
      ? effectiveFamilyModelScopeValues(selection.value, models)
      : [selection.value]
  const selectedValues = new Set(selectedValueList)
  const selectedModel =
    selection.mode === 'single' ? models.find(model => model.slug === selection.value) : undefined
  const availableFamilies = new Set(groups.map(group => group.family))
  const activeFamily =
    (availableFamilies.has(requestedFamily) && requestedFamily) ||
    (selectedModel && availableFamilies.has(selectedModel.family) ? selectedModel.family : '') ||
    groups[0]?.family ||
    ''
  const activeGroup = groups.find(group => group.family === activeFamily)
  const maxSelected = selection.mode === 'multiple' ? selection.maxSelected : undefined
  const selectionLimitReached = maxSelected !== undefined && selectedValueList.length >= maxSelected
  const isOptionDisabled = (model: T) =>
    Boolean(isModelDisabled?.(model)) ||
    (selection.mode === 'multiple' && selectionLimitReached && !selectedValues.has(model.slug))
  const enabledActiveModels = activeGroup?.models.filter(model => !isOptionDisabled(model)) ?? []
  const rovingModelSlug = enabledActiveModels.some(model => model.slug === activeModelSlug)
    ? activeModelSlug
    : (enabledActiveModels[0]?.slug ?? activeGroup?.models[0]?.slug ?? '')
  const hasActiveFacet = Object.values(facetValues).some(Boolean)
  const triggerLabel =
    selection.mode === 'multiple'
      ? maxSelected !== undefined
        ? copy(
            `已选择 ${selectedValueList.length}/${maxSelected} 个模型`,
            `${selectedValueList.length}/${maxSelected} models selected`
          )
        : selection.value.kind === 'all'
          ? copy('全部目录模型', 'All catalog models')
          : copy(
              `已选择 ${selection.value.values.length} 个模型`,
              `${selection.value.values.length} models selected`
            )
      : selection.value || allModelsLabel || placeholder || copy('选择模型', 'Choose a model')

  const closePicker = () => {
    setOpen(false)
    setQuery('')
  }

  const selectSingleValue = (nextValue: string) => {
    if (selection.mode !== 'single') return
    selection.onChange(nextValue)
    closePicker()
  }

  const changeMultipleSelection = (scope: FamilyModelScope | null) => {
    if (selection.mode !== 'multiple') return
    if (!scope) {
      if (selection.allowEmpty) {
        selection.onChange({ kind: 'explicit', values: [] })
        return
      }
      selection.onRejectEmpty?.()
      return
    }
    if (
      selection.maxSelected !== undefined &&
      effectiveFamilyModelScopeValues(scope, models).length > selection.maxSelected
    ) {
      return
    }
    selection.onChange(scope)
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
          setFacetValues({})
          setRequestedFamily(selectedModel?.family ?? '')
          setActiveModelSlug(selectedModel?.slug ?? '')
        } else {
          setQuery('')
        }
      }}>
      <PopoverTrigger disableButtonEnhancement>
        <Button
          aria-label={ariaLabel}
          aria-expanded={open}
          className={mergeClasses(styles.trigger, className)}
          disabled={disabled}
          iconPosition="after"
          icon={<ChevronDown size={16} />}>
          <span className={styles.triggerLabel}>
            {selectedModel ? (
              <ModelFamilyLogo className="h-4 w-4 shrink-0" family={selectedModel.family} />
            ) : null}
            <span className="min-w-0 truncate">{triggerLabel}</span>
          </span>
        </Button>
      </PopoverTrigger>
      <PopoverSurface aria-label={ariaLabel} className={styles.surface}>
        <div
          className={styles.toolbar}
          style={facets.length === 0 ? { gridTemplateColumns: 'minmax(0, 1fr)' } : undefined}>
          <SearchBox
            aria-label={searchPlaceholder ?? copy('搜索模型家族或模型', 'Search family or model')}
            className={styles.toolbarControl}
            contentBefore={<Search size={16} />}
            placeholder={searchPlaceholder ?? copy('搜索模型家族或模型', 'Search family or model')}
            value={query}
            onChange={(_, data) => setQuery(data.value)}
          />
          {facets.map(facet => {
            const value = facetValues[facet.key] ?? ''
            const availableValues = new Set(
              models.flatMap(model => model.facets?.[facet.key] ?? [])
            )
            const availableOptions = facet.options.filter(option =>
              availableValues.has(option.value)
            )
            return (
              <Dropdown
                aria-label={facet.label}
                className={styles.toolbarControl}
                key={facet.key}
                selectedOptions={[value || '__all']}
                value={
                  availableOptions.find(option => option.value === value)?.label ?? facet.allLabel
                }
                onOptionSelect={(_, data) => {
                  setFacetValues(current => ({
                    ...current,
                    [facet.key]: data.optionValue === '__all' ? '' : (data.optionValue ?? '')
                  }))
                  setQuery('')
                }}>
                <Option value="__all">{facet.allLabel}</Option>
                {availableOptions.map(option => (
                  <Option key={option.value} text={option.label} value={option.value}>
                    {option.label}
                  </Option>
                ))}
              </Dropdown>
            )
          })}
        </div>

        {selection.mode === 'multiple' ? (
          <div className={styles.scopeBar}>
            <Text size={200} weight="semibold">
              {copy('模型范围', 'Model scope')}
            </Text>
            {maxSelected !== undefined ? (
              <Badge appearance="tint" color="brand">
                {selectedValueList.length}/{maxSelected}
              </Badge>
            ) : selection.value.kind === 'all' ? (
              <Badge appearance="tint" color="brand">
                {copy('全部目录模型（含未来新增）', 'All catalog models, including future models')}
              </Badge>
            ) : (
              <Button
                appearance="subtle"
                size="small"
                onClick={() => selection.onChange({ kind: 'all' })}>
                {copy('恢复全部模型', 'Reset to all models')}
              </Button>
            )}
          </div>
        ) : allModelsLabel ? (
          <Button
            appearance="subtle"
            className={styles.allButton}
            onClick={() => selectSingleValue('')}>
            <span>{allModelsLabel}</span>
            {selection.mode === 'single' && !selection.value ? (
              <Check aria-hidden size={16} />
            ) : null}
          </Button>
        ) : null}

        {loading ? (
          <div
            aria-busy="true"
            aria-label={loadingLabel ?? copy('正在加载模型目录', 'Loading model catalog')}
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
        ) : error && models.length === 0 ? (
          <Text className={styles.state}>
            {errorLabel ?? copy('模型目录加载失败', 'Failed to load model catalog')}
          </Text>
        ) : groups.length === 0 ? (
          <Text className={styles.state}>
            {query || Object.values(facetValues).some(Boolean)
              ? (noResultsLabel ?? copy('没有匹配的模型', 'No matching models'))
              : (noModelsLabel ?? copy('当前没有可用模型', 'No models are currently available'))}
          </Text>
        ) : (
          <div className={styles.picker}>
            <div
              aria-label={copy('模型家族', 'Model families')}
              className={styles.families}
              role="group">
              {groups.map(group => {
                const familyModels = facetModels.filter(model => model.family === group.family)
                const selectedCount = familyModels.filter(model =>
                  selectedValues.has(model.slug)
                ).length
                const familyChecked =
                  selectedCount === 0
                    ? false
                    : selectedCount === familyModels.length
                      ? true
                      : 'mixed'
                return (
                  <div className={styles.familyRow} key={group.family}>
                    <Button
                      appearance="subtle"
                      aria-pressed={group.family === activeFamily}
                      className={mergeClasses(
                        styles.familyButton,
                        group.family === activeFamily && styles.activeFamily
                      )}
                      onClick={() => setRequestedFamily(group.family)}>
                      <ModelFamilyLogo className="h-4 w-4" family={group.family} />
                      <span className={styles.familyLabel}>{group.family}</span>
                      <span className={styles.familyCount}>
                        {selection.mode === 'multiple'
                          ? `${selectedCount}/${familyModels.length}`
                          : group.models.length}
                      </span>
                    </Button>
                    {selection.mode === 'multiple' && maxSelected === undefined ? (
                      <Checkbox
                        aria-label={copy(
                          hasActiveFacet
                            ? `切换当前筛选条件下 ${group.family} 的模型`
                            : `切换 ${group.family} 的全部模型`,
                          hasActiveFacet
                            ? `Toggle filtered ${group.family} models`
                            : `Toggle all ${group.family} models`
                        )}
                        checked={familyChecked}
                        className={styles.familyCheckbox}
                        onChange={() =>
                          changeMultipleSelection(
                            toggleFamilyInScope(selection.value, models, group.family, facetModels)
                          )
                        }
                      />
                    ) : null}
                  </div>
                )
              })}
            </div>
            <div
              aria-label={`${ariaLabel}: ${activeFamily}`}
              aria-multiselectable={selection.mode === 'multiple' || undefined}
              className={styles.models}
              role="listbox">
              {activeGroup?.models.map(model => {
                const isSelected = selectedValues.has(model.slug)
                const modelDisabled = isOptionDisabled(model)
                return (
                  <Button
                    appearance="subtle"
                    aria-disabled={modelDisabled}
                    aria-selected={isSelected}
                    className={mergeClasses(
                      styles.modelButton,
                      isSelected && styles.selectedModel,
                      modelDisabled && styles.disabledModel
                    )}
                    data-model-option
                    data-model-slug={model.slug}
                    key={model.slug}
                    role="option"
                    tabIndex={model.slug === rovingModelSlug ? 0 : -1}
                    title={model.name ? `${model.slug} · ${model.name}` : model.slug}
                    onClick={() => {
                      if (modelDisabled) return
                      if (selection.mode === 'multiple') {
                        changeMultipleSelection(
                          toggleFamilyModelInScope(selection.value, models, model.slug)
                        )
                      } else {
                        selectSingleValue(model.slug)
                      }
                    }}
                    onKeyDown={event => {
                      if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return
                      event.preventDefault()
                      const options =
                        event.currentTarget.parentElement?.querySelectorAll<HTMLButtonElement>(
                          '[data-model-option]'
                        )
                      if (!options?.length) return
                      const currentIndex = Array.from(options).indexOf(event.currentTarget)
                      const nextIndex =
                        event.key === 'Home'
                          ? 0
                          : event.key === 'End'
                            ? options.length - 1
                            : event.key === 'ArrowDown'
                              ? Math.min(currentIndex + 1, options.length - 1)
                              : Math.max(currentIndex - 1, 0)
                      const nextSlug = options[nextIndex]?.dataset.modelSlug
                      if (nextSlug) setActiveModelSlug(nextSlug)
                      options[nextIndex]?.focus()
                    }}
                    onFocus={() => setActiveModelSlug(model.slug)}>
                    <span className={styles.modelText}>{model.slug}</span>
                    {modelDisabled && disabledModelLabel ? (
                      <span className={styles.modelMeta}>{disabledModelLabel}</span>
                    ) : selection.mode === 'single' && isSelected ? (
                      <Check aria-hidden size={16} />
                    ) : null}
                  </Button>
                )
              })}
            </div>
          </div>
        )}

        {selection.mode === 'multiple' ? (
          <div className={styles.footer}>
            <Text aria-live="polite" size={200} style={{ color: tokens.colorNeutralForeground3 }}>
              {copy(
                maxSelected === undefined
                  ? `已选择 ${selectedValueList.length} 个模型`
                  : `已选择 ${selectedValueList.length}/${maxSelected} 个模型`,
                maxSelected === undefined
                  ? `${selectedValueList.length} models selected`
                  : `${selectedValueList.length}/${maxSelected} models selected`
              )}
            </Text>
            <Button appearance="subtle" size="small" onClick={closePicker}>
              {copy('完成', 'Done')}
            </Button>
          </div>
        ) : null}
      </PopoverSurface>
    </Popover>
  )
}
