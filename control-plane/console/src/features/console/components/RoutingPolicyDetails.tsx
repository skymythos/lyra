import { Badge, Card, Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import { KeyRound, Layers3, Route } from 'lucide-react'

import type { LegacyRoutingRule } from '@/features/console/state/platformConsoleState'
import { useI18n } from '@/i18n/I18nProvider'
import { getIntlLocale } from '@/i18n/locale'
import { RoutingSectionHeading } from './RoutingSectionHeading'
import { RoutingPolicyObservability } from './RoutingPolicyObservability'

interface RoutingPolicyDetailsProps {
  apiKeys: readonly { id: string; name: string; requestPrefix: string }[]
  rule: LegacyRoutingRule
  platformScope: string | null
}

export function RoutingPolicyDetails({ apiKeys, rule, platformScope }: RoutingPolicyDetailsProps) {
  const { copy, locale } = useI18n()
  const apiKeysById = new Map(apiKeys.map(apiKey => [apiKey.id, apiKey]))

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 24 }}>
      <section style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
        <RoutingSectionHeading
          icon={<Route size={17} />}
          title={copy('基础信息', 'Policy details')}
          description={copy('策略状态与匹配顺序。', 'Policy status and matching order.')}
        />
        <Card appearance="outline">
          <div
            style={{
              display: 'grid',
              gap: 20,
              gridTemplateColumns: 'repeat(auto-fit, minmax(150px, 1fr))'
            }}>
            <div>
              <Text block size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                {copy('状态', 'Status')}
              </Text>
              <Badge
                appearance="filled"
                color={rule.status === 'active' ? 'success' : 'subtle'}
                style={{ marginTop: 6 }}>
                {rule.status === 'active' ? copy('启用', 'Active') : copy('暂停', 'Paused')}
              </Badge>
            </div>
            <div>
              <Text block size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                {copy('优先级', 'Priority')}
              </Text>
              <Text block size={300} weight="semibold" style={{ marginTop: 4 }}>
                {rule.priority}
              </Text>
            </div>
            <div>
              <Text block size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                {copy('更新时间', 'Updated')}
              </Text>
              <Text block size={300} style={{ marginTop: 4 }}>
                {new Date(rule.updatedAt).toLocaleString(getIntlLocale(locale))}
              </Text>
            </div>
            <div>
              <Text block size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                {copy('版本', 'Version')}
              </Text>
              <Text
                block
                size={300}
                style={{ fontFamily: tokens.fontFamilyMonospace, marginTop: 4 }}>
                v{rule.version}
              </Text>
            </div>
          </div>
          <Text block size={200} style={{ color: tokens.colorNeutralForeground3, marginTop: 16 }}>
            ID
          </Text>
          <Text block size={300} style={{ fontFamily: tokens.fontFamilyMonospace, marginTop: 4 }}>
            {rule.id}
          </Text>
        </Card>
      </section>

      <RoutingPolicyObservability policyId={rule.id} platformScope={platformScope} />

      <section style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
        <RoutingSectionHeading
          icon={<Layers3 size={17} />}
          title={copy('模型与回退', 'Models and fallback')}
          description={copy(
            '该策略允许的模型及故障回退顺序。',
            'Allowed models and fallback order for this policy.'
          )}
        />
        <Card appearance="outline">
          <Text block size={200} weight="semibold">
            {copy('模型范围', 'Model scope')}
          </Text>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, marginTop: 10 }}>
            {rule.allowedModels.length === 0 ? (
              <Badge appearance="outline" color="brand">
                {copy('全部模型', 'All models')}
              </Badge>
            ) : (
              rule.allowedModels.map(model => (
                <Badge
                  key={model}
                  appearance="outline"
                  style={{ fontFamily: tokens.fontFamilyMonospace }}>
                  {model}
                </Badge>
              ))
            )}
          </div>

          <Text block size={200} weight="semibold" style={{ marginTop: 20 }}>
            {copy('回退模式', 'Fallback mode')}
          </Text>
          <Text block size={300} style={{ marginTop: 6 }}>
            {rule.fallbackMode === 'auto'
              ? copy('自动选择可用模型', 'Automatically select an available model')
              : copy('按配置顺序回退', 'Use the configured fallback order')}
          </Text>

          {rule.fallbackMode === 'explicit' ? (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8, marginTop: 12 }}>
              {rule.fallbackChains.length === 0 ? (
                <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                  {copy('未配置回退链', 'No fallback chains configured')}
                </Text>
              ) : (
                rule.fallbackChains.map(chain => (
                  <div
                    key={chain.primaryModel}
                    style={{
                      backgroundColor: tokens.colorNeutralBackground2,
                      borderRadius: tokens.borderRadiusMedium,
                      padding: '10px 12px'
                    }}>
                    <Text style={{ fontFamily: tokens.fontFamilyMonospace }}>
                      {[chain.primaryModel, ...chain.fallbackModels].join(' → ')}
                    </Text>
                  </div>
                ))
              )}
            </div>
          ) : null}
        </Card>
      </section>

      <section style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
        <RoutingSectionHeading
          icon={<KeyRound size={17} />}
          title={copy('API Key 范围', 'API key scope')}
          description={copy(
            '当前会应用这条策略的 API Key。',
            'API keys that currently use this policy.'
          )}
        />
        <Card appearance="outline">
          {rule.apiKeyScope === 'all' ? (
            <Text>
              {copy('全部 API Key（包括后续新增）', 'All API keys, including future keys')}
            </Text>
          ) : rule.boundApiKeyIds.length === 0 ? (
            <Text style={{ color: tokens.colorNeutralForeground3 }}>
              {copy('未选择 API Key', 'No API keys selected')}
            </Text>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              {rule.boundApiKeyIds.map(apiKeyId => {
                const apiKey = apiKeysById.get(apiKeyId)
                return (
                  <div
                    key={apiKeyId}
                    style={{ alignItems: 'center', display: 'flex', gap: 10, minWidth: 0 }}>
                    <KeyRound aria-hidden="true" size={15} />
                    <Text weight="semibold">{apiKey?.name ?? apiKeyId}</Text>
                    {apiKey ? (
                      <Text
                        size={200}
                        style={{
                          color: tokens.colorNeutralForeground3,
                          fontFamily: tokens.fontFamilyMonospace
                        }}>
                        {apiKey.requestPrefix}
                      </Text>
                    ) : null}
                  </div>
                )
              })}
            </div>
          )}
        </Card>
      </section>
    </div>
  )
}
