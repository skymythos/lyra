export const DATA_FRESHNESS_CONTENT = {
  realtimeMetrics: {
    zh: {
      title: '实时指标延迟说明',
      detail:
        '实时健康指标通常在请求发生后约 0～20 秒可见。滚动时间范围每 5 秒自动刷新，切回页面时会立即更新；自定义历史范围保持固定快照。'
    },
    en: {
      title: 'Live metrics delay',
      detail:
        'Live health metrics normally become available about 0–20 seconds after a request. Rolling ranges refresh every 5 seconds and when you return to the page; custom historical ranges stay fixed.'
    }
  },
  aggregateMetrics: {
    zh: {
      title: '性能指标更新说明',
      detail:
        '性能与缓存指标来自近 7 天匿名聚合请求，最新观测通常在请求发生后约 0～20 秒进入统计。页面每 5 秒自动刷新，切回页面时会立即更新。'
    },
    en: {
      title: 'Performance data freshness',
      detail:
        'Performance and cache metrics use anonymized requests from the last seven days. New observations normally enter the aggregate about 0–20 seconds after a request. The page refreshes every 5 seconds and when you return to it.'
    }
  },
  monitoringMetrics: {
    zh: {
      title: '运行观测更新说明',
      detail:
        '滚动时间范围每 5 秒自动刷新，切回页面时会立即更新；自定义历史范围保持固定快照。运行观测可能有短暂采集延迟，不作为计费或审计依据。'
    },
    en: {
      title: 'Runtime observation freshness',
      detail:
        'Rolling ranges refresh every 5 seconds and when you return to the page; custom historical ranges stay fixed. Runtime observations may be briefly delayed and are not billing or audit records.'
    }
  },
  usageDashboard: {
    zh: {
      title: '用量与监控更新说明',
      detail:
        'Token 与运行配额的滚动趋势每 5 秒自动刷新，切回页面时会立即更新；自定义历史范围保持固定快照。费用与归因仍是已完成结算的查询快照，请手动刷新或重新查询。'
    },
    en: {
      title: 'Usage and monitoring freshness',
      detail:
        'Rolling token and runtime-quota trends refresh every 5 seconds and when you return to the page; custom historical ranges stay fixed. Cost and attribution remain settled query snapshots; refresh or run the query again.'
    }
  },
  usageSnapshot: {
    zh: {
      title: '用量数据更新说明',
      detail:
        '用量、费用与调用记录来自已完成结算的数据查询快照。最新请求通常会在数秒后出现，上报重试时可能更久；结果不会自动追加，请刷新或重新查询。'
    },
    en: {
      title: 'Usage data freshness',
      detail:
        'Usage, cost, and call records are query snapshots of settled requests. New requests normally appear within a few seconds, but reporting retries may take longer. Results do not append automatically; refresh or run the query again.'
    }
  },
  billingSnapshot: {
    zh: {
      title: '账单数据更新说明',
      detail:
        '余额与累计消费仅包含已完成结算或已入账的记录。账单流水中的调用消费按 Workspace 时区 T+1 日结，当天账单次日生成；请刷新获取最新结果。'
    },
    en: {
      title: 'Billing data freshness',
      detail:
        'Balance and cumulative spend include only settled or posted records. Usage transactions close on T+1 in the workspace time zone, so today’s statement appears the next day. Refresh to get the latest results.'
    }
  },
  auditSnapshot: {
    zh: {
      title: '操作记录更新说明',
      detail:
        '操作记录在业务事务写入数据库后通常即可查询。当前结果是查询快照，不会自动追加；请重新查询或刷新查看新记录。'
    },
    en: {
      title: 'Audit log freshness',
      detail:
        'Audit events are normally available once the business transaction is recorded. Results are a query snapshot and do not append automatically; query or refresh to see new events.'
    }
  }
} as const

export type DataFreshnessKind = keyof typeof DATA_FRESHNESS_CONTENT
