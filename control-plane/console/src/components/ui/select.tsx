import { usePortalContainer } from './portal'
import * as React from 'react'
import * as SelectPrimitive from '@radix-ui/react-select'
import { OverlayBoundary, canDismissOnDocument, useOverlayDismissal } from './overlay-boundary'
import * as PopoverPrimitive from '@radix-ui/react-popover'
import { Popup as TDesignPopup } from 'tdesign-react/cjs/popup/index.js'
import { Command } from 'cmdk'
import { Check, ChevronDown, ChevronUp } from 'lucide-react'
import { cn } from './utils'
import { FieldContext } from './forms'

const EMPTY_VALUE = '__apigo_empty_selection__'
const PopupControl: React.ElementType = TDesignPopup
const selectTriggerClass =
  'ui-select-trigger inline-flex w-fit items-center justify-between gap-2 rounded-ui-md border border-ui-input bg-transparent px-3 py-2 text-sm whitespace-nowrap shadow-xs transition-[color,box-shadow] outline-none focus-visible:border-ui-ring focus-visible:ring-[3px] focus-visible:ring-ui-ring/50 disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-ui-destructive aria-invalid:ring-ui-destructive/20 data-[placeholder]:text-ui-muted-foreground data-[size=medium]:h-9 data-[size=small]:h-8 data-[size=large]:h-10 [&>[data-slot=select-value]]:line-clamp-1 [&>[data-slot=select-value]]:flex [&>[data-slot=select-value]]:items-center [&>[data-slot=select-value]]:gap-2 [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0 [&_svg]:text-ui-muted-foreground'
const selectContentClass =
  'ui-select-content relative z-50 max-h-[var(--radix-select-content-available-height)] min-w-32 max-w-[calc(100vw-1.5rem)] origin-[var(--radix-select-content-transform-origin)] overflow-x-hidden overflow-y-auto rounded-ui-md border border-ui-border bg-ui-popover text-sm text-ui-popover-foreground shadow-md outline-none data-[side=bottom]:slide-in-from-top-2 data-[side=left]:slide-in-from-right-2 data-[side=right]:slide-in-from-left-2 data-[side=top]:slide-in-from-bottom-2 data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=closed]:zoom-out-95 data-[state=open]:animate-in data-[state=open]:fade-in-0 data-[state=open]:zoom-in-95'
// Base item styling shared by Radix Select and cmdk Combobox options. The
// disabled rules live in selectItemClass only: Radix omits data-disabled
// entirely when enabled, but cmdk renders data-disabled="false", which the
// presence selector would wrongly match — command items therefore take the
// disabled look from the React prop instead (see Option).
const selectItemBase =
  'ui-select-item relative flex w-full cursor-default items-center gap-2 rounded-ui-sm py-1.5 pr-8 pl-2 text-sm outline-none select-none focus:bg-ui-accent focus:text-ui-accent-foreground data-[highlighted]:bg-ui-accent data-[highlighted]:text-ui-accent-foreground data-[selected=true]:bg-ui-accent data-[state=checked]:bg-ui-accent [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0 [&_svg]:text-ui-muted-foreground'
