import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const source = readFileSync(new URL('./TokenTrendPanel.tsx', import.meta.url), 'utf8')

test('未配置监控数据源时 Token 趋势展示配置提示并停止自动重试和轮询', () => {
  assert.match(source, /尚未接入监控数据源，暂时无法提供 Token 趋势/)
  assert.match(source, /retry: shouldRetryMetrics/)
  assert.match(source, /isMetricsNotConfigured\(current\.state\.error\) \? false : pollingOptions\.refetchInterval/)
})
