import * as React from 'react'
import * as CheckboxPrimitive from '@radix-ui/react-checkbox'
import { Checkbox as TDesignCheckbox } from 'tdesign-react/cjs/checkbox/index.js'
import * as SliderPrimitive from '@radix-ui/react-slider'
import { Slider as TDesignSlider } from 'tdesign-react/cjs/slider/index.js'
import * as SwitchPrimitive from '@radix-ui/react-switch'
import { Switch as TDesignSwitch } from 'tdesign-react/cjs/switch/index.js'
import { Input as TDesignInput } from 'tdesign-react/cjs/input/index.js'
import { Textarea as TDesignTextarea } from 'tdesign-react/cjs/textarea/index.js'
import { Check, Minus, Search, X } from 'lucide-react'
import { cn } from './utils'

const SwitchControl: React.ElementType = TDesignSwitch
const CheckboxControl: React.ElementType = TDesignCheckbox
const InputControl: React.ElementType = TDesignInput
const TextareaControl: React.ElementType = TDesignTextarea

function SwitchFormInput({
  checked,
  bubbles,
  ...props
}: React.InputHTMLAttributes<HTMLInputElement> & { checked: boolean; bubbles: boolean }) {
  const ref = React.useRef<HTMLInputElement>(null)
  const previous = React.useRef(checked)
  React.useEffect(() => {
    const input = ref.current
    if (!input || previous.current === checked) return
    previous.current = checked
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'checked')?.set
    setter?.call(input, checked)
    input.dispatchEvent(new Event('click', { bubbles }))
  }, [checked, bubbles])
  return (
    <input
      {...props}
      ref={ref}
      type="checkbox"
      defaultChecked={checked}
      aria-hidden="true"
      tabIndex={-1}
      style={{ position: 'absolute', top: 0, left: 0, opacity: 0, pointerEvents: 'none', width: 1, height: 1 }}
    />
  )
}

const FieldContext = React.createContext<{
  id: string
  description?: string
  invalid?: boolean
  required?: boolean
  toggleId?: string
} | null>(null)

export interface FieldProps extends React.HTMLAttributes<HTMLDivElement> {
  label?: React.ReactNode | { children?: React.ReactNode; className?: string }
  hint?: React.ReactNode
  validationMessage?: React.ReactNode
  validationState?: 'none' | 'error' | 'warning' | 'success'
  required?: boolean
  orientation?: 'horizontal' | 'vertical'
  size?: 'small' | 'medium' | 'large'
}

export function Field({
  label,
  hint,
  validationMessage,
  validationState,
  required,
  orientation,
  size,
  className,
  children,
  ...props
}: FieldProps) {
  const generatedId = React.useId()
  const child =
    React.Children.count(children) === 1 && React.isValidElement(children) ? children : null
  const toggle =
    child && (child.type === Checkbox || child.type === Switch)
      ? (child.props as { id?: string; label?: React.ReactNode })
      : null
  const id = toggle?.id ?? generatedId
  const labelNode =
    label && typeof label === 'object' && !React.isValidElement(label) && 'children' in label
      ? label.children
      : (label as React.ReactNode)
  const description = hint || validationMessage ? `${id}-description` : undefined

  return (
    <FieldContext.Provider
      value={{
        id,
        description,
        invalid: validationState === 'error',
        required,
        toggleId: toggle && !toggle.label ? id : undefined
      }}>
      <div
        data-slot="field"
        data-size={size}
        className={cn(
          'ui-field flex min-w-0 flex-col gap-2',
          orientation === 'horizontal' && 'ui-field-horizontal flex-row items-center gap-3',
          className
        )}
        {...props}>
        {labelNode ? (
          <label
            data-slot="field-label"
            className="ui-label text-sm leading-none font-medium text-ui-foreground"
            htmlFor={id}>
            {labelNode}
            {required ? (
              <span
                aria-hidden="true"
                data-slot="field-required"
                className="ui-required text-ui-destructive">
                {' '}
                *
              </span>
            ) : null}
          </label>
        ) : null}
        {children}
        {description ? (
          <div
            data-slot="field-description"
            id={description}
            className={cn(
              'ui-field-description text-xs leading-[18px] text-ui-muted-foreground',
              validationState === 'error' && 'ui-error text-ui-destructive'
            )}
            role={validationState === 'error' ? 'alert' : undefined}>
            {validationMessage || hint}
          </div>
        ) : null}
      </div>
    </FieldContext.Provider>
  )
}

