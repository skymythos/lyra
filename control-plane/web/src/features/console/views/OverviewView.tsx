import {
  ArrowUpRight,
  BookOpen,
  Building2,
  Gauge,
  KeyRound,
  Receipt,
  ScrollText,
  Users
} from 'lucide-react'
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useNavigate } from 'react-router-dom'

import { usageTrend } from '@/api/endpoints/console'
import { Button } from '@/components/ui/button'
import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import { DataFreshnessInfo } from '@/components/common/DataFreshnessInfo'
import { InteractiveTrendChart } from '@/components/common/InteractiveTrendChart'
import { SkeletonBlock } from '@/components/common/PageSkeleton'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { ConsolePageSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { ModelCostShareBars } from '@/features/console/components/ModelCostShareBars'
import { ProgressBar } from '@/features/console/components/ProgressBar'
import { WorkspaceCreateDialog } from '@/features/console/components/WorkspaceCreateDialog'
import { useWorkspace } from '@/features/console/state/legacyWorkspace'
import { resolvePersonalEnterpriseGuide } from '@/features/console/views/personalEnterpriseGuide'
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
  const [createWorkspaceOpen, setCreateWorkspaceOpen] = useState(false)
  const { workspaces, workspace, permissions, overviewLoading, setActiveWorkspace } = useWorkspace()
  const enterpriseGuide = resolvePersonalEnterpriseGuide(workspace.type, workspaces)
  const trendQuery = useQuery({
    queryKey: [
      'usage/trend',
      workspace.id,
      permissions.scope,
      DEFAULT_MONITORING_TIME_RANGE,
      'hour',
      'requests'
    ],
    queryFn: () =>
      usageTrend({
        workspace_id: workspace.id,
        range: DEFAULT_MONITORING_TIME_RANGE,
        bucket: 'hour',
        metric: 'requests'
      }),
    enabled: Boolean(workspace.id)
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
  const totalModelCost = workspace.modelMetrics.reduce((sum, model) => sum + model.costUsd, 0)
  const topModels = [...workspace.modelMetrics].sort((a, b) => b.costUsd - a.costUsd).slice(0, 10)
  const topKeys = [...workspace.apiKeys].sort((a, b) => b.d30SpendUsd - a.d30SpendUsd).slice(0, 10)
  const totalKeySpend = workspace.apiKeys.reduce((sum, key) => sum + key.d30SpendUsd, 0) || 1
  const totalMemberSpend =
    (workspace.members ?? []).reduce((sum, member) => sum + member.monthSpendUsd, 0) || 1
  const memberSpend =
    workspace.type === 'enterprise' && permissions.canViewTeamUsage ? workspace.members : null
  const quickLinks = [
    ...(workspace.type === 'enterprise' && permissions.canManageWorkspace
      ? [
          {
            to: '/workspace/company',
            icon: <Users className="h-4 w-4" />,
            label: copy('管理企业成员', 'Manage company members')
          }
        ]
      : []),
    ...(permissions.canViewBilling
      ? [
          {
            to: '/workspace/billing',
            icon: <Receipt className="h-4 w-4" />,
            label: copy('查看消费记录', 'View cost records')
          }
        ]
      : []),
    {
      to: '/workspace/usage',
      icon: <Gauge className="h-4 w-4" />,
      label: copy('查看用量', 'View usage')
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
            {enterpriseGuide ? (
              <section
                aria-label={copy('企业 Workspace 指引', 'Enterprise Workspace guide')}
                className="overview-enterprise-guide">
                <div className="overview-enterprise-guide__copy">
                  <span className="overview-enterprise-guide__icon" aria-hidden="true">
                    <Building2 size={18} />
                  </span>
                  <div>
                    <Text size={400} weight="semibold">
                      {enterpriseGuide.kind === 'switch'
                        ? copy(
                            '切换到已有的 Enterprise Workspace',
                            'Switch to your Enterprise Workspace'
                          )
                        : copy('准备让团队一起使用？', 'Ready to bring your team?')}
                    </Text>
                    <Text as="p" className="overview-enterprise-guide__description" size={300}>
                      {enterpriseGuide.kind === 'switch'
                        ? copy(
                            `${enterpriseGuide.workspaceLabel} 已经关联到你的账号。切换后可邀请成员，并管理团队 API Key 与限额；Personal Workspace 会继续保留。`,
                            `${enterpriseGuide.workspaceLabel} is already linked to your account. Switch to invite members and manage team API keys and limits. Your Personal Workspace stays available.`
                          )
                        : copy(
                            'Personal Workspace 会继续保留。创建 Enterprise Workspace 后，可邀请成员，并通过 API Key 与管理员分配的消费限额管理团队使用。',
                            'Your Personal Workspace stays available. Create an Enterprise Workspace to invite members and manage team access with API keys and administrator-assigned spending limits.'
                          )}
                    </Text>
                  </div>
                </div>
                <div className="overview-enterprise-guide__actions">
                  <Button
                    aria-label={copy(
                      enterpriseGuide.kind === 'switch'
                        ? `切换到 ${enterpriseGuide.workspaceLabel}`
                        : '创建 Enterprise Workspace',
                      enterpriseGuide.kind === 'switch'
                        ? `Switch to ${enterpriseGuide.workspaceLabel}`
                        : 'Create an Enterprise Workspace'
                    )}
                    appearance="primary"
                    icon={<Building2 size={16} />}
                    onClick={() =>
                      enterpriseGuide.kind === 'switch'
                        ? setActiveWorkspace(enterpriseGuide.workspaceId)
                        : setCreateWorkspaceOpen(true)
                    }>
                    {copy(
                      enterpriseGuide.kind === 'switch'
                        ? `切换到 ${enterpriseGuide.workspaceLabel}`
                        : '创建 Enterprise Workspace',
                      enterpriseGuide.kind === 'switch'
                        ? `Switch to ${enterpriseGuide.workspaceLabel}`
                        : 'Create an Enterprise Workspace'
                    )}
                  </Button>
                  <Button
                    aria-label={copy('查看 Enterprise 开通指南', 'Read the Enterprise setup guide')}
                    appearance="secondary"
                    as="a"
                    href={
                      locale === 'zh'
                        ? 'https://www.apigo.ai/docs/zh/platform/enterprise-workspace'
                        : 'https://www.apigo.ai/docs/platform/enterprise-workspace'
                    }
                    icon={<BookOpen size={16} />}>
                    {copy('查看完整指南', 'Read the setup guide')}
                  </Button>
                </div>
              </section>
            ) : null}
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
                value={formatUsd(workspace.monthSpendUsd)}
              />
              <OverviewMetric
                hint={copy('启用中', 'Active')}
                label={copy('API Key 数', 'API keys')}
                value={`${workspace.apiKeys.filter(key => key.status === 'active').length} / ${workspace.apiKeys.length}`}
              />
              <OverviewMetric
                hint={
                  workspace.type === 'enterprise'
                    ? copy('企业空间', 'Enterprise')
                    : copy('个人空间', 'Personal')
                }
                label={
                  workspace.type === 'enterprise' && permissions.canViewTeamUsage
                    ? copy('成员数', 'Members')
                    : copy('数据范围', 'Data scope')
                }
                value={
                  workspace.type === 'enterprise' && permissions.canViewTeamUsage
                    ? `${workspace.members?.length ?? 0}`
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
                  appearance="transparent"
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
                  appearance="transparent"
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
      <WorkspaceCreateDialog
        open={createWorkspaceOpen}
        onClose={() => setCreateWorkspaceOpen(false)}
      />
    </>
  )
}
