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
