import { useLayoutEffect, useReducer, useState } from 'react'
import { admin, AdminError, type Lease } from './admin'

export interface Usage {
  input_tokens: number
  output_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
  total_tokens: number
}

type ModelUsage = Usage & { model: string }
export interface AuditDay extends Usage {
  day: string
  keys?: (Usage & { key_id: string; name: string })[]
  models: ModelUsage[]
}

export type AuditLease = Pick<
  Lease,
  'id' | 'name' | 'purpose' | 'quota' | 'used_tokens' | 'issued_at' | 'expires_at' | 'status'
> & { revoked_at: number | null }

export interface AuditReport {
  today: string
  today_usage: Usage
  total: Usage
  days: AuditDay[]
  models: ModelUsage[]
  lease?: AuditLease
}

export function endTime(lease: Pick<AuditLease, 'status' | 'expires_at' | 'revoked_at'>) {
  return lease.status === 'revoked'
    ? { label: '撤销', seconds: lease.revoked_at }
    : { label: '到期', seconds: lease.expires_at }
}

type AuditState =
  | { status: 'loading' }
  | { status: 'ready'; report: AuditReport; readAt: number; busy?: boolean; stale?: boolean }
  | { status: 'error'; message: string; missing: boolean }

function validUsage(u: Usage) {
  return (
    u &&
    [u.total_tokens, u.input_tokens, u.output_tokens, u.cache_read_tokens, u.cache_write_tokens].every(
      (n) => Number.isFinite(n) && n >= 0,
    )
  )
}

function validCounter(value: number | bigint) {
  return typeof value === 'bigint' || Number.isSafeInteger(value)
}

function validReport(r: AuditReport, id?: string) {
  const l = r.lease
  const models = (rows: ModelUsage[]) =>
    Array.isArray(rows) && rows.every((m) => validUsage(m) && typeof m.model === 'string')
  return (
    l?.id === id &&
    (!l ||
      ([l.issued_at, l.expires_at, l.revoked_at ?? 0].every(
        (t) => Number.isFinite(t) && Math.abs(t) <= 8640000000000,
      ) &&
        validCounter(l.quota) && l.quota > 0 &&
        validCounter(l.used_tokens) && l.used_tokens >= 0)) &&
    Number.isFinite(Date.parse(r.today)) &&
    validUsage(r.today_usage) &&
    validUsage(r.total) &&
    models(r.models) &&
    Array.isArray(r.days) &&
    r.days.every(
      (d) =>
        validUsage(d) &&
        Number.isFinite(Date.parse(d.day)) &&
        models(d.models) &&
        (id !== undefined ||
          (Array.isArray(d.keys) && d.keys.every((k) => validUsage(k) && typeof k.key_id === 'string'))),
    )
  )
}

export function useAudit(token: string, invalidate: () => void, keyId?: string) {
  const [state, setState] = useState<AuditState>({ status: 'loading' })
  const [revision, refresh] = useReducer((n) => n + 1, 0)

  // Never carry a previous snapshot across an authorization or object change.
  useLayoutEffect(() => setState({ status: 'loading' }), [token, keyId])
  useLayoutEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    setState((old) => (old.status === 'ready' ? { ...old, busy: true } : { status: 'loading' }))
    async function load() {
      try {
        const report = await admin<AuditReport>(
          token,
          signal,
          keyId === undefined ? 'audit' : `audit?key_id=${encodeURIComponent(keyId)}`,
        )
        if (signal.aborted) return
        if (!validReport(report, keyId)) throw new Error()
        setState({ status: 'ready', report, readAt: Date.now() })
      } catch (error) {
        if (signal.aborted) return
        const status = error instanceof AdminError ? error.status : undefined
        if (status === 401 || status === 403) {
          setState({ status: 'loading' })
          return invalidate()
        }
        const missing = status === 404 || status === 400
        setState((old) =>
          !missing && old.status === 'ready'
            ? { ...old, busy: false, stale: true }
            : {
                status: 'error',
                missing,
                message:
                  status === 404
                    ? '未找到该 Key。'
                    : status === 400
                      ? '请重新选择 Key。'
                      : '用量读取失败，请检查连接后重试。',
              },
        )
      }
    }
    void load()
    return () => controller.abort()
  }, [token, invalidate, keyId, revision])

  return { ...state, refresh }
}