export interface InputProps extends Omit<
  React.InputHTMLAttributes<HTMLInputElement>,
  'size' | 'onChange'
> {
  size?: 'small' | 'medium' | 'large'
  appearance?: 'outline' | 'underline' | 'filled-darker' | 'filled-lighter'
  contentBefore?: React.ReactNode
  contentAfter?: React.ReactNode
  input?: React.InputHTMLAttributes<HTMLInputElement> & { ref?: React.Ref<HTMLInputElement> }
  onChange?: (event: React.ChangeEvent<HTMLInputElement>, data: { value: string }) => void
}

const inputBaseClassName =
  'h-9 w-full min-w-0 rounded-ui-md border border-ui-input bg-transparent px-3 py-1 text-base shadow-xs transition-[color,box-shadow] outline-none selection:bg-ui-primary selection:text-ui-primary-foreground file:inline-flex file:h-7 file:border-0 file:bg-transparent file:text-sm file:font-medium file:text-ui-foreground placeholder:text-ui-muted-foreground disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50 md:text-sm dark:bg-ui-input/30 focus-visible:border-ui-ring focus-visible:ring-[3px] focus-visible:ring-ui-ring/50 aria-invalid:border-ui-destructive aria-invalid:ring-ui-destructive/20 dark:aria-invalid:ring-ui-destructive/40'

const inputSizeClassNames = {
  small: 'h-8',
  medium: 'h-9',
  large: 'h-10'
} as const

const inputAppearanceClassNames = {
  outline: '',
  underline: 'rounded-none border-x-0 border-t-0 shadow-none',
  'filled-darker': 'bg-ui-muted dark:bg-ui-muted/70',
  'filled-lighter': 'bg-ui-background dark:bg-ui-background/70'
} as const

// Search inputs render a single shared clear button; the native WebKit/Blink
// cancel button is hidden globally in ui.css so the two never stack.
function SearchClearButton() {
  return (
    <button
      type="button"
      data-slot="input-clear"
      className="ui-input-clear inline-flex cursor-pointer items-center rounded-ui-sm text-ui-muted-foreground transition-colors hover:text-ui-foreground focus-visible:outline-none focus-visible:ring-[3px] focus-visible:ring-ui-ring/50"
      aria-label="Clear search"
      onClick={event => {
        const input = event.currentTarget.closest('.ui-input-root')?.querySelector('input')
        if (!input) return
        const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
        setter?.call(input, '')
        input.dispatchEvent(new Event('input', { bubbles: true }))
        input.focus()
      }}>
      <X size={14} />
    </button>
  )
}

