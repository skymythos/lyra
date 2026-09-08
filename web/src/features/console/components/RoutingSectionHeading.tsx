import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'

interface RoutingSectionHeadingProps {
  icon: React.ReactNode
  title: string
  description: string
  titleAdornment?: React.ReactNode
}

export function RoutingSectionHeading({
  icon,
  title,
  description,
  titleAdornment
}: RoutingSectionHeadingProps) {
  return (
    <div style={{ display: 'flex', alignItems: 'flex-start', gap: 12 }}>
      <div
        aria-hidden="true"
        style={{
          alignItems: 'center',
          background: tokens.colorNeutralBackground3,
          borderRadius: tokens.borderRadiusMedium,
          color: tokens.colorBrandForeground1,
          display: 'flex',
          height: 32,
          justifyContent: 'center',
          width: 32
        }}>
        {icon}
      </div>
      <div style={{ minWidth: 0 }}>
        <div style={{ alignItems: 'center', display: 'flex', gap: 4 }}>
          <Text block size={400} weight="semibold">
            {title}
          </Text>
          {titleAdornment}
        </div>
        <Text block size={200} style={{ color: tokens.colorNeutralForeground3, marginTop: 2 }}>
          {description}
        </Text>
      </div>
    </div>
  )
}
