import { ConsolePanel } from './ConsolePanel'
import { useQuery } from '@tanstack/react-query'

import { Badge, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { tokens } from '@/components/ui/tokens'

import { accountLoginDevices } from '@/api/endpoints/auth'
import { SkeletonBlock, SkeletonLine } from '@/components/common/PageSkeleton'
import { normalizeLoginDevices } from '@/features/console/state/loginDevices'
import { useI18n } from '@/i18n/I18nProvider'
import { formatBrowserDateTime } from '@/lib/dateTime'
import { useAuth } from '@/state/AuthContext'

const mono: React.CSSProperties = {
  fontVariantNumeric: 'tabular-nums',
  fontFamily: tokens.fontFamilyMonospace
}

export default function LoginDevicesSection() {
  const { copy } = useI18n()
  const { user } = useAuth()
  const loginDevicesQuery = useQuery({
    queryKey: ['account', 'login-devices', user?.id],
    queryFn: accountLoginDevices,
    enabled: Boolean(user)
  })
  const loginDevices = loginDevicesQuery.data ? normalizeLoginDevices(loginDevicesQuery.data) : []

  return (
    <ConsolePanel>
      {loginDevicesQuery.isLoading ? (
        <div
          aria-busy="true"
          aria-label={copy('正在加载设备', 'Loading devices')}
          className="space-y-4 py-3">
          {[0, 1, 2].map(item => (
            <div className="flex items-center justify-between gap-4" key={item}>
              <div className="flex-1 space-y-2">
                <SkeletonLine className="w-32" />
                <SkeletonLine className="w-24" />
              </div>
              <div className="space-y-2 text-right">
                <SkeletonBlock className="ml-auto h-4 w-24" />
                <SkeletonBlock className="ml-auto h-4 w-36" />
              </div>
            </div>
          ))}
        </div>
      ) : loginDevicesQuery.isError ? (
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 12,
            marginTop: 16
          }}>
          <Text size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
            {copy('登录设备加载失败', 'Could not load login devices')}
          </Text>
          <Button
            appearance="secondary"
            size="small"
            onClick={() => void loginDevicesQuery.refetch()}>
            {copy('重试', 'Retry')}
          </Button>
        </div>
      ) : loginDevices.length === 0 ? (
        <Text size={200} style={{ color: tokens.colorNeutralForeground3, marginTop: 16 }}>
          {copy('暂无登录设备记录', 'No login device records yet')}
        </Text>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', marginTop: 12 }}>
          {loginDevices.map((device, index) => (
            <div
              className="login-device-row"
              key={`${device.device}-${device.browser}-${device.last_login_at}`}
              style={{
                padding: '14px 0',
                borderTop: index === 0 ? 'none' : `1px solid ${tokens.colorNeutralStroke2}`
              }}>
              <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                  <Text size={300} weight="semibold">
                    {copy(
                      device.device === 'Unknown device' ? '未知设备' : device.device,
                      device.device
                    )}
                  </Text>
                  {device.is_current ? (
                    <Badge appearance="tint" color="success" size="small">
                      {copy('当前设备', 'Current')}
                    </Badge>
                  ) : null}
                </div>
                <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                  {copy(
                    device.browser === 'Unknown browser' ? '未知浏览器' : device.browser,
                    device.browser
                  )}
                </Text>
              </div>
              <div className="login-device-meta">
                <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground2 }}>
                  {device.ip || copy('IP 未知', 'IP unknown')}
                </Text>
                <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                  {copy('最近登录', 'Last login')} · {formatBrowserDateTime(device.last_login_at)}
                </Text>
              </div>
            </div>
          ))}
        </div>
      )}
    </ConsolePanel>
  )
}