export const Input = React.forwardRef<HTMLInputElement, InputProps>(function Input(
  {
    size,
    appearance = 'outline',
    contentBefore,
    contentAfter,
    className,
    style,
    onChange,
    input,
    ...props
  },
  ref
) {
  const field = React.useContext(FieldContext)
  const {
    className: inputClassName,
    style: inputStyle,
    id: nestedId,
    'aria-describedby': nestedAriaDescribedBy,
    'aria-invalid': nestedAriaInvalid,
    required: nestedRequired,
    ...nestedInputProps
  } = input ?? {}
  const inputId = nestedId ?? props.id ?? field?.id
  const ariaDescribedBy =
    [field?.description, props['aria-describedby'], nestedAriaDescribedBy]
      .filter(Boolean)
      .join(' ') || undefined
  const ariaInvalid = field?.invalid || props['aria-invalid'] || nestedAriaInvalid || undefined
  const required = field?.required || props.required || nestedRequired || undefined
  const isSearch = (nestedInputProps.type ?? props.type) === 'search'
  const inputValue = nestedInputProps.value ?? props.value
  const searchClear =
    isSearch && !contentAfter && typeof inputValue === 'string' && inputValue.length > 0 ? (
      <SearchClearButton />
    ) : null
  const hasAdornment = Boolean(contentBefore || contentAfter || searchClear)
  const commonInputProps = {
    ...props,
    ...nestedInputProps,
    ref,
    id: inputId,
    'aria-describedby': ariaDescribedBy,
    'aria-invalid': ariaInvalid,
    required,
    'data-slot': 'input',
    onChange: (event: React.ChangeEvent<HTMLInputElement>) =>
      onChange?.(event, { value: event.target.value })
  }
  const classes = cn(
    'ui-input',
    inputBaseClassName,
    inputSizeClassNames[size ?? 'medium'],
    inputAppearanceClassNames[appearance],
    inputClassName
  )

  if (!hasAdornment && !isSearch && appearance === 'outline') {
    return (
      <div
        className={cn(
          'ui-input-root relative min-w-0 rounded-ui-md focus-within:ring-[3px] focus-within:ring-ui-ring/50',
          inputSizeClassNames[size ?? 'medium'],
          className
        )}
        style={style}>
        <div aria-hidden="true" inert className="ui-td-input pointer-events-none h-full">
          <InputControl
            value=""
            placeholder=""
            size={size ?? 'medium'}
            status={ariaInvalid && ariaInvalid !== 'false' ? 'error' : undefined}
            disabled={props.disabled || nestedInputProps.disabled}
          />
        </div>
        <input
          {...commonInputProps}
          data-slot="input"
          className={cn(
            classes,
            'absolute inset-0 h-full border-0 bg-transparent shadow-none focus-visible:ring-0',
            className
          )}
          style={{ ...style, ...inputStyle }}
        />
      </div>
    )
  }

  if (!hasAdornment && !isSearch) {
    return (
      <input
        {...commonInputProps}
        className={cn('ui-input-root', classes, className)}
        style={{ ...style, ...inputStyle }}
      />
    )
  }

  return (
    <span
      data-slot="input-wrapper"
      data-size={size}
      data-appearance={appearance}
      className={cn(
        'ui-input-root flex w-full min-w-0 items-center gap-2 rounded-ui-md border border-ui-input bg-transparent px-3 shadow-xs transition-[color,box-shadow] focus-within:border-ui-ring focus-within:ring-[3px] focus-within:ring-ui-ring/50 has-[input[aria-invalid=true]]:border-ui-destructive has-[input[aria-invalid=true]]:ring-ui-destructive/20 dark:bg-ui-input/30 dark:has-[input[aria-invalid=true]]:ring-ui-destructive/40',
        inputSizeClassNames[size ?? 'medium'],
        inputAppearanceClassNames[appearance],
        className
      )}
      style={style}>
      {contentBefore ? (
        <span
          data-slot="input-adornment-before"
          className="ui-input-adornment inline-flex shrink-0 items-center text-ui-muted-foreground [&_svg]:size-4">
          {contentBefore}
        </span>
      ) : null}
      <input
        {...commonInputProps}
        className={cn(
          'ui-input h-full w-full min-w-0 flex-1 border-0 bg-transparent px-0 text-base outline-none selection:bg-ui-primary selection:text-ui-primary-foreground placeholder:text-ui-muted-foreground disabled:pointer-events-none disabled:opacity-50 md:text-sm',
          inputClassName
        )}
        style={inputStyle}
      />
      {(contentAfter ?? searchClear) ? (
        <span
          data-slot="input-adornment-after"
          className="ui-input-adornment inline-flex shrink-0 items-center text-ui-muted-foreground [&_svg]:size-4">
          {contentAfter ?? searchClear}
        </span>
      ) : null}
    </span>
  )
})

