export const CONTEXT_WINDOW_CHOICES = [0, 16000, 64000, 128000, 256000, 1000000] as const

export function contextWindowLabel(value: number, copy: (zh: string, en: string) => string): string {
  if (value <= 0) return copy('不限', 'Any')
  if (value >= 1000000) return `${value / 1000000}M`
  return `${value / 1000}K`
}

/**
 * Horizontal segmented bar for picking a model's declared context window.
 * Zero keeps the legacy behavior of following the bound offers' input limits.
 */
export default function ContextWindowBar({
  value,
  onChange,
  disabled = false,
  copy
}: {
  value: number
  onChange: (value: number) => void
  disabled?: boolean
  copy: (zh: string, en: string) => string
}) {
  return (
    <div className="flex flex-wrap gap-2" role="radiogroup">
      {CONTEXT_WINDOW_CHOICES.map(choice => {
        const selected = value === choice
        return (
          <button
            key={choice}
            type="button"
            role="radio"
            aria-checked={selected}
            disabled={disabled}
            onClick={() => onChange(choice)}
            className={`min-w-[64px] rounded-md border px-3 py-1.5 text-[13px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ui-ring disabled:cursor-not-allowed disabled:opacity-50 ${
              selected
                ? 'border-ui-primary/50 bg-ui-primary/10 font-semibold text-ui-primary-text'
                : 'border-ui-border text-ui-muted-foreground hover:border-ui-muted-foreground hover:text-ui-foreground'
            }`}>
            {contextWindowLabel(choice, copy)}
          </button>
        )
      })}
    </div>
  )
}