const selectItemClass = `${selectItemBase} data-[disabled]:pointer-events-none data-[disabled]:opacity-50`
export interface OptionProps extends React.HTMLAttributes<HTMLDivElement> {
  value?: string
  text?: string
  disabled?: boolean
}
const OptionMode = React.createContext<'select' | 'command'>('select')
const SelectionContext = React.createContext<{
  selected: string[]
  choose: (value: string, text: string) => void
}>({ selected: [], choose: () => {} })
function textContent(node: React.ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node)
  if (Array.isArray(node)) return node.map(textContent).join('')
  if (React.isValidElement<{ children?: React.ReactNode }>(node))
    return textContent(node.props.children)
  return ''
}
function collectOptions(children: React.ReactNode): OptionProps[] | null {
  const result: OptionProps[] = []
  const visit = (nodes: React.ReactNode): boolean =>
    React.Children.toArray(nodes).every(node => {
      if (!React.isValidElement(node)) return false
      if (node.type === React.Fragment)
        return visit((node.props as { children?: React.ReactNode }).children)
      if (node.type !== Option) return false
      result.push(node.props as OptionProps)
      return true
    })
  return visit(children) ? result : null
}
function BubbleSelect({
  name,
  form,
  disabled,
  value,
  options
}: {
  name?: string
  form?: string
  disabled?: boolean
  value?: string
  options: OptionProps[]
}) {
  const ref = React.useRef<HTMLSelectElement>(null)
  const previous = React.useRef(value)
  React.useEffect(() => {
    if (!ref.current) return
    const changed = previous.current !== value
    previous.current = value
    const setter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
    if (changed || ref.current.value !== (value ?? '')) setter?.call(ref.current, value ?? '')
    if (changed) ref.current.dispatchEvent(new Event('change', { bubbles: true }))
  }, [value, options])
  return (
    <select
      ref={ref}
      name={name}
      form={form}
      disabled={disabled}
      defaultValue={value ?? ''}
      aria-hidden="true"
      tabIndex={-1}
      style={{ position: 'absolute', opacity: 0, pointerEvents: 'none', width: 1, height: 1 }}>
      <option value="" />
      {options.map((option, index) => (
        <option
          key={index}
          value={option.value ?? option.text ?? textContent(option.children)}
          disabled={option.disabled}>
          {option.text ?? textContent(option.children)}
        </option>
      ))}
    </select>
  )
}
export function Option({ value, text, className, children, disabled, ...props }: OptionProps) {
  const mode = React.useContext(OptionMode)
  const selection = React.useContext(SelectionContext)
  const optionText = text ?? textContent(children)
  const optionValue = value ?? optionText
  if (mode === 'command')
    return (
      <Command.Item
        data-slot="select-item"
        {...props}
        disabled={disabled}
        value={optionValue || EMPTY_VALUE}
        keywords={[optionText]}
        onSelect={() => selection.choose(optionValue, optionText)}
        className={cn(selectItemBase, disabled && 'pointer-events-none opacity-50', className)}
        aria-selected={selection.selected.includes(optionValue)}>
        <span
          data-slot="select-item-indicator"
          className="ui-select-indicator absolute right-2 flex size-3.5 items-center justify-center">
          {selection.selected.includes(optionValue) ? <Check size={14} /> : null}
        </span>
        {children}
      </Command.Item>
    )
  return (
    <SelectPrimitive.Item
      data-slot="select-item"
      {...props}
      disabled={disabled}
      value={optionValue || EMPTY_VALUE}
      textValue={optionText}
      className={cn(selectItemClass, className)}>
      <span
        data-slot="select-item-indicator"
        className="ui-select-indicator absolute right-2 flex size-3.5 items-center justify-center">
        <SelectPrimitive.ItemIndicator>
          <Check size={14} />
        </SelectPrimitive.ItemIndicator>
      </span>
      <SelectPrimitive.ItemText>{children}</SelectPrimitive.ItemText>
    </SelectPrimitive.Item>
  )
}
export interface OptionOnSelectData {
  optionValue?: string
  optionText?: string
  selectedOptions: string[]
}
export interface DropdownProps extends Omit<
  React.ButtonHTMLAttributes<HTMLButtonElement>,
  'value' | 'defaultValue' | 'onChange'
