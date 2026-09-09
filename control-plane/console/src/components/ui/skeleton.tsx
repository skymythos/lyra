// Source: shadcn/ui new-york-v4, MIT; adapted only for the theme namespace and Radix imports.
import { cn } from './utils'

function Skeleton({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      data-slot="skeleton"
      className={cn('animate-pulse rounded-ui-md bg-ui-accent', className)}
      {...props}
    />
  )
}

export { Skeleton }
