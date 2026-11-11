import * as React from 'react'
import { Slot } from '@radix-ui/react-slot'
import { Button as TDesignButton } from 'tdesign-react'
import { cva, type VariantProps } from 'class-variance-authority'
import { cn } from './utils'

export const buttonVariants = cva(
  'ui-button inline-flex shrink-0 items-center justify-center gap-2 rounded-ui-md text-sm font-medium whitespace-nowrap transition-all outline-none focus-visible:border-ui-ring focus-visible:ring-[3px] focus-visible:ring-ui-ring/50 disabled:pointer-events-none disabled:opacity-50 aria-invalid:border-ui-destructive aria-invalid:ring-ui-destructive/20 dark:aria-invalid:ring-ui-destructive/40 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*="size-"])]:size-4',
  {
    variants: {
      variant: {
        default: 'bg-ui-primary text-ui-primary-foreground hover:bg-ui-primary/90',
        destructive:
          'bg-ui-destructive text-ui-destructive-foreground hover:bg-ui-destructive/90 focus-visible:ring-ui-destructive/20 dark:bg-ui-destructive/60 dark:focus-visible:ring-ui-destructive/40',
        outline:
          'border border-ui-border bg-ui-background shadow-xs hover:bg-ui-accent hover:text-ui-accent-foreground dark:border-ui-input dark:bg-ui-input/30 dark:hover:bg-ui-input/50',
        secondary: 'bg-ui-secondary text-ui-secondary-foreground hover:bg-ui-secondary/80',
        ghost: 'hover:bg-ui-accent hover:text-ui-accent-foreground dark:hover:bg-ui-accent/50',
        link: 'text-ui-primary-text underline-offset-4 hover:underline'
      },
      size: {
        default: 'h-9 px-4 py-2 has-[>svg]:px-3',
        xs: 'h-6 gap-1 rounded-ui-md px-2 text-xs has-[>svg]:px-1.5 [&_svg:not([class*="size-"])]:size-3',
        sm: 'h-8 gap-1.5 rounded-ui-md px-3 has-[>svg]:px-2.5',
        lg: 'h-10 rounded-ui-md px-6 has-[>svg]:px-4',
        icon: 'size-9',
        'icon-xs': 'size-6 rounded-ui-md [&_svg:not([class*="size-"])]:size-3',
        'icon-sm': 'size-8',
        'icon-lg': 'size-10'
      }
    },
    defaultVariants: {
      variant: 'default',
      size: 'default'
    }
  }
)

type ButtonVariant = NonNullable<VariantProps<typeof buttonVariants>['variant']>
type ShadcnButtonSize = NonNullable<VariantProps<typeof buttonVariants>['size']>
type LegacyButtonSize = 'small' | 'medium' | 'large'

const appearanceVariants: Record<NonNullable<ButtonProps['appearance']>, ButtonVariant> = {
  primary: 'default',
  secondary: 'secondary',
  outline: 'outline',
  subtle: 'ghost',
  transparent: 'ghost'
}

function resolveButtonSize(size: ButtonProps['size'], iconOnly: boolean): ShadcnButtonSize {
  if (size === 'small') return iconOnly ? 'icon-sm' : 'sm'
  if (size === 'large') return iconOnly ? 'icon-lg' : 'lg'
  if (size === 'medium' || size === undefined) return iconOnly ? 'icon' : 'default'
  return size
}

function buttonIconPadding(size: ShadcnButtonSize, hasText: boolean) {
  if (!hasText) return undefined
  if (size === 'xs' || size === 'icon-xs') return 'px-1.5'
  if (size === 'sm' || size === 'icon-sm') return 'px-2.5'
  if (size === 'lg' || size === 'icon-lg') return 'px-4'
  return 'px-3'
}

export interface ButtonProps
  extends
    Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, 'size'>,
    Omit<VariantProps<typeof buttonVariants>, 'size'> {
  as?: 'button'
  asChild?: boolean
  appearance?: 'primary' | 'secondary' | 'outline' | 'subtle' | 'transparent'
  size?: LegacyButtonSize | ShadcnButtonSize
  icon?: React.ReactNode
  iconPosition?: 'before' | 'after'
  shape?: 'rounded' | 'circular' | 'square'
}

export type AnchorButtonProps = Omit<React.AnchorHTMLAttributes<HTMLAnchorElement>, 'size'> &
  Omit<VariantProps<typeof buttonVariants>, 'size'> & {
    as: 'a'
    asChild?: boolean
    appearance?: ButtonProps['appearance']
    size?: ButtonProps['size']
    icon?: React.ReactNode
    iconPosition?: 'before' | 'after'
    shape?: 'rounded' | 'circular' | 'square'
  }

export const Button = React.forwardRef<
  HTMLButtonElement | HTMLAnchorElement,
  ButtonProps | AnchorButtonProps
>(function Button(
  {
    className,
    appearance,
    variant,
    size,
    as,
    asChild,
    icon,
    iconPosition = 'before',
    shape,
    children,
    type = 'button',
    ...props
  },
  ref
) {
  const Comp: React.ElementType = asChild ? Slot : TDesignButton
  const iconOnly = !children
  const resolvedVariant = variant ?? (appearance ? appearanceVariants[appearance] : 'default')
  const resolvedSize = resolveButtonSize(size, iconOnly)

  return React.createElement(
    Comp,
    {
      ref,
      'data-slot': 'button',
      'data-variant': resolvedVariant,
      'data-size': resolvedSize,
      type: as === 'a' ? undefined : type,
      ...(!asChild && {
        tag: as ?? 'button',
        theme: resolvedVariant === 'destructive' ? 'danger' : resolvedVariant === 'default' ? 'primary' : 'default',
        variant: resolvedVariant === 'outline' ? 'outline' : resolvedVariant === 'ghost' || resolvedVariant === 'link' ? 'text' : 'base',
        size: resolvedSize === 'lg' || resolvedSize === 'icon-lg' ? 'large' : resolvedSize === 'sm' || resolvedSize === 'xs' || resolvedSize === 'icon-sm' || resolvedSize === 'icon-xs' ? 'small' : 'medium'
      }),
      className: cn(
        buttonVariants({ variant: resolvedVariant, size: resolvedSize }),
        icon && buttonIconPadding(resolvedSize, Boolean(children)),
        shape === 'circular' && 'rounded-full',
        shape === 'square' && 'rounded-none',
        className
      ),
      ...props
    },
    asChild ? (
      children
    ) : (
      <>
        {iconPosition === 'before' && icon ? (
          <span className="ui-button-icon inline-flex shrink-0 items-center justify-center">
            {icon}
          </span>
        ) : null}
        {children}
        {iconPosition === 'after' && icon ? (
          <span className="ui-button-icon inline-flex shrink-0 items-center justify-center">
            {icon}
          </span>
        ) : null}
      </>
    )
  )
})

export function ToggleButton({ checked, ...props }: ButtonProps & { checked?: boolean }) {
  return <Button aria-pressed={checked} data-state={checked ? 'on' : 'off'} {...props} />
}
