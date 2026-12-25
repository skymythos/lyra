import type { LlmRequestLog, LyraContentCandidate, LyraRequestContent } from '@/api/types'
import { prettyPrintExactJson } from '@/lib/providerUsage'

export type ContentText = { display: string; copy: string }

function objectValue(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function stringEnd(json: string, start: number): number {
  let escaped = false
  for (let index = start + 1; index < json.length; index += 1) {
    if (escaped) escaped = false
    else if (json[index] === '\\') escaped = true
    else if (json[index] === '"') return index + 1
  }
  return json.length
}

function valueEnd(json: string, start: number): number {
  if (json[start] === '"') return stringEnd(json, start)
  if (json[start] !== '{' && json[start] !== '[') {
    let index = start
    while (index < json.length && !/[\s,}\]]/.test(json[index])) index += 1
    return index
  }
  let depth = 0
  for (let index = start; index < json.length; index += 1) {
    if (json[index] === '"') index = stringEnd(json, index) - 1
    else if (json[index] === '{' || json[index] === '[') depth += 1
    else if (json[index] === '}' || json[index] === ']') {
      depth -= 1
      if (depth === 0) return index + 1
    }
  }
  return json.length
}

function skipWhitespace(json: string, index: number): number {
  while (index < json.length && /\s/.test(json[index])) index += 1
  return index
}

function objectFields(json: string): Map<string, string> | null {
  try {
    if (!objectValue(JSON.parse(json))) return null
    const fields = new Map<string, string>()
    let index = skipWhitespace(json, 0) + 1
    while ((index = skipWhitespace(json, index)) < json.length && json[index] !== '}') {
      const end = stringEnd(json, index)
      const key = JSON.parse(json.slice(index, end)) as string
      index = skipWhitespace(json, end)
      if (json[index] !== ':') return null
      const start = skipWhitespace(json, index + 1)
      index = valueEnd(json, start)
      fields.set(key, json.slice(start, index))
      index = skipWhitespace(json, index)
      if (json[index] === ',') index += 1
    }
    return fields
  } catch {
    return null
  }
}

function arrayElements(json: string): string[] {
  try {
    if (!Array.isArray(JSON.parse(json))) return []
    const elements: string[] = []
    let index = skipWhitespace(json, 0) + 1
    while ((index = skipWhitespace(json, index)) < json.length && json[index] !== ']') {
      const end = valueEnd(json, index)
      elements.push(json.slice(index, end))
      index = skipWhitespace(json, end)
      if (json[index] === ',') index += 1
    }
    return elements
  } catch {
    return []
  }
}

export function exactJsonText(json: string): ContentText {
  return { display: prettyPrintExactJson(json), copy: json }
}

function exactValueText(json: string): ContentText {
  const value: unknown = JSON.parse(json)
  return typeof value === 'string' ? { display: value, copy: value } : exactJsonText(json)
}

export function lyraRequestSections(content: LyraRequestContent): {
  instructions: ContentText | null
  input: ContentText
  request: ContentText
  original: ContentText | null
  originalExact: boolean
} {
  const fields = objectFields(content.request_json)!
  const instructions: string[] = []
  for (const name of ['instructions', 'system']) {
    const value = fields.get(name)
    if (value != null && value !== 'null') instructions.push(exactValueText(value).display)
  }
  const messages = fields.get('messages')
  for (const list of [fields.get('input'), messages]) {
    if (!list) continue
    for (const message of arrayElements(list)) {
      const role = objectFields(message)?.get('role')
      if (role && ['system', 'developer'].includes(JSON.parse(role))) {
        instructions.push(exactJsonText(message).display)
      }
    }
  }
  const inputValues = [fields.get('input'), messages].filter(
    (value): value is string => value != null
  )
  const input =
    inputValues.length === 1
      ? exactValueText(inputValues[0])
      : inputValues.length > 1
        ? exactJsonText(`{"input":${inputValues[0]},"messages":${inputValues[1]}}`)
        : exactJsonText(content.request_json)
  const originalExact = Boolean(
    typeof content.original_request_json === 'string' && objectFields(content.original_request_json)
  )
  const original = originalExact
    ? exactJsonText(content.original_request_json!)
    : objectValue(content.original_request)
      ? exactJsonText(JSON.stringify(content.original_request))
      : null
  const instructionText = instructions.join('\n\n')
  return {
    instructions: instructionText ? { display: instructionText, copy: instructionText } : null,
    input,
    request: exactJsonText(content.request_json),
    original,
    originalExact
  }
}

export function contentDeadline(content: unknown): number | null {
  if (
    !objectValue(content) ||
    !objectValue(content.request) ||
    typeof content.request_json !== 'string' ||
    !objectFields(content.request_json) ||
    typeof content.output !== 'string' ||
    typeof content.redacted !== 'boolean' ||
    typeof content.expires_at !== 'string'
  ) {
    return null
  }
  const deadline = Date.parse(content.expires_at)
  return Number.isFinite(deadline) ? deadline : null
}

export function candidateSource(
  candidate: LyraContentCandidate,
  selected: LlmRequestLog,
  candidates: LlmRequestLog[]
): LlmRequestLog | undefined {
  return candidates.find(
    call => call.api_key_id === selected.api_key_id && call.id === candidate.request_id
  )
}

export function contentCandidates(content: LyraRequestContent): LyraContentCandidate[] {
  if (!Array.isArray(content.candidates)) return []
  return content.candidates.filter(
    candidate =>
      objectValue(candidate) &&
      typeof candidate.request_id === 'string' &&
      typeof candidate.model === 'string' &&
      typeof candidate.output === 'string'
  )
}
