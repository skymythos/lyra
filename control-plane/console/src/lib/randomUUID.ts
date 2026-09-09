type RandomSource = Pick<Crypto, 'getRandomValues'> & Partial<Pick<Crypto, 'randomUUID'>>

function hex(value: number): string {
  return value.toString(16).padStart(2, '0')
}

export function createRandomUUID(
  source: RandomSource | null | undefined = globalThis.crypto
): string {
  if (typeof source?.randomUUID === 'function') {
    return source.randomUUID()
  }
  if (typeof source?.getRandomValues !== 'function') {
    throw new Error('Secure random number generation is unavailable')
  }

  const bytes = source.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80

  return [
    bytes.subarray(0, 4),
    bytes.subarray(4, 6),
    bytes.subarray(6, 8),
    bytes.subarray(8, 10),
    bytes.subarray(10, 16)
  ]
    .map(part => Array.from(part, hex).join(''))
    .join('-')
}
