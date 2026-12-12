import { memo, useState } from 'react'
import { Download, FileText, X } from 'lucide-react'
import type { ChatAttachment } from '@/api/endpoints/chat'
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle
} from '@/components/ui/dialog'
import { useI18n } from '@/i18n/I18nProvider'

function fileSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`
  return bytes < 1024 * 1024
    ? `${(bytes / 1024).toFixed(1)} KiB`
    : `${(bytes / 1024 / 1024).toFixed(1)} MiB`
}

function textPreview(data: string) {
  const prefix = atob(data.slice(0, 16384))
  return new TextDecoder().decode(Uint8Array.from(prefix, char => char.charCodeAt(0)))
}

const Attachment = memo(function Attachment({
  file,
  index,
  onRemove
}: {
  file: ChatAttachment
  index: number
  onRemove?: (index: number) => void
}) {
  const { copy } = useI18n()
  const [preview, setPreview] = useState(false)
  const image = file.mime_type.startsWith('image/')
  const pdf = file.mime_type === 'application/pdf'
  const href = `data:${file.mime_type};base64,${file.data}`
  const label = (
    <>
      {image ? (
        <img className="chat-file-thumb" src={href} loading="lazy" alt="" />
      ) : (
        <span className={pdf ? 'chat-file-icon pdf' : 'chat-file-icon'}>
          <FileText size={19} aria-hidden />
        </span>
      )}
      <span className="chat-file-details">
        <bdi className="chat-file-name">{file.filename}</bdi>
        <span className="chat-file-size">
          {pdf ? 'PDF' : image ? file.mime_type.slice(6).toUpperCase() : copy('文本', 'Text')}
          {' · '}
          {fileSize(file.size_bytes)}
        </span>
      </span>
    </>
  )
  return (
    <div className="chat-file">
      {pdf ? (
        <a
          className="chat-file-open"
          download={file.filename}
          href={href}
          title={copy('下载', 'Download') + ' ' + file.filename}>
          {label}
          <Download size={14} aria-hidden />
        </a>
      ) : (
        <button
          type="button"
          className="chat-file-open"
          onClick={() => setPreview(true)}
          title={copy('预览', 'Preview') + ' ' + file.filename}>
          {label}
        </button>
      )}
      {onRemove && (
        <button
          type="button"
          className="chat-file-remove"
          onClick={() => onRemove(index)}
          aria-label={copy('移除', 'Remove') + ' ' + file.filename}>
          <X size={14} aria-hidden />
        </button>
      )}
      {preview && (
        <Dialog open onOpenChange={(_, data) => setPreview(data.open)}>
          <DialogSurface className="chat-file-preview">
            <DialogBody>
              <DialogTitle
                className="min-w-0 truncate"
                action={
                  <button
                    type="button"
                    className="chat-tool-btn"
                    onClick={() => setPreview(false)}
                    aria-label={copy('关闭预览', 'Close preview')}>
                    <X size={18} />
                  </button>
                }>
                {file.filename}
              </DialogTitle>
              <DialogContent>
                {image ? (
                  <img src={href} alt={file.filename} />
                ) : (
                  <>
                    <pre dir="auto">{textPreview(file.data)}</pre>
                    {file.data.length > 16384 && (
                      <small>
                        {copy(
                          '仅预览开头部分，发送时包含全文。',
                          'Preview truncated. The full text is sent.'
                        )}
                      </small>
                    )}
                  </>
                )}
              </DialogContent>
            </DialogBody>
          </DialogSurface>
        </Dialog>
      )}
    </div>
  )
})

export function ChatAttachments({
  files,
  onRemove
}: {
  files: ChatAttachment[]
  onRemove?: (index: number) => void
}) {
  return (
    <div className="chat-files">
      {files.map((file, index) => (
        <Attachment
          key={`${index}-${file.filename}`}
          file={file}
          index={index}
          onRemove={onRemove}
        />
      ))}
    </div>
  )
}