export function SearchBox({ contentBefore = <Search size={16} />, ...props }: InputProps) {
  // The shared Input owns the search clear button; SearchBox only pins the
  // leading search icon and the search semantics.
  return <Input {...props} type="search" contentBefore={contentBefore} />
}

export interface TextareaProps extends Omit<
  React.TextareaHTMLAttributes<HTMLTextAreaElement>,
  'onChange'
> {
  onChange?: (event: React.ChangeEvent<HTMLTextAreaElement>, data: { value: string }) => void
  resize?: 'none' | 'vertical' | 'horizontal' | 'both'
  appearance?: 'outline' | 'filled-darker' | 'filled-lighter'
  size?: 'small' | 'medium' | 'large'
  textarea?: React.TextareaHTMLAttributes<HTMLTextAreaElement>
}

export const Textarea = React.forwardRef<HTMLTextAreaElement, TextareaProps>(function Textarea(
  { className, onChange, resize, appearance, size, textarea, style, ...props },
  ref
) {
  const field = React.useContext(FieldContext)
  const nativeRef = React.useRef<HTMLTextAreaElement>(null)
  const tdesignRef = React.useRef<{ textareaElement: HTMLTextAreaElement }>(null)
  React.useImperativeHandle(ref, () => tdesignRef.current?.textareaElement ?? nativeRef.current!)
  const {
    className: textareaClassName,
    style: textareaStyle,
    id: nestedId,
    'aria-describedby': nestedAriaDescribedBy,
    'aria-invalid': nestedAriaInvalid,
    required: nestedRequired,
    ...nestedTextareaProps
  } = textarea ?? {}
  const ariaDescribedBy =
    [field?.description, props['aria-describedby'], nestedAriaDescribedBy]
      .filter(Boolean)
      .join(' ') || undefined

  const nativeProps = { ...props, ...nestedTextareaProps }
  const eventKeys = Object.keys(nativeProps).filter(key => /^on[A-Z]/.test(key))
  const supportsTDesign =
    !resize &&
    !style &&
    !textareaStyle &&
    (!appearance || appearance === 'outline') &&
    eventKeys.every(key => key === 'onFocus' || key === 'onBlur') &&
    (nativeProps.value === undefined || typeof nativeProps.value === 'string') &&
    (nativeProps.defaultValue === undefined || typeof nativeProps.defaultValue === 'string')
  if (supportsTDesign) {
    const { onFocus, onBlur, ...controlProps } = nativeProps
    const invalid = field?.invalid || props['aria-invalid'] || nestedAriaInvalid || undefined
    return (
      <TextareaControl
        {...controlProps}
        ref={tdesignRef}
        id={nestedId ?? props.id ?? field?.id}
        data-slot="textarea"
        aria-describedby={ariaDescribedBy}
        aria-invalid={invalid}
        status={invalid && invalid !== 'false' ? 'error' : undefined}
        required={field?.required || props.required || nestedRequired || undefined}
        data-appearance={appearance}
        data-size={size}
        className={cn(
          'ui-textarea min-h-16 w-full',
          size === 'small' && 'min-h-14',
          size === 'large' && 'min-h-20',
          className,
          textareaClassName
        )}
        onFocus={(_value: string, context: { e: React.FocusEvent<HTMLTextAreaElement> }) =>
          onFocus?.(context.e)
        }
        onBlur={(_value: string, context: { e: React.FocusEvent<HTMLTextAreaElement> }) =>
          onBlur?.(context.e)
        }
        onChange={(value: string, context?: { e?: React.ChangeEvent<HTMLTextAreaElement> }) => {
          if (context?.e) onChange?.(context.e, { value })
        }}
      />
    )
  }

  return (
    <textarea
      {...props}
      {...nestedTextareaProps}
      ref={nativeRef}
      id={nestedId ?? props.id ?? field?.id}
      data-slot="textarea"
      aria-describedby={ariaDescribedBy}
      aria-invalid={field?.invalid || props['aria-invalid'] || nestedAriaInvalid || undefined}
      required={field?.required || props.required || nestedRequired || undefined}
      data-appearance={appearance}
      data-size={size}
      className={cn(
        'ui-textarea flex field-sizing-content min-h-16 w-full rounded-ui-md border border-ui-input bg-transparent px-3 py-2 text-base shadow-xs transition-[color,box-shadow] outline-none placeholder:text-ui-muted-foreground focus-visible:border-ui-ring focus-visible:ring-[3px] focus-visible:ring-ui-ring/50 disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-ui-destructive aria-invalid:ring-ui-destructive/20 md:text-sm dark:bg-ui-input/30 dark:aria-invalid:ring-ui-destructive/40',
        appearance === 'filled-darker' && 'bg-ui-muted dark:bg-ui-muted/70',
        appearance === 'filled-lighter' && 'bg-ui-background dark:bg-ui-background/70',
        size === 'small' && 'min-h-14',
        size === 'large' && 'min-h-20',
        className,
        textareaClassName
      )}
      style={{ resize, ...style, ...textareaStyle }}
      onChange={event => onChange?.(event, { value: event.target.value })}
    />
  )
})

