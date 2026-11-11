import { ArrowUpRight, Gauge, KeyRound, Receipt, ScrollText, Users } from 'lucide-react'
import { useQuery } from '@tanstack/react-query'
import { useNavigate } from 'react-router-dom'

import { usageTrend } from '@/api/endpoints/console'
import { Button } from 'tdesign-react'
import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import { DataFreshnessInfo } from '@/components/common/DataFreshnessInfo'
import { InteractiveTrendChart } from '@/components/common/InteractiveTrendChart'
import { SkeletonBlock } from '@/components/common/PageSkeleton'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { ConsolePageSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { ModelCostShareBars } from '@/features/console/components/ModelCostShareBars'
import { ProgressBar } from '@/features/console/components/ProgressBar'
import { useConsoleState } from '@/features/console/state/platformConsoleState'
import { useI18n } from '@/i18n/I18nProvider'
import { formatNumber, formatUsd } from '@/lib/formatCurrency'
import { DEFAULT_MONITORING_TIME_RANGE } from '@/lib/monitoringRefresh'
import {
  clientTimeZone,
  formatTrendAxisTimestamp,
  formatTrendTimestamp,
  niceTrendMax
} from '@/lib/trendPresentation'

import './OverviewView.styles.css'

const mono: React.CSSProperties = {
  fontVariantNumeric: 'tabular-nums',
  fontFamily: tokens.fontFamilyMonospace
}

function OverviewMetric({
  label,
  value,
  hint
}: {
  label: React.ReactNode
  value: React.ReactNode
  hint: React.ReactNode
}) {
  return (
    <div className="overview-metric">
      <Text className="overview-metric__label locale-uppercase" size={100} weight="semibold">
        {label}
      </Text>
      <Text as="p" className="overview-metric__value" size={700} weight="semibold">
        {value}
      </Text>
      <Text as="p" className="overview-metric__hint" size={200}>
        {hint}
      </Text>
    </div>
  )
}

export default function OverviewView() {
  const { copy, locale } = useI18n()
  const navigate = useNavigate()
  const { platform, permissions, overviewLoading, ready, sessionKey } = useConsoleState()
  const trendQuery = useQuery({
    queryKey: [
      'usage/trend',
      sessionKey,
      permissions.scope,
      DEFAULT_MONITORING_TIME_RANGE,
      'hour',
      'requests'
    ],
    queryFn: () =>
      usageTrend({
        range: DEFAULT_MONITORING_TIME_RANGE,
        bucket: 'hour',
        metric: 'requests'
      }),
    enabled: ready
  })
  const timeZone = clientTimeZone()
  const trend = (trendQuery.data?.points ?? []).map((point, index) => {
    const title = formatTrendTimestamp(point.ts, locale, timeZone)
    return {
      key: `${point.ts}-${index}`,
      xLabel: point.label ?? formatTrendAxisTimestamp(point.ts, locale, timeZone),
      title,
      values: { requests: point.value },
      details: [{ label: copy('时间', 'Time'), value: title }]
    }
  })
  const trendMax = niceTrendMax(trend.map(point => point.values.requests))
  const trendTicks = [
    ...new Set([0, 0.25, 0.5, 0.75, 1].map(ratio => Math.round(trendMax * ratio)))
  ]
  const totalModelCost = platform.modelMetrics.reduce((sum, model) => sum + model.costUsd, 0)
  const topModels = [...platform.modelMetrics].sort((a, b) => b.costUsd - a.costUsd).slice(0, 10)
  const topKeys = [...platform.apiKeys].sort((a, b) => b.d30SpendUsd - a.d30SpendUsd).slice(0, 10)
  const totalKeySpend = platform.apiKeys.reduce((sum, key) => sum + key.d30SpendUsd, 0) || 1
  const totalMemberSpend =
    (platform.members ?? []).reduce((sum, member) => sum + member.monthSpendUsd, 0) || 1
  const memberSpend = permissions.canViewTeamUsage ? platform.members : null
  const quickLinks = [
    ...(permissions.canManageWorkspace
      ? [
          {
            to: '/workspace/members',
            icon: <Users className="h-4 w-4" />,
            label: copy('管理成员', 'Manage members')
          }
        ]
      : []),
    ...(permissions.canViewBilling
      ? [
          {
            to: '/workspace/provider-ledger',
            icon: <Receipt className="h-4 w-4" />,
            label: copy('查看采购流水', 'View procurement ledger')
          }
        ]
      : []),
    {
      to: '/workspace/health',
      icon: <Gauge className="h-4 w-4" />,
      label: copy('查看接口健康', 'View API health')
    },
    {
      to: '/workspace/logs',
      icon: <ScrollText className="h-4 w-4" />,
      label: copy('查看日志', 'View logs')
    }
  ]

  return (
    <>
      <ConsolePageHeader title={copy('总览', 'Overview')} />
      <ConsoleSection>
        {overviewLoading ? (
          <ConsolePageSkeleton
            label={copy('正在加载总览', 'Loading overview')}
            variant="overview"
          />
        ) : (
          <div className="overview-canvas">
            <section
              className="console-responsive-two-column overview-metrics"
              aria-label={copy('核心数据', 'Core metrics')}>
              <OverviewMetric
                hint={copy('本月累计', 'Month-to-date')}
                label={
                  permissions.scope === 'self'
                    ? copy('我的本月消费', 'My month spend')
                    : copy('本月消费', 'Month spend')
                }
                value={platform.monthSpendUsd == null ? '—' : formatUsd(platform.monthSpendUsd)}
              />
              <OverviewMetric
                hint={copy('启用中', 'Active')}
                label={copy('API Key 数', 'API keys')}
                value={`${platform.apiKeys.filter(key => key.status === 'active').length} / ${platform.apiKeys.length}`}
              />
              <OverviewMetric
                hint={copy('平台全局', 'Platform-wide')}
                label={
                  permissions.canViewTeamUsage
                    ? copy('成员数', 'Members')
                    : copy('数据范围', 'Data scope')
                }
                value={
                  permissions.canViewTeamUsage
                    ? `${platform.members?.length ?? 0}`
                    : permissions.scope === 'self'
                      ? copy('仅本人', 'Self only')
                      : copy('个人', 'Personal')
                }
              />
            </section>
            <section
              className="overview-analysis"
              aria-label={copy('用量与成本', 'Usage and cost')}>
              <div className="overview-trend">
                <div className="overview-region-header">
                  <div className="overview-region-title">
                    <Text as="p" size={300} weight="semibold" style={{ margin: 0 }}>
                      {copy('近 1 天请求量', 'Requests · last day')}
                    </Text>
                    <DataFreshnessInfo kind="usageSnapshot" />
                  </div>
                  <div className="overview-trend__metadata">
                    <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
                      {copy('最近 24 小时', 'Last 24 hours')} · {timeZone}
                    </Text>
                    <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
                      {trendQuery.data?.unit ?? copy('单位 · 次', 'unit · requests')}
                    </Text>
                  </div>
                </div>
                <div className="overview-trend__chart">
                  {trendQuery.isLoading ? (
                    <div
                      aria-busy="true"
                      aria-label={copy('正在加载趋势', 'Loading trend')}
                      className="py-2">
                      <SkeletonBlock className="h-48 w-full" />
                    </div>
                  ) : trendQuery.isError ? (
                    <Text size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
                      {trendQuery.error instanceof Error
                        ? trendQuery.error.message
                        : String(trendQuery.error)}
                    </Text>
                  ) : trend.length === 0 ? (
                    <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                      {copy('近 1 天暂无请求数据。', 'No request data in the last day.')}
                    </Text>
                  ) : (
                    <InteractiveTrendChart
                      ariaLabel={copy('近 1 天请求量趋势', 'Request trend over the last day')}
                      colors={{
                        background: tokens.colorNeutralBackground1,
                        border: tokens.colorNeutralStroke1,
                        focus: tokens.colorBrandForeground1,
                        grid: tokens.colorNeutralStroke2,
                        muted: tokens.colorNeutralForeground3,
                        text: tokens.colorNeutralForeground1
                      }}
                      formatTick={formatNumber}
                      formatValue={formatNumber}
                      height={220}
                      keyboardHint={copy(
                        '使用左右方向键查看每小时请求量',
                        'Use the left and right arrow keys to inspect hourly requests'
                      )}
                      maxValue={trendMax}
                      points={trend}
                      series={[
                        {
                          key: 'requests',
                          label: copy('请求数', 'Requests'),
                          color: tokens.colorBrandForeground1
                        }
                      ]}
                      unavailableLabel={copy('暂无数据', 'No data')}
                      yTicks={trendTicks}
                    />
                  )}
                </div>
              </div>
              <div className="overview-cost-share">
                <div className="overview-region-title">
                  <Text as="p" size={300} weight="semibold" style={{ margin: 0 }}>
                    {copy('成本占比 · 按模型 Top 10', 'Cost share · top 10 models')}
                  </Text>
                  <DataFreshnessInfo kind="usageSnapshot" />
                </div>
                <ModelCostShareBars
                  items={topModels.map(model => ({ label: model.model, costUsd: model.costUsd }))}
                  locale={locale}
                  totalCostUsd={totalModelCost}
                />
              </div>
            </section>
            <section className="overview-detail" aria-label={copy('消费明细', 'Spend detail')}>
              <div className="overview-detail__header">
                <div className="overview-region-title">
                  <Text size={300} weight="semibold">
                    {memberSpend
                      ? copy('成员开销', 'Member spend')
                      : copy('API Key 消费占比 · Top 10', 'Spend by API key · Top 10')}
                  </Text>
                  <DataFreshnessInfo kind="usageSnapshot" />
                </div>
                <Button
                  theme="default" variant="text"
                  size="small"
                  onClick={() =>
                    navigate(memberSpend ? '/workspace/company' : '/workspace/api-keys')
                  }>
                  {memberSpend
                    ? copy('查看全部 →', 'View all →')
                    : copy('查看密钥 →', 'View keys →')}
                </Button>
              </div>
              <div
                aria-label={
                  memberSpend ? undefined : copy('API Key 消费 Top 10', 'Top 10 API keys by spend')
                }
                className="overview-detail__rows"
                role={memberSpend ? undefined : 'region'}
                tabIndex={memberSpend ? undefined : 0}>
                {memberSpend
                  ? memberSpend.slice(0, 6).map(member => {
                      const pct = Math.round((member.monthSpendUsd / totalMemberSpend) * 100)
                      return (
                        <div className="overview-detail-row" key={member.id}>
                          <div className="overview-detail-row__topline">
                            <span className="overview-detail-row__identity">
                              <span className="overview-member-avatar">
                                {member.name.slice(0, 1)}
                              </span>
                              <Text size={300} weight="medium">
                                {member.name}
                              </Text>
                              <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                                {member.email}
                              </Text>
                            </span>
                            <Text className="overview-detail-row__amount" size={200} style={mono}>
                              {formatUsd(member.monthSpendUsd)} · {pct}%
                            </Text>
                          </div>
                          <ProgressBar
                            label={copy(
                              `${member.name} 成员开销占比`,
                              `${member.name} spend share`
                            )}
                            percent={pct}
                            valueText={`${pct}%`}
                          />
                        </div>
                      )
                    })
                  : topKeys.map(key => {
                      const pct = Math.round((key.d30SpendUsd / totalKeySpend) * 100)
                      return (
                        <div className="overview-detail-row" key={key.id}>
                          <div className="overview-detail-row__topline">
                            <span className="overview-detail-row__identity">
                              <KeyRound
                                className="h-4 w-4"
                                style={{ color: tokens.colorBrandForeground1 }}
                              />
                              <Text size={300} weight="medium">
                                {key.name}
                              </Text>
                              <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                                {key.use}
                              </Text>
                            </span>
                            <Text className="overview-detail-row__amount" size={200} style={mono}>
                              {formatUsd(key.d30SpendUsd)} · {pct}%
                            </Text>
                          </div>
                          <ProgressBar
                            label={copy(`${key.name} 消费占比`, `${key.name} spend share`)}
                            percent={pct}
                            valueText={`${pct}%`}
                          />
                        </div>
                      )
                    })}
              </div>
            </section>
            <nav className="overview-quick-links" aria-label={copy('快捷操作', 'Quick actions')}>
              {quickLinks.map(item => (
                <Button
                  theme="default" variant="text"
                  className="overview-quick-link"
                  key={item.to}
                  onClick={() => navigate(item.to)}>
                  <span className="overview-quick-link__leading">
                    <span className="overview-quick-link__icon">{item.icon}</span>
                    <Text size={300} weight="semibold">
                      {item.label}
                    </Text>
                  </span>
                  <ArrowUpRight className="h-4 w-4 overview-quick-link__arrow" />
                </Button>
              ))}
            </nav>
          </div>
        )}
      </ConsoleSection>
    </>
  )
}