> {
  selectedOptions?: string[]
  defaultSelectedOptions?: string[]
  value?: string
  defaultValue?: string
  placeholder?: string
  onOptionSelect?: (event: Event, data: OptionOnSelectData) => void
  onOpenChange?: (event: Event, data: { open: boolean }) => void
  open?: boolean
  size?: 'small' | 'medium' | 'large'
  appearance?: 'outline' | 'underline' | 'filled-darker' | 'filled-lighter'
  inlinePopup?: boolean
  positioning?: unknown
  listbox?: React.HTMLAttributes<HTMLDivElement>
}
export function Dropdown({
  selectedOptions,
  defaultSelectedOptions,
  value,
  defaultValue,
  placeholder,
  onOptionSelect,
  onOpenChange,
  open,
  size,
  appearance,
  inlinePopup: _inlinePopup,
  positioning: _positioning,
  listbox,
  className,
  children,
  disabled,
  name,
  id,
  ...props
}: DropdownProps) {
  const field = React.useContext(FieldContext)
  const portalContainer = usePortalContainer()
  const triggerRef = React.useRef<HTMLButtonElement>(null)
  const [overlayId] = React.useState(() => Symbol('dropdown'))
  const listId = React.useId()
  const [localOpen, setLocalOpen] = React.useState(false)
  const [localSelection, setLocalSelection] = React.useState(defaultSelectedOptions?.[0])
  const [activeIndex, setActiveIndex] = React.useState(-1)
  const typeahead = React.useRef('')
  const typeaheadTimer = React.useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const options = collectOptions(children)
  const canUsePopup = options !== null && !props.onKeyDown && !props.onClick && !listbox?.onKeyDown
  const selected = selectedOptions ? selectedOptions[0] : localSelection
  const visible = open ?? localOpen
  const visibleRef = React.useRef(visible)
  visibleRef.current = visible
  const optionValue = (option: OptionProps) =>
    option.value ?? option.text ?? textContent(option.children)
  const optionId = (index: number) => options?.[index]?.id ?? `${listId}-${index}`
  const selectedOption = options?.find(option => optionValue(option) === selected)
  const setVisible = (next: boolean) => {
    if (next === visibleRef.current) return
    visibleRef.current = next
    setLocalOpen(next)
    onOpenChange?.(new Event('change'), { open: next })
    if (next && options) {
      const selectedIndex = options.findIndex(
        option => optionValue(option) === selected && !option.disabled
      )
      setActiveIndex(
        selectedIndex >= 0 ? selectedIndex : options.findIndex(option => !option.disabled)
      )
    }
  }
  const choose = (index: number) => {
    const option = options?.[index]
    if (!option || option.disabled) return
    const next = optionValue(option)
    setLocalSelection(next)
    onOptionSelect?.(new Event('change'), { optionValue: next, selectedOptions: [next] })
    setVisible(false)
    triggerRef.current?.focus()
  }
  useOverlayDismissal(
    visible && canUsePopup,
    overlayId,
    () => triggerRef.current,
    reason => {
      setVisible(false)
      if (reason === 'escape') triggerRef.current?.focus()
    }
  )
  React.useEffect(
    () => () => {
      if (typeaheadTimer.current) clearTimeout(typeaheadTimer.current)
    },
    []
  )
  React.useEffect(() => {
    if (visible && activeIndex >= 0)
      document.getElementById(optionId(activeIndex))?.scrollIntoView({ block: 'nearest' })
  })
  React.useEffect(() => {
    if (
      !visible ||
      !options ||
      (activeIndex >= 0 && activeIndex < options.length && !options[activeIndex].disabled)
    )
      return
    const next = options.findIndex(option => !option.disabled)
    if (next !== activeIndex) setActiveIndex(next)
  })
  if (options && canUsePopup) {
    const move = (direction: number) => {
      if (!options.length) return
      let index = activeIndex
      for (let count = 0; count < options.length; count++) {
        index = (index + direction + options.length) % options.length
        if (!options[index].disabled) {
          setActiveIndex(index)
          break
        }
      }
    }
    return (
      <>
        <PopupControl
          attach={() =>
            triggerRef.current?.closest('[data-slot="dialog-content"]') ??
            portalContainer ??
            document.body
          }
          trigger="click"
          placement="bottom-left"
          visible={visible}
          disabled={disabled}
          destroyOnClose
          overlayInnerClassName={cn(selectContentClass, listbox?.className)}
          overlayInnerStyle={(trigger: HTMLElement) => ({
            minWidth: `${trigger.offsetWidth}px`,
            maxHeight: 'min(20rem, calc(100vh - 1.5rem))',
            overflowY: 'auto'
          })}
          onVisibleChange={(next: boolean, context: { trigger?: string }) => {
            if (!next && context.trigger === 'document' && !canDismissOnDocument(overlayId)) return
            setVisible(next)
          }}
          content={
            <OverlayBoundary active={visible} id={overlayId}>
              <div {...listbox} id={listId} role="listbox" className="ui-select-viewport p-1">
                {options.map((option, index) => {
                  const {
                    value: _value,
                    text: _text,
                    disabled: optionDisabled,
                    className: optionClassName,
                    children: optionChildren,
                    onClick: optionClick,
                    onMouseMove: optionMouseMove,
                    ...optionProps
                  } = option
                  const optionSelected = optionValue(option) === selected
                  return (
                    <div
                      {...optionProps}
                      key={`${optionValue(option)}-${index}`}
                      id={optionId(index)}
                      role="option"
                      aria-selected={optionSelected}
                      aria-disabled={optionDisabled || undefined}
                      data-selected={index === activeIndex}
                      className={cn(
                        selectItemBase,
                        optionDisabled && 'pointer-events-none opacity-50',
                        optionClassName
                      )}
                      onMouseMove={event => {
                        optionMouseMove?.(event)
                        if (!event.defaultPrevented && !optionDisabled) setActiveIndex(index)
                      }}
                      onClick={event => {
                        optionClick?.(event)
                        if (!event.defaultPrevented) choose(index)
                      }}>
                      <span
                        data-slot="select-item-indicator"
                        className="ui-select-indicator absolute right-2 flex size-3.5 items-center justify-center">
                        {optionSelected ? <Check size={14} /> : null}
                      </span>
                      {optionChildren}
                    </div>
                  )
                })}
              </div>
            </OverlayBoundary>
          }>
          <button
            {...props}
            ref={triggerRef}
            type="button"
            id={id ?? field?.id}
            disabled={disabled}
            role="combobox"
            aria-expanded={visible}
            aria-controls={visible ? listId : undefined}
            aria-activedescendant={visible && activeIndex >= 0 ? optionId(activeIndex) : undefined}
            aria-describedby={
              [field?.description, props['aria-describedby']].filter(Boolean).join(' ') || undefined
            }
            aria-invalid={field?.invalid || props['aria-invalid'] || undefined}
            className={cn(selectTriggerClass, className)}
            data-slot="select-trigger"
            data-size={size ?? 'medium'}
            data-appearance={appearance}
            onKeyDown={event => {
              props.onKeyDown?.(event)
              if (event.defaultPrevented) return
              if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
                event.preventDefault()
                if (!visible) setVisible(true)
                else move(event.key === 'ArrowDown' ? 1 : -1)
              } else if (event.key === 'Home' && visible) {
                event.preventDefault()
                setActiveIndex(options.findIndex(option => !option.disabled))
              } else if (event.key === 'End' && visible) {
                event.preventDefault()
                for (let index = options.length - 1; index >= 0; index--)
                  if (!options[index].disabled) {
                    setActiveIndex(index)
                    break
                  }
              } else if ((event.key === 'Enter' || event.key === ' ') && visible) {
                event.preventDefault()
                choose(activeIndex)
              } else if (event.key === 'Escape' && visible) {
                event.preventDefault()
                event.stopPropagation()
                setVisible(false)
              } else if (event.key === 'Tab' && visible) setVisible(false)
              else if (
                event.key.length === 1 &&
                event.key !== ' ' &&
                !event.ctrlKey &&
                !event.metaKey &&
                !event.altKey
              ) {
                typeahead.current += event.key.toLocaleLowerCase()
                if (typeaheadTimer.current) clearTimeout(typeaheadTimer.current)
                typeaheadTimer.current = setTimeout(() => {
                  typeahead.current = ''
                }, 700)
                const match = options.findIndex(
                  option =>
                    !option.disabled &&
                    (option.text ?? textContent(option.children))
                      .toLocaleLowerCase()
                      .startsWith(typeahead.current)
                )
                if (match >= 0) {
                  event.preventDefault()
                  if (!visible) setVisible(true)
                  setActiveIndex(match)
                }
              }
            }}>
            <span data-slot="select-value">
              {value || defaultValue || selectedOption?.children || placeholder}
            </span>
            <ChevronDown size={16} />
          </button>
        </PopupControl>
        <BubbleSelect
          name={name}
          form={props.form}
          disabled={disabled}
          value={selected}
          options={options}
        />
      </>
    )
  }
  return (
    <SelectPrimitive.Root
      data-slot="select"
      value={
        selectedOptions ? (selectedOptions[0] === '' ? EMPTY_VALUE : selectedOptions[0]) : undefined
      }
      defaultValue={defaultSelectedOptions?.[0] === '' ? EMPTY_VALUE : defaultSelectedOptions?.[0]}
      disabled={disabled}
      name={name}
      open={open}
      onOpenChange={next => onOpenChange?.(new Event('change'), { open: next })}
      onValueChange={next => {
        const optionValue = next === EMPTY_VALUE ? '' : next
        onOptionSelect?.(new Event('change'), { optionValue, selectedOptions: [optionValue] })
      }}>
      <SelectPrimitive.Trigger
        data-slot="select-trigger"
        {...props}
        id={id ?? field?.id}
        aria-describedby={field?.description}
        aria-invalid={field?.invalid || undefined}
        className={cn(selectTriggerClass, className)}
        data-size={size ?? 'medium'}
        data-appearance={appearance}>
        <SelectPrimitive.Value data-slot="select-value" placeholder={placeholder}>
          {value || defaultValue || undefined}
        </SelectPrimitive.Value>
        <SelectPrimitive.Icon
          data-slot="select-icon"
          className="ui-select-chevron inline-flex shrink-0 items-center text-ui-muted-foreground">
          <ChevronDown size={16} />
        </SelectPrimitive.Icon>
      </SelectPrimitive.Trigger>
      <SelectPrimitive.Portal container={portalContainer}>
        <SelectPrimitive.Content
          data-slot="select-content"
          {...listbox}
          position="popper"
          sideOffset={5}
          collisionPadding={12}
          className={cn(selectContentClass, listbox?.className)}>
          <SelectPrimitive.ScrollUpButton
            data-slot="select-scroll-up-button"
            className="ui-select-scroll flex cursor-default items-center justify-center py-1">
            <ChevronUp size={16} />
          </SelectPrimitive.ScrollUpButton>
          <SelectPrimitive.Viewport data-slot="select-viewport" className="ui-select-viewport p-1">
            <OptionMode.Provider value="select">{children}</OptionMode.Provider>
          </SelectPrimitive.Viewport>
          <SelectPrimitive.ScrollDownButton
            data-slot="select-scroll-down-button"
            className="ui-select-scroll flex cursor-default items-center justify-center py-1">
            <ChevronDown size={16} />
          </SelectPrimitive.ScrollDownButton>
        </SelectPrimitive.Content>
      </SelectPrimitive.Portal>
    </SelectPrimitive.Root>
  )
}
export interface ComboboxProps extends Omit<
  DropdownProps,
  'onChange' | 'onKeyDown' | 'onBlur' | 'onFocus'
