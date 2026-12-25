import type { ProviderUsage } from '@/api/types'

export function formatProviderUsageJson(usage: ProviderUsage, exactJson?: string | null): string {
  if (exactJson) {
    try {
      JSON.parse(exactJson)
      return prettyPrintExactJson(exactJson)
    } catch {
      // A rolling deployment can briefly pair a malformed exact snapshot with
      // the structured field. The structured field remains the safe fallback.
    }
  }
  return JSON.stringify(usage, null, 2)
}

export function prettyPrintExactJson(json: string): string {
  let result = ''
  let depth = 0
  let index = 0
  let inString = false
  let escaped = false

  while (index < json.length) {
    const char = json[index]
    if (inString) {
      result += char
      if (escaped) escaped = false
      else if (char === '\\') escaped = true
      else if (char === '"') inString = false
      index += 1
      continue
    }

    switch (char) {
      case '"':
        inString = true
        result += char
        break
      case '{':
      case '[': {
        result += char
        const next = nextNonWhitespace(json, index + 1)
        const empty = (char === '{' && next === '}') || (char === '[' && next === ']')
        if (!empty) {
          depth += 1
          result += `\n${'  '.repeat(depth)}`
        }
        break
      }
      case '}':
      case ']': {
        const previous = previousNonWhitespace(json, index - 1)
        const empty = (char === '}' && previous === '{') || (char === ']' && previous === '[')
        if (!empty) {
          depth -= 1
          result += `\n${'  '.repeat(depth)}`
        }
        result += char
        break
      }
      case ',':
        result += `,\n${'  '.repeat(depth)}`
        break
      case ':':
        result += ': '
        break
      default:
        if (!/\s/.test(char)) result += char
    }
    index += 1
  }
  return result
}

function nextNonWhitespace(json: string, start: number): string | undefined {
  for (let index = start; index < json.length; index += 1) {
    if (!/\s/.test(json[index])) return json[index]
  }
  return undefined
}

function previousNonWhitespace(json: string, start: number): string | undefined {
  for (let index = start; index >= 0; index -= 1) {
    if (!/\s/.test(json[index])) return json[index]
  }
  return undefined
}
