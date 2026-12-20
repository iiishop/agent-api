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

type AuditLease = Pick<Lease, 'id' | 'name' | 'purpose' | 'quota' | 'used_tokens'
  | 'issued_at' | 'expires_at' | 'status'> & { revoked_at: number | null }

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
  | { status: 'ready'; report: AuditReport }
  | { status: 'error'; message: string }

// Mount only for an open audit view. An omitted ID requests the global snapshot.
export function useAudit(token: string, invalidate: () => void, keyId?: string) {
  const [state, setState] = useState<AuditState>({ status: 'loading' })
  const [revision, refresh] = useReducer(n => n + 1, 0)

  useLayoutEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    setState({ status: 'loading' })
    async function load() {
      try {
        const report = await admin<AuditReport>(token, signal,
          keyId === undefined ? 'audit' : `audit?key_id=${encodeURIComponent(keyId)}`)
        if (signal.aborted) return
        if (report.lease?.id !== keyId || !Array.isArray(report.days) || !Array.isArray(report.models)) {
          throw new Error()
        }
        setState({ status: 'ready', report })
      } catch (error) {
        if (signal.aborted) return
        const status = error instanceof AdminError ? error.status : undefined
        if (status === 401 || status === 403) return invalidate()
        setState({ status: 'error', message: status === 404
          ? '未找到该 Key，请返回列表刷新。' : '无法读取用量，请检查连接后重试。' })
      }
    }
    void load()
    return () => controller.abort()
  }, [token, invalidate, keyId, revision])

  return { ...state, refresh }
}
