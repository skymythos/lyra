import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import { healthModelScope } from './llmHealthViewModel'

const source = readFileSync(new URL('./LlmHealthView.tsx', import.meta.url), 'utf8')

test('API Health 以单一滚动查询读取健康和内嵌缓存指标', () => {
  assert.match(source, /monitoringQueryOptions\(timeRange\.preset !== 'custom'\)/)
  assert.match(
    source,
    /const requestScope = \(\) => \{\s*const requestRange = resolveDateTimeRangeForRequest\(timeRange\)/
  )
  assert.match(source, /\.\.\.llmHealthRangeQuery\(requestRange\)/)
  assert.doesNotMatch(source, /useMemo\(\(\) => resolveDateTimeRangeForRequest/)

  assert.match(source, /queryKey:\s*\[\s*'usage\/llm_health'/)
  assert.match(source, /const cacheMetrics = health \? apis\.toLlmCacheHealth\(health\) : undefined/)
  assert.doesNotMatch(source, /usageLlmCache|usage\/llm_cache|const cacheQuery = useQuery/)
})

test('API Health 的单一请求消费 React Query cancellation signal', () => {
  assert.equal(source.match(/queryFn: \(\{ signal \}\)/g)?.length, 1)
  assert.match(source, /apis\.usageLlmHealth\([\s\S]*\{ signal \}\)/)
})

test('未配置监控数据源时提示明确原因，并停止自动重试和轮询', () => {
  assert.match(source, /尚未接入监控数据源/)
  assert.match(source, /retry: shouldRetryMetrics/)
  assert.match(source, /isMetricsNotConfigured\(query\.state\.error\) \? false : pollingOptions\.refetchInterval/)
  assert.match(source, /onClick=\{\(\) => void healthQuery\.refetch\(\)\}/)
})
const chartSource = readFileSync(
  new URL('../../../components/common/InteractiveTrendChart.tsx', import.meta.url),
  'utf8'
)
test('health model scope omits overview and trims a selected model', () => {
  assert.equal(healthModelScope(''), undefined)
  assert.equal(healthModelScope('  claude-sonnet-5  '), 'claude-sonnet-5')
})

test('一个共享模型选择器同时控制健康和内嵌缓存指标', () => {
  assert.equal(source.match(/<FamilyModelPicker/g)?.length, 1)
  assert.match(source, /const model = healthModelScope\(selectedModel\)/)
  assert.match(source, /const requestScope = \(\) => \{[\s\S]*model/)
  assert.match(source, /apis\.usageLlmHealth\(requestScope\(\), \{ signal \}\)/)
  assert.match(source, /apis\.toLlmCacheHealth\(health\)/)
  assert.doesNotMatch(source, /cacheModel|缓存模型|Cache model/)
  assert.match(source, /ariaLabel=\{copy\('选择模型范围', 'Choose model scope'\)\}/)
  assert.match(source, /<ConsoleInlineFilterBar\b/)
})

test('health page does not expose the provider 429 implementation note', () => {
  assert.doesNotMatch(source, /上游供应商返回的 429 不计入平台限流/)
  assert.doesNotMatch(source, /Provider 429 responses are excluded from platform limits/)
})

test('cache trend keeps explanations behind accessible compact tooltips', () => {
  assert.match(
    source,
    /aria-label=\{copy\(\s*'缓存命中率计算说明',\s*'How cache hit rate is calculated'\s*\)\}/
  )
  assert.match(
    source,
    /aria-label=\{copy\(\s*'缓存数据完整性说明',\s*'About partial cache data'\s*\)\}/
  )
  assert.match(source, /copy\('部分数据', 'Partial data'\)/)
  assert.equal(source.match(/relationship="description"/g)?.length, 2)
  assert.doesNotMatch(source, /<Text\s+as="p"/)
})

test('缓存 KPI 和趋势由同一健康查询的内嵌缓存数据驱动', () => {
  assert.match(
    source,
    /const isInitialLoading = loading \|\| \(healthQuery\.isLoading && !health\)/
  )
  assert.match(source, /const cacheMetrics = health \? apis\.toLlmCacheHealth\(health\) : undefined/)
  assert.match(source, /healthQuery\.isError/)
  assert.match(source, /healthQuery\.isError[\s\S]*<CacheTrendCard/)
  assert.match(source, /onRetry=\{\(\) => void healthQuery\.refetch\(\)\}/)
})

test('shared trends expose pointer and keyboard details without internal scrolling', () => {
  assert.match(chartSource, /isolatedTrendIndexes\(values\)/)
  assert.match(chartSource, /item\.isolatedIndexes\.map\(index =>/)
  assert.match(chartSource, /onPointerMove=/)
  assert.match(chartSource, /event\.key === 'ArrowLeft'/)
  assert.match(chartSource, /event\.key === 'ArrowRight'/)
  assert.match(chartSource, /role="tooltip"/)
  assert.match(chartSource, /aria-describedby=\{activePoint \? tooltipId : undefined\}/)
  assert.match(chartSource, /overflow: 'hidden'/)
  assert.match(chartSource, /points\[index\]\?\.xLabel/)
})
