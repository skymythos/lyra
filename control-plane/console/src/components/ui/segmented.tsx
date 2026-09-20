import { mergeClasses } from './utils'

/**
 * A single option inside a segmented control. Compose inside a container
 * marked up as a radiogroup:
 *
 * <div role="radiogroup" aria-label="..." className="flex w-full rounded-ui-md bg-ui-secondary p-0.5">
 *   <SegmentedOption value="a" current={value} label="A" onSelect={setValue} />
 * </div>
 */
export function SegmentedOption<T extends string>({
  value,
  current,
  label,
  size = 'md',
  disabled,
  onSelect
}: {
  value: T
  current: T
  label: string
  size?: 'sm' | 'md'
  disabled?: boolean
  onSelect: (value: T) => void
}) {
  const selected = value === current
  return (
    <button
      type="button"
      role="radio"
      aria-checked={selected}
      disabled={disabled}
      onClick={() => onSelect(value)}
      className={`${
        size === 'sm' ? 'h-8 text-[13px]' : 'h-9'
      } flex-1 rounded-ui-md text-sm font-medium transition-all focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ui-ring disabled:pointer-events-none ${
        selected
          ? 'bg-ui-primary text-ui-primary-foreground shadow-xs'
          : 'text-ui-muted-foreground hover:bg-ui-accent/60 hover:text-ui-foreground'
      }`}>
      {label}
    </button>
  )
}

/**
 * Segmented control with a sliding thumb: an indicator glides between the
 * equal-width options instead of restyling the active button.
 */
export function SegmentedControl<T extends string>({
  options,
  value,
  onSelect,
  ariaLabel,
  size = 'sm',
  className
}: {
  options: readonly { value: T; label: string }[]
  value: T
  onSelect: (value: T) => void
  ariaLabel?: string
  size?: 'sm' | 'md'
  className?: string
}) {
  const index = Math.max(
    options.findIndex(option => option.value === value),
    0
  )
  return (
    <div
      role="radiogroup"
      aria-label={ariaLabel}
      className={mergeClasses(
        'relative flex w-full rounded-ui-md bg-ui-secondary p-0.5',
        size === 'sm' ? 'h-8 text-[13px]' : 'h-9',
        className
      )}>
      <span
        aria-hidden
        className="absolute inset-y-0.5 left-0.5 rounded-ui-md bg-ui-primary shadow-xs transition-transform duration-200 ease-out"
        style={{
          width: `calc((100% - 0.25rem) / ${options.length})`,
          transform: `translateX(calc(${index} * 100%))`
        }}
      />
      {options.map(option => {
        const selected = option.value === value
        return (
          <button
            key={option.value}
            type="button"
            role="radio"
            aria-checked={selected}
            onClick={() => onSelect(option.value)}
            className={mergeClasses(
              'relative z-10 flex-1 rounded-ui-md font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ui-ring',
              selected
                ? 'text-ui-primary-foreground'
                : 'text-ui-muted-foreground hover:text-ui-foreground'
            )}>
            {option.label}
          </button>
        )
      })}
    </div>
  )
}
