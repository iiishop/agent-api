import type { AuditDay, AuditReport, Usage } from './useAudit'

export type Scope = '当日' | '七天合计' | '累计'
export interface View {
  end: string
  day: string
  pinned: boolean
  scope: Scope
  byKey: boolean
  limit: number
}
export const shift = (day: string, offset: number) =>
  new Date(Date.parse(day) + offset * 86400000).toISOString().slice(0, 10)

export function initialView(today: string, detail: boolean, origin?: View): View {
  if (detail && origin) return { ...origin, byKey: false, pinned: origin.scope === '当日', limit: 5 }
  return (
    origin ?? {
      end: today,
      day: today,
      scope: detail ? '累计' : '当日',
      byKey: !detail,
      pinned: false,
      limit: 5,
    }
  )
}

export function week(report: AuditReport, end: string) {
  const start = shift(end, -6)
  const days = new Map(report.days.filter((d) => d.day >= start && d.day <= end).map((d) => [d.day, d]))
  return Array.from({ length: 7 }, (_, i) => {
    const day = shift(start, i)
    return { day, record: days.get(day) }
  })
}

const fields = [
  'total_tokens',
  'input_tokens',
  'output_tokens',
  'cache_read_tokens',
  'cache_write_tokens',
] as const
export const labels = ['总计', '输入', '输出', '缓存读取', '缓存写入']
export const fmt = (n: number | bigint) => n.toLocaleString('en-US')
export const gap = (u: Usage) =>
  u.total_tokens - u.input_tokens - u.output_tokens - u.cache_read_tokens - u.cache_write_tokens
export function values(u: Usage) {
  const unknown = u.total_tokens > 0 && gap(u) === u.total_tokens
  return fields.map((f, i) => (i && unknown ? '—' : fmt(u[f])))
}

export interface Row {
  id: string
  name: string
  usage: Usage
}
const zero = (): Usage => ({
  total_tokens: 0,
  input_tokens: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
})
function add(to: Usage, from: Usage) {
  for (const field of fields) to[field] += from[field]
}

export function breakdown(report: AuditReport, period: ReturnType<typeof week>, view: View) {
  const rows = new Map<string, Row>()
  const total = zero()
  function include(id: string, name: string, usage: Usage) {
    let row = rows.get(id)
    if (!row) {
      row = { id, name, usage: zero() }
      rows.set(id, row)
    }
    add(row.usage, usage)
  }
  function models(items: AuditDay['models']) {
    for (const m of items) include(m.model, m.model, m)
  }
  if (view.scope === '累计') {
    add(total, report.total)
    models(report.models)
  } else {
    for (const { day, record } of period) {
      if (!record || (view.scope === '当日' && view.day !== day)) continue
      add(total, record)
      if (view.byKey) for (const k of record.keys ?? []) include(k.key_id, k.name, k)
      else models(record.models)
    }
  }
  return {
    total,
    rows: [...rows.values()].sort(
      (a, b) => b.usage.total_tokens - a.usage.total_tokens || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0),
    ),
  }
}