> {
  autoComplete?: string
  multiselect?: boolean
  freeform?: boolean
  onChange?: React.ChangeEventHandler<HTMLInputElement>
  onKeyDown?: React.KeyboardEventHandler<HTMLInputElement>
  onBlur?: React.FocusEventHandler<HTMLInputElement>
  onFocus?: React.FocusEventHandler<HTMLInputElement>
}
export function Combobox({
  selectedOptions = [],
  value,
  placeholder,
  onOptionSelect,
  onChange,
  onKeyDown,
  onBlur,
  onFocus,
  multiselect,
  freeform: _freeform,
  className,
  style,
  children,
  disabled,
  id,
  size,
  appearance,
  defaultSelectedOptions: _defaultSelectedOptions,
  defaultValue,
  inlinePopup: _inlinePopup,
  positioning: _positioning,
  listbox,
  onOpenChange,
  open: controlledOpen,
  ...props
}: ComboboxProps) {
  const field = React.useContext(FieldContext)
  const portalContainer = usePortalContainer()
  const [localOpen, setOpen] = React.useState(false)
  const open = controlledOpen ?? localOpen
  const openRef = React.useRef(open)
  openRef.current = open
  const updateOpen = (next: boolean) => {
    if (next === openRef.current) return
    openRef.current = next
    setOpen(next)
    onOpenChange?.(new Event('change'), { open: next })
  }
  const [query, setQuery] = React.useState(defaultValue ?? '')
  const inputRef = React.useRef<HTMLInputElement>(null)
  const [overlayId] = React.useState(() => Symbol('combobox'))
  const listId = React.useId()
  const [activeIndex, setActiveIndex] = React.useState(-1)
  const options = collectOptions(children)
  const canUsePopup = options !== null && Boolean(onChange) && !onKeyDown && !listbox?.onKeyDown
  const optionId = (index: number) => options?.[index]?.id ?? `${listId}-${index}`
  const choose = (optionValue: string, optionText: string) => {
    const selected = multiselect
      ? selectedOptions.includes(optionValue)
        ? selectedOptions.filter(item => item !== optionValue)
        : [...selectedOptions, optionValue]
      : [optionValue]
    onOptionSelect?.(new Event('change'), { optionValue, optionText, selectedOptions: selected })
    if (!multiselect) updateOpen(false)
    inputRef.current?.focus()
  }
  useOverlayDismissal(
    open && canUsePopup,
    overlayId,
    () => inputRef.current?.parentElement ?? inputRef.current,
    reason => {
      updateOpen(false)
      if (reason === 'escape') inputRef.current?.focus()
    }
  )
  React.useEffect(() => {
    if (
      !open ||
      !options ||
      (activeIndex >= 0 && activeIndex < options.length && !options[activeIndex].disabled)
    )
      return
    const selectedIndex = options.findIndex(
      option =>
        !option.disabled &&
        selectedOptions.includes(option.value ?? option.text ?? textContent(option.children))
    )
    const next = selectedIndex >= 0 ? selectedIndex : options.findIndex(option => !option.disabled)
    if (next !== activeIndex) setActiveIndex(next)
  })
  React.useEffect(() => {
    if (open && activeIndex >= 0)
      document.getElementById(optionId(activeIndex))?.scrollIntoView({ block: 'nearest' })
  })
  if (options && canUsePopup) {
    const move = (direction: number) => {
      if (!options.length) return
      let index = activeIndex
      for (let count = 0; count < options.length; count++) {
        index = (index + direction + options.length) % options.length
        if (!options[index].disabled) {
          setActiveIndex(index)
          break
        }
      }
    }
    return (
      <PopupControl
        attach={() =>
          inputRef.current?.closest('[data-slot="dialog-content"]') ??
          portalContainer ??
          document.body
        }
        trigger="context-menu"
        placement="bottom-left"
        visible={open}
        disabled={disabled}
        destroyOnClose
        overlayInnerClassName={cn(selectContentClass, 'ui-combobox-content', listbox?.className)}
        overlayInnerStyle={(trigger: HTMLElement) => ({
          minWidth: `${trigger.offsetWidth}px`,
          maxHeight: 'min(20rem, calc(100vh - 1.5rem))',
          overflowY: 'auto'
        })}
        onVisibleChange={(next: boolean, context: { trigger?: string }) => {
          if (!next && context.trigger === 'document' && !canDismissOnDocument(overlayId)) return
          updateOpen(next)
        }}
        content={
          <OverlayBoundary active={open} id={overlayId}>
            <div
              {...listbox}
              id={listId}
              role="listbox"
              aria-multiselectable={multiselect || undefined}
              className="ui-select-viewport p-1">
              {options.map((option, index) => {
                const {
                  value: optionValue,
                  text,
                  disabled: optionDisabled,
                  className: optionClassName,
                  children: optionChildren,
                  onClick: optionClick,
                  onMouseDown: optionMouseDown,
                  onMouseMove: optionMouseMove,
                  ...optionProps
                } = option
                const label = text ?? textContent(optionChildren)
                const resolvedValue = optionValue ?? label
                return (
                  <div
                    {...optionProps}
                    key={`${resolvedValue}-${index}`}
                    id={optionId(index)}
                    role="option"
                    aria-selected={selectedOptions.includes(resolvedValue)}
                    aria-disabled={optionDisabled || undefined}
                    data-selected={index === activeIndex}
                    className={cn(
                      selectItemBase,
                      optionDisabled && 'pointer-events-none opacity-50',
                      optionClassName
                    )}
                    onMouseDown={event => {
                      optionMouseDown?.(event)
                      event.preventDefault()
                    }}
                    onMouseMove={event => {
                      optionMouseMove?.(event)
                      if (!event.defaultPrevented && !optionDisabled) setActiveIndex(index)
                    }}
                    onClick={event => {
                      optionClick?.(event)
                      if (!event.defaultPrevented && !optionDisabled) choose(resolvedValue, label)
                    }}>
                    <span
                      data-slot="select-item-indicator"
                      className="ui-select-indicator absolute right-2 flex size-3.5 items-center justify-center">
                      {selectedOptions.includes(resolvedValue) ? <Check size={14} /> : null}
                    </span>
                    {optionChildren}
                  </div>
                )
              })}
            </div>
          </OverlayBoundary>
        }>
        <div className={cn('ui-combobox min-w-0', className)} style={style}>
          <div
            data-slot="combobox-trigger"
            className={cn(selectTriggerClass, 'w-full')}
            data-size={size ?? 'medium'}
            data-appearance={appearance}
            onContextMenu={event => event.stopPropagation()}>
            <input
              {...(props as React.InputHTMLAttributes<HTMLInputElement>)}
              ref={inputRef}
              id={id ?? field?.id}
              className="ui-combobox-input min-w-0 flex-1 border-0 bg-transparent outline-none placeholder:text-ui-muted-foreground"
              role="combobox"
              aria-expanded={open}
              aria-controls={open ? listId : undefined}
              aria-activedescendant={open && activeIndex >= 0 ? optionId(activeIndex) : undefined}
              aria-autocomplete="list"
              aria-describedby={
                [field?.description, props['aria-describedby']].filter(Boolean).join(' ') ||
                undefined
              }
              aria-invalid={field?.invalid || props['aria-invalid'] || undefined}
              disabled={disabled}
              placeholder={placeholder}
              value={value ?? query}
              onMouseDown={event => {
                ;(props as React.InputHTMLAttributes<HTMLInputElement>).onMouseDown?.(event)
                event.stopPropagation()
              }}
              onChange={event => {
                setQuery(event.currentTarget.value)
                onChange?.(event)
              }}
              onFocus={event => {
                updateOpen(true)
                onFocus?.(event)
              }}
              onBlur={onBlur}
              onKeyDown={event => {
                if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
                  event.preventDefault()
                  if (!open) updateOpen(true)
                  else move(event.key === 'ArrowDown' ? 1 : -1)
                } else if (event.key === 'Enter' && open && activeIndex >= 0) {
                  event.preventDefault()
                  const option = options[activeIndex]
                  if (option && !option.disabled) {
                    const label = option.text ?? textContent(option.children)
                    choose(option.value ?? label, label)
                  }
                } else if (event.key === 'Tab' && open) updateOpen(false)
              }}
            />
            <button
              type="button"
              className="ui-select-chevron inline-flex shrink-0 items-center text-ui-muted-foreground"
              tabIndex={-1}
              disabled={disabled}
              aria-label={placeholder ?? 'Toggle options'}
              onMouseDown={event => {
                event.preventDefault()
                event.stopPropagation()
              }}
              onClick={() => {
                updateOpen(!open)
                inputRef.current?.focus()
              }}>
              <ChevronDown size={16} />
            </button>
          </div>
        </div>
      </PopupControl>
    )
  }
  return (
    <PopoverPrimitive.Root data-slot="combobox-popover" open={open} onOpenChange={updateOpen}>
      <Command
        data-slot="combobox"
        shouldFilter={!onChange}
        className={cn('ui-combobox min-w-0', className)}
        style={style}>
        <PopoverPrimitive.Anchor asChild>
          <div
            data-slot="combobox-trigger"
            className={cn(selectTriggerClass, 'w-full')}
            data-size={size ?? 'medium'}
            data-appearance={appearance}>
            <Command.Input
              asChild
              {...(props as React.InputHTMLAttributes<HTMLInputElement>)}
              ref={inputRef}
              id={id ?? field?.id}
              className="ui-combobox-input min-w-0 flex-1 border-0 bg-transparent outline-none placeholder:text-ui-muted-foreground"
              disabled={disabled}
              placeholder={placeholder}
              value={value ?? query}
              onValueChange={next => {
                setQuery(next)
                if (inputRef.current) {
                  const event = {
                    target: inputRef.current,
                    currentTarget: inputRef.current
                  } as React.ChangeEvent<HTMLInputElement>
                  onChange?.(event)
                }
              }}
              aria-describedby={field?.description}
              aria-invalid={field?.invalid || undefined}
              onFocus={event => {
                updateOpen(true)
                onFocus?.(event)
              }}
              onBlur={onBlur}
              onKeyDown={event => {
                if (event.key === 'ArrowDown') updateOpen(true)
                onKeyDown?.(event)
              }}>
              <input aria-expanded={open} />
            </Command.Input>
            <button
              type="button"
              className="ui-select-chevron inline-flex shrink-0 items-center text-ui-muted-foreground"
              tabIndex={-1}
              disabled={disabled}
              aria-label={placeholder ?? 'Toggle options'}
              onClick={() => {
                updateOpen(!open)
                inputRef.current?.focus()
              }}>
              <ChevronDown size={16} />
            </button>
          </div>
        </PopoverPrimitive.Anchor>
        <PopoverPrimitive.Portal container={portalContainer}>
          <PopoverPrimitive.Content
            data-slot="combobox-content"
            {...listbox}
            className={cn(
              selectContentClass,
              'ui-combobox-content w-[var(--radix-popover-trigger-width)] max-h-[var(--radix-popover-content-available-height)] overflow-y-auto',
              listbox?.className
            )}
            sideOffset={5}
            collisionPadding={12}
            onOpenAutoFocus={event => event.preventDefault()}
            onCloseAutoFocus={event => event.preventDefault()}
            onInteractOutside={event => {
              if (inputRef.current?.contains(event.target as Node)) event.preventDefault()
            }}>
            <Command.List aria-multiselectable={multiselect || undefined}>
              <SelectionContext.Provider value={{ selected: selectedOptions, choose }}>
                <OptionMode.Provider value="command">{children}</OptionMode.Provider>
              </SelectionContext.Provider>
            </Command.List>
          </PopoverPrimitive.Content>
        </PopoverPrimitive.Portal>
      </Command>
    </PopoverPrimitive.Root>
  )
}
export function Select(props: React.ComponentPropsWithoutRef<typeof SelectPrimitive.Root>) {
  return <SelectPrimitive.Root data-slot="select" {...props} />
}
export function SelectTrigger({
  className,
  children,
  ...props
}: React.ComponentPropsWithoutRef<typeof SelectPrimitive.Trigger>) {
  return (
    <SelectPrimitive.Trigger
      data-slot="select-trigger"
      className={cn(selectTriggerClass, className)}
      {...props}>
      {children}
      <SelectPrimitive.Icon asChild>
        <ChevronDown className="size-4 opacity-50" />
      </SelectPrimitive.Icon>
    </SelectPrimitive.Trigger>
  )
}
export function SelectValue(props: React.ComponentPropsWithoutRef<typeof SelectPrimitive.Value>) {
  return <SelectPrimitive.Value data-slot="select-value" {...props} />
}
export const SelectItem = Option
export function SelectContent({
  children,
  className,
  position = 'popper',
  align = 'center',
  ...props
}: React.ComponentPropsWithoutRef<typeof SelectPrimitive.Content>) {
  return (
    <SelectPrimitive.Portal container={usePortalContainer()}>
      <SelectPrimitive.Content
        data-slot="select-content"
        className={cn(
          selectContentClass,
          position === 'popper' &&
            'data-[side=bottom]:translate-y-1 data-[side=left]:-translate-x-1 data-[side=right]:translate-x-1 data-[side=top]:-translate-y-1',
          className
        )}
        position={position}
        align={align}
        sideOffset={5}
        {...props}>
        <SelectPrimitive.ScrollUpButton
          data-slot="select-scroll-up-button"
          className="flex cursor-default items-center justify-center py-1">
          <ChevronUp className="size-4" />
        </SelectPrimitive.ScrollUpButton>
        <SelectPrimitive.Viewport
          data-slot="select-viewport"
          className={cn(
            'p-1',
            position === 'popper' &&
              'h-[var(--radix-select-trigger-height)] w-full min-w-[var(--radix-select-trigger-width)] scroll-my-1'
          )}>
          {children}
        </SelectPrimitive.Viewport>
        <SelectPrimitive.ScrollDownButton
          data-slot="select-scroll-down-button"
          className="flex cursor-default items-center justify-center py-1">
          <ChevronDown className="size-4" />
        </SelectPrimitive.ScrollDownButton>
      </SelectPrimitive.Content>
    </SelectPrimitive.Portal>
  )
}