export interface CheckboxProps extends Omit<
  React.ComponentPropsWithoutRef<typeof CheckboxPrimitive.Root>,
  'checked' | 'onChange'
> {
  checked?: boolean | 'mixed'
  label?: React.ReactNode
  onChange?: (event: Event, data: { checked: boolean | 'mixed' }) => void
  size?: 'medium' | 'large'
}

export function Checkbox({
  checked,
  onChange,
  onCheckedChange,
  label,
  className,
  id,
  size,
  defaultChecked,
  asChild,
  name,
  value,
  required,
  disabled,
  onClick,
  children: _children,
  ...props
}: CheckboxProps) {
  const generated = React.useId()
  const field = React.useContext(FieldContext)
  // Only a direct, unlabeled Field child inherits the field id; groups stay unique.
  const inputId = id ?? (!label ? field?.toggleId : undefined) ?? generated
  const [localChecked, setLocalChecked] = React.useState<boolean | 'mixed'>(
    defaultChecked === 'indeterminate' ? 'mixed' : (defaultChecked ?? false)
  )
  const current = checked ?? localChecked
  const [inputBubbles, setInputBubbles] = React.useState(true)

  if (!asChild) {
    return (
      <span
        data-slot="checkbox-field"
        data-size={size}
        className={cn(
          'relative ui-checkbox-field inline-flex min-h-8 items-center gap-2 text-sm',
          className
        )}>
        <span
          className={cn('relative inline-flex shrink-0', size === 'large' ? 'size-5' : 'size-4')}>
          <button
            {...props}
            id={inputId}
            data-slot="checkbox"
            type="button"
            role="checkbox"
            aria-checked={current === 'mixed' ? 'mixed' : current}
            aria-required={required || undefined}
            disabled={disabled}
            aria-describedby={
              [field?.description, props['aria-describedby']].filter(Boolean).join(' ') || undefined
            }
            aria-invalid={field?.invalid || props['aria-invalid'] || undefined}
            className="peer absolute inset-0 z-10 m-0 size-full cursor-pointer opacity-0 disabled:cursor-not-allowed"
            onClick={event => {
              onClick?.(event)
              if (event.defaultPrevented) return
              setInputBubbles(!event.isPropagationStopped())
              if (props.form || event.currentTarget.closest('form')) event.stopPropagation()
              const next = current === 'mixed' ? true : !current
              setLocalChecked(next)
              onCheckedChange?.(next)
              onChange?.(new Event('change'), { checked: next })
            }}
          />
          <span
            aria-hidden="true"
            inert
            className="ui-checkbox-visual pointer-events-none peer-focus-visible:outline peer-focus-visible:outline-2 peer-focus-visible:outline-ui-ring">
            <CheckboxControl
              tabIndex={-1}
              checked={current === true}
              indeterminate={current === 'mixed'}
              disabled={disabled}
            />
          </span>
        </span>
        <SwitchFormInput
          name={name}
          value={value}
          form={props.form}
          checked={current === true}
          bubbles={inputBubbles}
          required={required}
          disabled={disabled}
        />
        {label ? (
          <label htmlFor={inputId} className="cursor-pointer leading-none text-ui-foreground">
            {label}
          </label>
        ) : null}
      </span>
    )
  }
  return (
    <span
      data-slot="checkbox-field"
      data-size={size}
      className={cn('relative ui-checkbox-field inline-flex min-h-8 items-center gap-2 text-sm', className)}>
      <CheckboxPrimitive.Root
        {...props}
        asChild
        defaultChecked={defaultChecked}
        name={name}
        value={value}
        required={required}
        disabled={disabled}
        onClick={onClick}
        id={inputId}
        data-slot="checkbox"
        className={cn(
          'ui-checkbox peer grid shrink-0 place-content-center rounded-ui-sm border border-ui-input shadow-xs transition-shadow outline-none focus-visible:border-ui-ring focus-visible:ring-[3px] focus-visible:ring-ui-ring/50 disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-ui-destructive aria-invalid:ring-ui-destructive/20 data-[state=checked]:border-ui-primary data-[state=checked]:bg-ui-primary data-[state=checked]:text-ui-primary-foreground data-[state=indeterminate]:border-ui-primary data-[state=indeterminate]:bg-ui-primary data-[state=indeterminate]:text-ui-primary-foreground dark:bg-ui-input/30 dark:aria-invalid:ring-ui-destructive/40 dark:data-[state=checked]:bg-ui-primary',
          size === 'large' ? 'size-5' : 'size-4'
        )}
        checked={checked === 'mixed' ? 'indeterminate' : checked}
        aria-describedby={
          [field?.description, props['aria-describedby']].filter(Boolean).join(' ') || undefined
        }
        aria-invalid={field?.invalid || props['aria-invalid'] || undefined}
        // Never forward the surrounding Field's required flag: native checkbox
        // semantics demand THIS box be checked, which would block submitting a
        // checkbox group (e.g. modalities) while siblings stay unchecked. The
        // asterisk stays label-only; group rules validate in JS instead.
        onCheckedChange={next => {
          onCheckedChange?.(next)
          onChange?.(new Event('change'), { checked: next === 'indeterminate' ? 'mixed' : next })
        }}>
        <CheckboxPrimitive.Indicator
          data-slot="checkbox-indicator"
          className="grid place-content-center text-current transition-none">
          {checked === 'mixed' ? <Minus className="size-3.5" /> : <Check className="size-3.5" />}
        </CheckboxPrimitive.Indicator>
      </CheckboxPrimitive.Root>
      {label ? (
        <label htmlFor={inputId} className="cursor-pointer leading-none text-ui-foreground">
          {label}
        </label>
      ) : null}
    </span>
  )
}

