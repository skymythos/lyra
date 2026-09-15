import './QueryFilterBar.styles.css'
import { Badge, Spinner, Tag, TagGroup, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { DrawerBody, DrawerHeader, DrawerHeaderTitle, OverlayDrawer } from '@/components/ui/dialog'
import { Popover, PopoverSurface, PopoverTrigger } from '@/components/ui/popover'
import { Input } from '@/components/ui/forms'
import { mergeClasses } from '@/components/ui/utils'
import { tokens } from '@/components/ui/tokens'
import { Filter, Search, X } from 'lucide-react'
import { useEffect, useState, type FormEvent, type ReactNode } from 'react'

import type { DateTimeRangeValue } from './dateTimeRange'
import { ConsoleInlineFilterBar } from './ConsoleInlineFilterBar'
import { DateTimeRangePicker } from './DateTimeRangePicker'

export interface QueryFilterTag {
  id: string
  label: string
  value: string
}

interface QueryFilterBarProps {
  searchValue: string
  searchLabel: string
  searchPlaceholder: string
  filterLabel: string
  filterHeading: string
  appliedFiltersLabel: string
  clearAllLabel: string
  applyLabel: string
  resetLabel: string
  closeLabel: string
  overflowFiltersLabel: string
  tags: QueryFilterTag[]
  filterContent: ReactNode
  loading?: boolean
  inline?: boolean
  timeRange?: DateTimeRangeValue
  onSearchValueChange: (value: string) => void
  onTimeRangeChange?: (value: DateTimeRangeValue) => void
  onRemoveFilter: (id: string) => void
  onClearAll: () => void
  onResetFilters: () => void
  onApply: () => void
  onFilterOpen?: () => void
  onCancelFilters: () => void
}

const useStyles = () => ({
  "card": "apigo-features-console-components-queryfilterbar-0-card",
  "form": "apigo-features-console-components-queryfilterbar-1-form",
  "inlineForm": "apigo-features-console-components-queryfilterbar-2-inlineForm",
  "controls": "apigo-features-console-components-queryfilterbar-3-controls",
  "inlineControls": "apigo-features-console-components-queryfilterbar-4-inlineControls",
  "search": "apigo-features-console-components-queryfilterbar-5-search",
  "inlineSearch": "apigo-features-console-components-queryfilterbar-6-inlineSearch",
  "time": "apigo-features-console-components-queryfilterbar-7-time",
  "inlineTime": "apigo-features-console-components-queryfilterbar-8-inlineTime",
  "inlineControl": "apigo-features-console-components-queryfilterbar-9-inlineControl",
  "filterButton": "apigo-features-console-components-queryfilterbar-10-filterButton",
  "searchButton": "apigo-features-console-components-queryfilterbar-11-searchButton",
  "tagRow": "apigo-features-console-components-queryfilterbar-12-tagRow",
  "inlineTagRow": "apigo-features-console-components-queryfilterbar-13-inlineTagRow",
  "tagLabel": "apigo-features-console-components-queryfilterbar-14-tagLabel",
  "tagGroup": "apigo-features-console-components-queryfilterbar-15-tagGroup",
  "tag": "apigo-features-console-components-queryfilterbar-16-tag",
  "clearButton": "apigo-features-console-components-queryfilterbar-17-clearButton",
  "surface": "apigo-features-console-components-queryfilterbar-18-surface",
  "panel": "apigo-features-console-components-queryfilterbar-19-panel",
  "panelActions": "apigo-features-console-components-queryfilterbar-20-panelActions",
  "drawerBody": "apigo-features-console-components-queryfilterbar-21-drawerBody"
} as const)

function useNarrowViewport() {
  const [narrow, setNarrow] = useState(
    () => typeof window !== 'undefined' && window.matchMedia('(max-width: 720px)').matches
  )

  useEffect(() => {
    const media = window.matchMedia('(max-width: 720px)')
    const update = () => setNarrow(media.matches)
    update()
    media.addEventListener('change', update)
    return () => media.removeEventListener('change', update)
  }, [])

  return narrow
}

export function QueryFilterBar({
  searchValue,
  searchLabel,
  searchPlaceholder,
  filterLabel,
  filterHeading,
  appliedFiltersLabel,
  clearAllLabel,
  applyLabel,
  resetLabel,
  closeLabel,
  overflowFiltersLabel,
  tags,
  filterContent,
  loading = false,
  inline = false,
  timeRange,
  onSearchValueChange,
  onTimeRangeChange,
  onRemoveFilter,
  onClearAll,
  onResetFilters,
  onApply,
  onFilterOpen,
  onCancelFilters
}: QueryFilterBarProps) {
  const styles = useStyles()
  const narrow = useNarrowViewport()
  const [filterOpen, setFilterOpen] = useState(false)

  const setOpen = (open: boolean) => {
    if (open) onFilterOpen?.()
    if (!open) onCancelFilters()
    setFilterOpen(open)
  }

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    onApply()
  }

  const applyAndClose = () => {
    onApply()
    setFilterOpen(false)
  }
  const visibleTags = tags.slice(0, 4)
  const overflowTagCount = tags.length - visibleTags.length

  const filterButton = (
    <Button
      appearance="secondary"
      className={mergeClasses(styles.filterButton, inline && styles.inlineControl)}
      icon={<Filter size={16} />}
      type="button"
      onClick={narrow ? () => setOpen(true) : undefined}>
      {filterLabel}
      {tags.length ? <Badge size="small">{tags.length}</Badge> : null}
    </Button>
  )

  const panel = (
    <div className={styles.panel}>
      {!narrow ? (
        <Text size={400} weight="semibold">
          {filterHeading}
        </Text>
      ) : null}
      {filterContent}
      <div className={styles.panelActions}>
        <Button appearance="subtle" type="button" onClick={onResetFilters}>
          {resetLabel}
        </Button>
        <Button appearance="primary" type="button" onClick={applyAndClose}>
          {applyLabel}
        </Button>
      </div>
    </div>
  )

  const form = (
    <form
      className={mergeClasses(styles.form, inline && styles.inlineForm)}
      onSubmit={handleSubmit}>
      <div className={mergeClasses(styles.controls, inline && styles.inlineControls)}>
        <Input
          aria-label={searchLabel}
          className={mergeClasses(
            styles.search,
            inline && styles.inlineSearch,
            inline && styles.inlineControl
          )}
          contentBefore={
            <Search aria-hidden size={16} style={{ color: tokens.colorNeutralForeground3 }} />
          }
          placeholder={searchPlaceholder}
          type="search"
          value={searchValue}
          onChange={(_, data) => onSearchValueChange(data.value)}
        />
        {timeRange && onTimeRangeChange ? (
          <div className={mergeClasses(styles.time, inline && styles.inlineTime)}>
            <DateTimeRangePicker value={timeRange} onChange={onTimeRangeChange} />
          </div>
        ) : null}
        {narrow ? (
          <>
            {filterButton}
            <OverlayDrawer
              open={filterOpen}
              position="end"
              size="small"
              onOpenChange={(_, data) => setOpen(data.open)}>
              <DrawerHeader>
                <DrawerHeaderTitle
                  action={
                    <Button
                      appearance="subtle"
                      aria-label={closeLabel}
                      icon={<X size={18} />}
                      type="button"
                      onClick={() => setOpen(false)}
                    />
                  }>
                  {filterHeading}
                </DrawerHeaderTitle>
              </DrawerHeader>
              <DrawerBody className={styles.drawerBody}>{panel}</DrawerBody>
            </OverlayDrawer>
          </>
        ) : (
          <Popover
            open={filterOpen}
            positioning="below-end"
            onOpenChange={(_, data) => setOpen(data.open)}>
            <PopoverTrigger disableButtonEnhancement>{filterButton}</PopoverTrigger>
            <PopoverSurface aria-label={filterHeading} className={styles.surface}>
              {panel}
            </PopoverSurface>
          </Popover>
        )}
        <Button
          appearance="primary"
          className={mergeClasses(styles.searchButton, inline && styles.inlineControl)}
          disabled={loading}
          icon={loading ? <Spinner size="tiny" /> : <Search size={16} />}
          type="submit">
          {searchLabel}
        </Button>
      </div>

      {tags.length ? (
        <div className={mergeClasses(styles.tagRow, inline && styles.inlineTagRow)}>
          <Text className={styles.tagLabel} size={200}>
            {appliedFiltersLabel}
          </Text>
          <TagGroup
            className={styles.tagGroup}
            aria-label={appliedFiltersLabel}
            onDismiss={(_, data) => onRemoveFilter(String(data.value))}>
            {visibleTags.map(tag => (
              <Tag
                dismissible
                className={styles.tag}
                key={tag.id}
                title={`${tag.label}: ${tag.value}`}
                value={tag.id}>
                {tag.label}: {tag.value}
              </Tag>
            ))}
            {overflowTagCount ? (
              <Badge appearance="tint" title={`${overflowTagCount} ${overflowFiltersLabel}`}>
                +{overflowTagCount}
              </Badge>
            ) : null}
          </TagGroup>
          <Button
            appearance="subtle"
            className={styles.clearButton}
            size="small"
            type="button"
            onClick={onClearAll}>
            {clearAllLabel}
          </Button>
        </div>
      ) : null}
    </form>
  )

  if (inline) {
    return <ConsoleInlineFilterBar ariaLabel={searchLabel}>{form}</ConsoleInlineFilterBar>
  }

  // Standalone root renders as an independent panel block above the table,
  // matching the health-page filter layout; the inline variant keeps the
  // compact header toolbar.
  return <div className={mergeClasses('workspace-panel', styles.card)}>{form}</div>
}
