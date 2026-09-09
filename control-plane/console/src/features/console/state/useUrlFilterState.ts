import { useCallback, useMemo, useState, type SetStateAction } from 'react'
import { useSearchParams } from 'react-router-dom'

interface DraftSnapshot<T> {
  source: string
  value: T
}

export function useUrlFilterState<T>(parse: (params: URLSearchParams) => T) {
  const [searchParams, setSearchParams] = useSearchParams()
  const source = searchParams.toString()
  const applied = useMemo(() => parse(new URLSearchParams(source)), [parse, source])
  const [snapshot, setSnapshot] = useState<DraftSnapshot<T>>(() => ({
    source,
    value: applied
  }))
  const draft = snapshot.source === source ? snapshot.value : applied

  const setDraft = useCallback(
    (next: SetStateAction<T>) => {
      setSnapshot(current => {
        const currentValue = current.source === source ? current.value : applied
        return {
          source,
          value: typeof next === 'function' ? (next as (value: T) => T)(currentValue) : next
        }
      })
    },
    [applied, source]
  )

  return {
    applied,
    draft,
    searchParams,
    setDraft,
    setSearchParams
  }
}
