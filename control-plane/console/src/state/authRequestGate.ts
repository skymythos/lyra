export interface LatestRequestGate {
  start(): number
  invalidate(): void
  isCurrent(version: number): boolean
}

export function createLatestRequestGate(): LatestRequestGate {
  let currentVersion = 0

  return {
    start() {
      currentVersion += 1
      return currentVersion
    },
    invalidate() {
      currentVersion += 1
    },
    isCurrent(version) {
      return version === currentVersion
    }
  }
}
