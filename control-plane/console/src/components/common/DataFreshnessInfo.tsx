import './DataFreshnessInfo.styles.css'
import { Button } from '@/components/ui/button'
import { Tooltip } from '@/components/ui/tooltip'
import { Info20Regular } from '@/components/ui/icons'

import { useI18n } from '@/i18n/I18nProvider'

import { DATA_FRESHNESS_CONTENT, type DataFreshnessKind } from './dataFreshnessContent'

const useStyles = () =>
  ({
    trigger: 'apigo-components-common-datafreshnessinfo-0-trigger',
    surface: 'apigo-components-common-datafreshnessinfo-1-surface',
    content: 'apigo-components-common-datafreshnessinfo-2-content',
    title: 'apigo-components-common-datafreshnessinfo-3-title'
  }) as const

export function DataFreshnessInfo({ kind }: { kind: DataFreshnessKind }) {
  const styles = useStyles()
  const { copy } = useI18n()
  const content = DATA_FRESHNESS_CONTENT[kind]
  const title = copy(content.zh.title, content.en.title)
  const detail = copy(content.zh.detail, content.en.detail)

  return (
    <Tooltip
      content={{
        children: (
          <span className={styles.content}>
            <span className={styles.title}>{title}</span>
            <span>{detail}</span>
          </span>
        ),
        className: styles.surface
      }}
      relationship="description"
      withArrow>
      <Button
        aria-label={title}
        appearance="subtle"
        className={styles.trigger}
        icon={<Info20Regular />}
        shape="circular"
        size="small"
      />
    </Tooltip>
  )
}
