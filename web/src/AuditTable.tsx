import { useLayoutEffect, useRef } from 'react'
import type { Usage } from './useAudit'
import { fmt, gap, labels, values, type Row, type View } from './auditData'

export function Note({ usage }: { usage: Usage }) {
  const missing = gap(usage)
  return missing > 0 ? (
    <p className="numberNote">
      {fmt(missing)} Token 未拆分。
      {missing === usage.total_tokens ? '仅上报总量，四项显示「—」。' : '四项仅列已报数。'}
    </p>
  ) : null
}
interface Data {
  rows: Row[]
  total: Usage
  view: View
}
export function Tip({ view, rows, total, middle, left }: Data & { middle: boolean; left: boolean }) {
  const top = rows.slice(0, 2)
  const clash = view.byKey && top.length === 2 && top[0].id.slice(-6) === top[1].id.slice(-6)
  function line(title: string, items: string[], id?: string) {
    return (
      <div key={id}>
        <b>
          {id && view.byKey ? (
            <>
              <span>{title}</span> · {id.slice(-6)}
            </>
          ) : (
            title
          )}
        </b>
        {items.map((v, i) => (
          <span key={labels[i]}>{v}</span>
        ))}
      </div>
    )
  }
  return (
    <div id="tip" aria-hidden="true" data-left={left} className={middle ? 'middle' : ''}>
      {line(view.day.slice(5) + ' · ' + (view.byKey ? 'Key' : '模型'), labels)}
      {rows.length ? (
        <>
          {line('合计', values(total))}
          {!clash && top.map((row) => line(row.name, values(row.usage), row.id))}
          <small>
            {gap(total) > 0 ? '含未拆分用量，' : ''}
            {clash ? '短 ID 重复，' : rows.length > 2 ? '前 2 / ' + rows.length + '，' : ''}完整明细见图下
          </small>
        </>
      ) : (
        '当日暂无用量记录'
      )}
    </div>
  )
}

function Cells({ usage }: { usage: Usage }) {
  return (
    <>
      {values(usage).map((v, i) => (
        <td key={labels[i]} data-l={labels[i]}>
          {v}
        </td>
      ))}
    </>
  )
}
export function AuditTable({
  rows,
  total,
  view,
  range,
  change,
  open,
}: Data & { range: string; change: (v: View) => void; open: (id: string) => void }) {
  const { scope, day, byKey, limit, pinned } = view
  const title = scope === '当日' ? day : scope === '累计' ? '生效以来' : range
  const group = byKey ? 'Key' : '模型'
  const n = rows.length
  const body = useRef<HTMLTableSectionElement>(null)
  const focus = useRef<number | null>(null)
  useLayoutEffect(() => {
    if (focus.current === null) return
    const row = body.current?.rows[focus.current + 1]
    ;(row?.querySelector('button') ?? row)?.focus()
    focus.current = null
  }, [limit])
  return (
    <>
      <div className="announce" role="status" aria-atomic="true">
        {title}，{n} 个{group}，
        {values(total)
          .map((v, i) => labels[i] + (v === '—' ? '未拆分' : v))
          .join('，')}
      </div>
      <div className="context">
        <b>{title}</b>
        <span className="sub">
          {n} 个{group} · {scope === '当日' && pinned ? '已固定 · ' : ''}
          {fmt(total.total_tokens)} Token
        </span>
      </div>
      <Note usage={total} />
      {n ? (
        <table aria-label={title + '按' + group + '统计'}>
          <thead>
            <tr>
              <th scope="col">{byKey ? '名称 / 审计 ID' : '模型'}</th>
              {labels.map((l) => (
                <th key={l} scope="col">
                  {l}
                </th>
              ))}
            </tr>
          </thead>
          <tbody ref={body}>
            <tr className="sum">
              <th scope="row">合计</th>
              <Cells usage={total} />
            </tr>
            {rows.slice(0, limit).map(({ id, name, usage }) => (
              <tr key={id} tabIndex={-1}>
                <th scope="row">
                  {byKey ? (
                    <button className="person" data-entry={id} onClick={() => open(id)}>
                      <b>{name}</b>
                      <span className="idLine">ID · {id}</span>
                    </button>
                  ) : (
                    name
                  )}
                </th>
                <Cells usage={usage} />
              </tr>
            ))}
          </tbody>
        </table>
      ) : (
        <div className="empty">
          {scope === '当日' ? '当日暂无用量记录，可选择其他日期。' : '暂无用量记录'}
        </div>
      )}
      {n > 5 && (
        <div className="more">
          <span>
            已显示 {Math.min(limit, n)} / {n}
          </span>
          <button
            onClick={() => {
              focus.current = limit < n ? limit : 0
              change({ ...view, limit: limit < n ? limit + 10 : 5 })
            }}
          >
            {limit < n ? '查看更多' : '收起明细'}
          </button>
        </div>
      )}
    </>
  )
}
