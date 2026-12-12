import type { ChatAttachment } from '@/api/endpoints/chat'

export const MAX_CHAT_ATTACHMENTS = 4
export const MAX_CHAT_FILE_BYTES = 8 * 1024 * 1024
export const MAX_CHAT_TOTAL_BYTES = 12 * 1024 * 1024

const nativeTypes: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
  pdf: 'application/pdf'
}
const textExtensions = [
  'txt',
  'md',
  'markdown',
  'csv',
  'tsv',
  'json',
  'jsonl',
  'xml',
  'yaml',
  'yml',
  'html',
  'htm',
  'css',
  'scss',
  'js',
  'jsx',
  'ts',
  'tsx',
  'mjs',
  'cjs',
  'py',
  'go',
  'rs',
  'java',
  'c',
  'h',
  'cpp',
  'hpp',
  'cs',
  'sh',
  'bash',
  'sql',
  'toml',
  'ini',
  'conf',
  'log',
  'rb',
  'php',
  'swift',
  'kt',
  'vue'
]
export const CHAT_FILE_ACCEPT = [...Object.keys(nativeTypes), ...textExtensions]
  .map(ext => `.${ext}`)
  .join(',')

function matchesSignature(bytes: Uint8Array, mime: string): boolean {
  const starts = (signature: number[], offset = 0) =>
    signature.every((value, i) => bytes[offset + i] === value)
  switch (mime) {
    case 'image/png':
      return starts([137, 80, 78, 71, 13, 10, 26, 10])
    case 'image/jpeg':
      return starts([255, 216, 255])
    case 'image/gif':
      return starts([71, 73, 70, 56, 55, 97]) || starts([71, 73, 70, 56, 57, 97])
    case 'image/webp':
      return starts([82, 73, 70, 70]) && starts([87, 69, 66, 80], 8)
    case 'application/pdf':
      return starts([37, 80, 68, 70, 45])
    default:
      return false
  }
}

function encodeBase64(bytes: Uint8Array): string {
  const chunks: string[] = []
  const chunkSize = 32766
  for (let offset = 0; offset < bytes.length; offset += chunkSize) {
    chunks.push(btoa(String.fromCharCode(...bytes.subarray(offset, offset + chunkSize))))
  }
  return chunks.join('')
}

function hasControlCharacters(value: string, allowTextWhitespace = false): boolean {
  for (const char of value) {
    const code = char.codePointAt(0) ?? 0
    if (allowTextWhitespace && (code === 9 || code === 10 || code === 13)) continue
    if (code < 32 || (code >= 127 && code <= 159)) return true
  }
  return false
}

export async function readChatFiles(
  files: File[],
  existing: readonly ChatAttachment[],
  copy: (zh: string, en: string) => string
): Promise<ChatAttachment[]> {
  if (files.length + existing.length > MAX_CHAT_ATTACHMENTS) {
    throw new Error(copy('最多上传 4 个文件。', 'You can attach at most 4 files.'))
  }
  let total = existing.reduce((sum, item) => sum + item.size_bytes, 0)
  const attachments: ChatAttachment[] = []
  for (const file of files) {
    const filename = file.name.trim()
    if (
      !filename ||
      new TextEncoder().encode(filename).length > 255 ||
      /[\\/]/.test(filename) ||
      hasControlCharacters(filename)
    ) {
      throw new Error(copy('文件名无效。', 'Invalid filename.'))
    }
    if (file.size < 1 || file.size > MAX_CHAT_FILE_BYTES) {
      throw new Error(
        copy(
          `文件 ${filename} 必须大于 0 且不超过 8 MiB。`,
          `File ${filename} must be nonempty and no larger than 8 MiB.`
        )
      )
    }
    total += file.size
    if (total > MAX_CHAT_TOTAL_BYTES) {
      throw new Error(
        copy('附件总大小不能超过 12 MiB。', 'Attachments cannot exceed 12 MiB in total.')
      )
    }
    const ext = filename.includes('.') ? filename.split('.').pop()!.toLowerCase() : ''
    const nativeMime = Object.hasOwn(nativeTypes, ext) ? nativeTypes[ext] : undefined
    if (!nativeMime && !textExtensions.includes(ext)) {
      throw new Error(copy(`不支持文件类型：${filename}。`, `Unsupported file type: ${filename}.`))
    }
    const sourceMime = file.type.toLowerCase().trim()
    if (
      nativeMime &&
      sourceMime &&
      sourceMime !== nativeMime &&
      sourceMime !== 'application/octet-stream'
    ) {
      throw new Error(
        copy(
          `文件类型与扩展名不匹配：${filename}。`,
          `File type does not match its extension: ${filename}.`
        )
      )
    }
    if (
      !nativeMime &&
      (sourceMime.startsWith('image/') ||
        sourceMime === 'application/pdf' ||
        sourceMime.startsWith('application/vnd.openxmlformats-') ||
        sourceMime === 'application/zip')
    ) {
      throw new Error(copy(`不支持文件类型：${filename}。`, `Unsupported file type: ${filename}.`))
    }
    let bytes: Uint8Array
    try {
      bytes = new Uint8Array(await file.arrayBuffer())
    } catch {
      throw new Error(copy(`无法读取文件：${filename}。`, `Could not read file: ${filename}.`))
    }
    if (bytes.length !== file.size) {
      throw new Error(
        copy(`文件大小不一致：${filename}。`, `File size does not match its content: ${filename}.`)
      )
    }
    if (nativeMime) {
      if (!matchesSignature(bytes, nativeMime)) {
        throw new Error(
          copy(
            `文件内容与类型不匹配：${filename}。`,
            `File content does not match its type: ${filename}.`
          )
        )
      }
    } else {
      try {
        const decoded = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
        if (hasControlCharacters(decoded, true)) throw new Error()
      } catch {
        throw new Error(
          copy(
            `文件不是有效的 UTF-8 文本：${filename}。`,
            `File is not valid UTF-8 text: ${filename}.`
          )
        )
      }
    }
    attachments.push({
      filename,
      mime_type: nativeMime ?? 'text/plain',
      source_mime_type: sourceMime || nativeMime || 'text/plain',
      representation: nativeMime ? 'native' : 'extracted_text',
      encoding: 'base64',
      size_bytes: bytes.length,
      data: encodeBase64(bytes)
    })
  }
  return attachments
}