export function Switch({
  label,
  onChange,
  onCheckedChange,
  className,
  id,
  checked,
  defaultChecked,
  name,
  value,
  required,
  disabled,
  onClick,
  onClickCapture,
  asChild,
  ...props
}: Omit<React.ComponentPropsWithoutRef<typeof SwitchPrimitive.Root>, 'onChange'> & {
  label?: React.ReactNode
  onChange?: (event: Event, data: { checked: boolean }) => void
}) {
  const generated = React.useId()
  const field = React.useContext(FieldContext)
  // Only a direct, unlabeled Field child inherits the field id; groups stay unique.
  const inputId = id ?? (!label ? field?.toggleId : undefined) ?? generated
  const [localChecked, setLocalChecked] = React.useState(defaultChecked ?? false)
  const isChecked = checked ?? localChecked
  const [inputBubbles, setInputBubbles] = React.useState(true)

  if (asChild) {
    return (
      <span
        data-slot="switch-field"
        className={cn('relative ui-switch-field inline-flex min-h-8 items-center gap-2 text-sm', className)}>
        <SwitchPrimitive.Root
          {...props}
          id={inputId}
          data-slot="switch"
          className="ui-switch peer group/switch inline-flex h-[1.15rem] w-8 shrink-0 items-center rounded-full border border-transparent shadow-xs transition-all outline-none focus-visible:border-ui-ring focus-visible:ring-[3px] focus-visible:ring-ui-ring/50 disabled:cursor-not-allowed disabled:opacity-50 data-[state=checked]:bg-ui-primary data-[state=unchecked]:bg-ui-input dark:data-[state=unchecked]:bg-ui-input/80"
          asChild
          checked={checked}
          defaultChecked={defaultChecked}
          name={name}
          value={value}
          required={field?.required || required}
          disabled={disabled}
          aria-describedby={
            [field?.description, props['aria-describedby']].filter(Boolean).join(' ') || undefined
          }
          aria-invalid={field?.invalid || props['aria-invalid'] || undefined}
          onClick={onClick}
          onClickCapture={onClickCapture}
          onCheckedChange={next => {
            onCheckedChange?.(next)
            onChange?.(new Event('change'), { checked: next })
          }}>
          <SwitchPrimitive.Thumb
            data-slot="switch-thumb"
            className="ui-switch-thumb pointer-events-none block size-4 rounded-full bg-ui-background ring-0 transition-transform data-[state=checked]:translate-x-[calc(100%-2px)] data-[state=unchecked]:translate-x-0 dark:data-[state=checked]:bg-ui-primary-foreground dark:data-[state=unchecked]:bg-ui-foreground"
          />
        </SwitchPrimitive.Root>
        {label ? (
          <label htmlFor={inputId} className="cursor-pointer leading-none text-ui-foreground">
            {label}
          </label>
        ) : null}
      </span>
    )
  }

  return (
    <span
      data-slot="switch-field"
      className={cn('relative ui-switch-field inline-flex min-h-8 items-center gap-2 text-sm', className)}>
      <SwitchControl
        {...props}
        id={inputId}
        data-slot="switch"
        className="ui-switch"
        value={isChecked}
        disabled={disabled}
        aria-checked={isChecked}
        aria-required={required || field?.required || undefined}
        aria-describedby={
          [field?.description, props['aria-describedby']].filter(Boolean).join(' ') || undefined
        }
        aria-invalid={field?.invalid || props['aria-invalid'] || undefined}
        onClickCapture={onClickCapture}
        onChange={(next: boolean, context: { e: React.MouseEvent<HTMLButtonElement> }) => {
          onClick?.(context.e)
          if (context.e.defaultPrevented) return
          setInputBubbles(!context.e.isPropagationStopped())
          if (props.form || context.e.currentTarget.closest('form')) context.e.stopPropagation()
          const nextChecked = next === true
          setLocalChecked(nextChecked)
          onCheckedChange?.(nextChecked)
          onChange?.(new Event('change'), { checked: nextChecked })
        }}
      />
      <SwitchFormInput
        name={name}
        value={value}
        form={props.form}
        checked={isChecked}
        bubbles={inputBubbles}
        required={required || field?.required}
        disabled={disabled}
      />
      {label ? (
        <label htmlFor={inputId} className="cursor-pointer leading-none text-ui-foreground">
          {label}
        </label>
      ) : null}
    </span>
  )
}

