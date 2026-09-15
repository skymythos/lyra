import { usePortalContainer } from './portal'
import * as React from 'react'
import * as SelectPrimitive from '@radix-ui/react-select'
import * as PopoverPrimitive from '@radix-ui/react-popover'
import { Command } from 'cmdk'
import { Check, ChevronDown, ChevronUp } from 'lucide-react'
import { cn } from './utils'
import { FieldContext } from './forms'

const EMPTY_VALUE = '__apigo_empty_selection__'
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
      <SelectPrimitive.Portal container={usePortalContainer()}>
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
  const [localOpen, setOpen] = React.useState(false)
  const open = controlledOpen ?? localOpen
  const updateOpen = (next: boolean) => {
    setOpen(next)
    onOpenChange?.(new Event('change'), { open: next })
  }
  const [query, setQuery] = React.useState(defaultValue ?? '')
  const inputRef = React.useRef<HTMLInputElement>(null)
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
        <PopoverPrimitive.Portal container={usePortalContainer()}>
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
