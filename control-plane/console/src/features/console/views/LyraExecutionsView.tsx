import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { lyraExecutions, lyraExecutionDetail, type LyraExecution } from '@/api/endpoints/lyra'
import { Table } from 'tdesign-react'
import { Button } from '@/components/ui/button'
import { MessageBar, MessageBarBody } from '@/components/ui/display'
import { ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { useConsoleState } from '@/features/console/state/platformConsoleState'

const PAGE_SIZE = 50

export default function LyraExecutionsView() {
  const { ready, sessionKey } = useConsoleState({ loadApiKeys: false })
  return <LyraExecutionsContent key={sessionKey} ready={ready} sessionKey={sessionKey} />
}

function LyraExecutionsContent({ ready, sessionKey }: { ready: boolean; sessionKey: string | null }) {
  const { copy } = useI18n()
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState('')
  const list = useQuery({ queryKey: ['lyra/executions', sessionKey, page], queryFn: ({ signal }) => lyraExecutions(signal, { page, page_size: PAGE_SIZE }), enabled: ready })
  const detail = useQuery({ queryKey: ['lyra/execution', sessionKey, selected], queryFn: ({ signal }) => lyraExecutionDetail(selected, signal), enabled: ready && !!selected })
  const execution = detail.data?.execution
  return <ConsoleSection fillViewport><div className="mx-auto w-full max-w-[1200px] px-2 py-4 lg:px-6 lg:py-10">
    <h1 className="text-3xl font-bold">{copy('Lyra 执行记录', 'Lyra executions')}</h1><p className="mt-2 text-sm text-ui-muted-foreground">{copy('查看执行状态、用量与已结算费用；尚未结算的费用显示为 0。', 'Review execution status, usage and settled cost; unsettled cost is shown as 0.')}</p>
    {selected ? <section className="mt-6 space-y-4"><Button appearance="secondary" onClick={() => setSelected('')}>{copy('返回列表', 'Back to list')}</Button>{detail.isLoading ? <p>{copy('加载中…', 'Loading…')}</p> : detail.isError || !execution ? <MessageBar intent="error"><MessageBarBody>{copy('无法加载执行详情。', 'Unable to load execution details.')} <Button appearance="subtle" onClick={() => void detail.refetch()}>{copy('重试', 'Retry')}</Button></MessageBarBody></MessageBar> : <><h2 className="break-all text-xl font-semibold">{execution.execution_id}</h2><dl className="grid gap-4 sm:grid-cols-2">{[[copy('模型', 'Model'), execution.model], [copy('状态', 'Status'), execution.status], [copy('模式', 'Mode'), execution.mode], [copy('开始时间', 'Started'), execution.started_at], [copy('结束时间', 'Finished'), execution.finished_at || '—'], [copy('输入 Token', 'Input tokens'), execution.input_tokens], [copy('输出 Token', 'Output tokens'), execution.output_tokens], [copy('总 Token', 'Total tokens'), execution.total_tokens], [copy('费用（USD）', 'Cost (USD)'), execution.cost_usd]].map(([label, value]) => <div key={label} className="border-b border-ui-border py-2"><dt className="text-sm text-ui-muted-foreground">{label}</dt><dd className="mt-1 break-all">{value}</dd></div>)}</dl></>}</section> : !ready || list.isLoading ? <p className="mt-6">{copy('加载中…', 'Loading…')}</p> : list.isError ? <div className="mt-6"><MessageBar intent="error"><MessageBarBody>{copy('无法加载执行记录。', 'Unable to load executions.')} <Button appearance="subtle" onClick={() => void list.refetch()}>{copy('重试', 'Retry')}</Button></MessageBarBody></MessageBar></div> : <div className="mt-6 overflow-x-auto"><Table<LyraExecution>
      rowKey="execution_id"
      size="small"
      style={{ minWidth: 700 }}
      data={list.data?.items ?? []}
      columns={[
        { colKey: 'model', title: copy('模型', 'Model') },
        { colKey: 'status', title: copy('状态', 'Status') },
        { colKey: 'started_at', title: copy('开始时间', 'Started') },
        { colKey: 'total_tokens', title: copy('总 Token', 'Total tokens') },
        { colKey: 'cost_usd', title: copy('费用（USD）', 'Cost (USD)') },
        { colKey: 'action', title: copy('操作', 'Action'), cell: ({ row }) => <Button appearance="subtle" onClick={() => setSelected(row.execution_id)}>{copy('详情', 'Details')}</Button> }
      ]}
      empty={page === 1 ? copy('暂无执行记录。', 'No executions yet.') : copy('此页没有执行记录。', 'No executions on this page.')}
    /></div>}
    {!selected && ready && <div className="mt-4 flex flex-wrap items-center gap-3 text-sm">
      {list.data && <span>{copy(`共 ${list.data.total} 条，第 ${page} 页`, `${list.data.total} total, page ${page}`)}</span>}
      <Button appearance="secondary" disabled={page === 1 || list.isFetching} onClick={() => setPage(current => current - 1)}>{copy('上一页', 'Previous')}</Button>
      <Button appearance="secondary" disabled={list.isFetching || !list.data || page * PAGE_SIZE >= list.data.total} onClick={() => setPage(current => current + 1)}>{copy('下一页', 'Next')}</Button>
    </div>}
  </div></ConsoleSection>
}