export function Slider({
  value,
  defaultValue,
  onChange,
  className,
  min = 0,
  max = 100,
  ...props
}: Omit<
  React.ComponentPropsWithoutRef<typeof SliderPrimitive.Root>,
  'value' | 'defaultValue' | 'onChange'
> & {
  value?: number
  defaultValue?: number
  onChange?: (event: Event, data: { value: number }) => void
}) {
  const supported = Object.keys(props).every(
    key =>
      ['disabled', 'step', 'id', 'onValueChange'].includes(key) ||
      key.startsWith('aria-') ||
      key.startsWith('data-')
  )
  if (supported)
    return (
      <SimpleSlider
        value={value}
        defaultValue={defaultValue}
        onChange={onChange}
        className={className}
        min={min}
        max={max}
        {...props}
      />
    )
  const values = [value ?? defaultValue ?? min]

  return (
    <SliderPrimitive.Root
      {...props}
      data-slot="slider"
      className={cn(
        'ui-slider relative flex w-full touch-none items-center select-none data-[disabled]:opacity-50 data-[orientation=vertical]:h-full data-[orientation=vertical]:min-h-44 data-[orientation=vertical]:w-auto data-[orientation=vertical]:flex-col',
        className
      )}
      value={value === undefined ? undefined : [value]}
      defaultValue={defaultValue === undefined ? undefined : [defaultValue]}
      min={min}
      max={max}
      onValueChange={next => onChange?.(new Event('change'), { value: next[0] })}>
      <SliderPrimitive.Track
        data-slot="slider-track"
        className="ui-slider-track relative grow overflow-hidden rounded-full bg-ui-muted data-[orientation=horizontal]:h-1.5 data-[orientation=horizontal]:w-full data-[orientation=vertical]:h-full data-[orientation=vertical]:w-1.5">
        <SliderPrimitive.Range
          data-slot="slider-range"
          className="ui-slider-range absolute bg-ui-primary data-[orientation=horizontal]:h-full data-[orientation=vertical]:w-full"
        />
      </SliderPrimitive.Track>
      {Array.from({ length: values.length }, (_, index) => (
        <SliderPrimitive.Thumb
          data-slot="slider-thumb"
          key={index}
          className="ui-slider-thumb block size-4 shrink-0 rounded-full border border-ui-primary bg-ui-background shadow-sm ring-ui-ring/50 transition-[color,box-shadow] hover:ring-4 focus-visible:ring-4 focus-visible:outline-hidden disabled:pointer-events-none disabled:opacity-50"
        />
      ))}
    </SliderPrimitive.Root>
  )
}

