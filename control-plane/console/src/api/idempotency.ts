// Idempotency-Key helper. See Spec §0.6.

import { createRandomUUID } from '../lib/randomUUID'

export function newIdempotencyKey(): string {
  return createRandomUUID()
}
