import { isLosslessNumber, parse } from 'lossless-json'

export interface Lease {
  id: string
  name: string
  purpose: string
  models: string[]
  quota: number | bigint
  used_tokens: number | bigint
  issued_at: number
  expires_at: number
  status: 'active' | 'scheduled' | 'expired' | 'revoked' | 'unresolved' | 'exhausted'
  key_available: boolean
  key?: string
  api_url: string
}

export interface Channel {
  revision: number
  name: string
  models: string[]
  type: 'openai' | 'anthropic' | 'ollama' | 'llama_server'
  base_url: string
  has_api_key: boolean
  quota?: number | null
  disabled: boolean
}

export function channelTarget(row: Pick<Channel, 'name' | 'revision'>) {
  return JSON.stringify([row.name, row.revision])
}

export type Action = 'leases' | 'leases/revoke' | 'channels' | 'settings'
  | `channels/${'enable' | 'disable' | 'probe' | 'delete' | 'update'}`

export class AdminError extends Error {
  constructor(readonly status: number, readonly code?: string) {
    super()
  }
}

export async function admin<T>(token: string, signal: AbortSignal,
  path: Action | 'leases?all=true' | 'audit' | `audit?key_id=${string}`, body?: object): Promise<T> {
  const response = await fetch('/admin/' + path, {
    method: body ? 'POST' : 'GET', mode: 'same-origin', redirect: 'error',
    credentials: 'omit', cache: 'no-store', signal: AbortSignal.any([signal, AbortSignal.timeout(10000)]),
    headers: { Authorization: 'Bearer ' + token, ...(body && { 'Content-Type': 'application/json' }) },
    body: JSON.stringify(body),
  })
  if (!response.ok) {
    const detail = [400, 409].includes(response.status) ? await response.json().catch(() => null) : null
    throw new AdminError(response.status, detail?.error)
  }
  if (path === 'leases' || path === 'leases?all=true' || path.startsWith('audit?key_id=')) {
    // Preserve int64 lease counters before JSON rounding can erase the last token.
    return parse(await response.text(), (key, value) => {
      if (!isLosslessNumber(value)) return value
      return key === 'quota' || key === 'used_tokens' ? value.valueOf() : Number(value.value)
    }) as T
  }
  return response.json()
}

export function currentLease(row: Lease, now = Date.now()): Lease {
  if (row.status === 'revoked' || row.status === 'expired') {
    return row.key ? { ...row, key: undefined, key_available: false } : row
  }
  if (row.expires_at * 1000 <= now) {
    return { ...row, status: 'expired', key_available: false, key: undefined }
  }
  if (row.key && (row.status !== 'active' || !row.key_available)) return { ...row, key: undefined }
  return row
}

export function describeError(error: unknown, path: Action) {
  if (!(error instanceof AdminError)) return '无法确认操作结果，请检查连接并刷新核对。'
  switch (error.code) {
    case 'channel_changed': return '渠道配置已更改，请重新打开确认。'
    case 'self_url': return '已阻止回环，请将 Base URL 换成上游地址，不能使用本机网关地址。'
    case 'self_key': return '已阻止回环，上游 Key 不能使用本机签发的 Key 或管理员令牌。'
    case 'api_key_required': return '修改地址须重填或清除上游 Key。'
    case 'invalid_url': return '无法解析上游地址，请检查 Base URL。'
  }
  if (error.status === 404) return '记录已移除，请刷新列表。'
  if (error.status === 409) return '渠道名称已存在，请更换名称。'
  if (path === 'channels/probe') return error.status === 400 ? '请先配置有效的上游地址。' : '测活失败，请核对地址和凭据。'
  if (error.status === 400) return path === 'leases' ? '请检查输入，未指定模型时需有已启用渠道提供模型。' : '请检查名称、地址、凭据与模型列表。'
  return '网关处理失败，请刷新核对。'
}