function SimpleSlider({
  value,
  defaultValue,
  onChange,
  className,
  min,
  max,
  disabled,
  step,
  onValueChange,
  ...props
}: {
  value?: number
  defaultValue?: number
  onChange?: (event: Event, data: { value: number }) => void
  className?: string
  min: number
  max: number
  disabled?: boolean
  step?: number
  onValueChange?: (value: number[]) => void
} & Omit<React.HTMLAttributes<HTMLInputElement>, 'onChange'>) {
  const [internal, setInternal] = React.useState(defaultValue ?? min)
  const current = value ?? internal
  return (
    <span
      className={cn(
        'ui-slider relative block w-full focus-within:ring-2 focus-within:ring-ui-ring',
        className
      )}
      data-slot="slider"
      data-disabled={disabled ? '' : undefined}>
      <span aria-hidden="true" className="pointer-events-none block">
        <TDesignSlider
          value={current}
          min={min}
          max={max}
          step={step}
          disabled={disabled}
          label={false}
        />
      </span>
      <input
        {...props}
        type="range"
        min={min}
        max={max}
        step={step}
        disabled={disabled}
        value={current}
        className="absolute inset-0 h-full w-full cursor-pointer opacity-0 disabled:cursor-not-allowed"
        onChange={event => {
          const next = event.currentTarget.valueAsNumber
          if (value === undefined) setInternal(next)
          onValueChange?.([next])
          onChange?.(new Event('change'), { value: next })
        }}
      />
    </span>
  )
}

export { FieldContext }
