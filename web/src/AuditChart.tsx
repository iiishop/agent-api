import { useEffect, useMemo, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { Icon } from './Icon'
import { AuditTable, Tip } from './AuditTable'
import { breakdown, fmt, shift, week, type Scope, type View } from './auditData'
import type { AuditReport } from './useAudit'

interface Props {
  report: AuditReport
  view: View
  change: (v: View) => void
  open: (id: string) => void
}

export function AuditChart({ report, view, change, open }: Props) {
  const { end, day, pinned, scope, byKey } = view
  const { days, today, lease } = report
  const period = useMemo(() => week(report, end), [report, end])
  const start = period[0].day
  const range =
    start.slice(0, 4) === end.slice(0, 4) ? start.slice(5) + ' – ' + end.slice(5) : start + ' – ' + end
  const last = days.at(-1)?.day
  const empty = !period.some((p) => p.record)
  const [tip, setTip] = useState(false)
  const data = useMemo(() => breakdown(report, period, view), [report, period, view])
  const max = Math.max(1, ...period.map((p) => p.record?.total_tokens ?? 0))
  const scale = 2 * 10 ** Math.max(0, Math.floor(Math.log10(max)) - 1)
  const top = scale * Math.ceil(max / scale)
  function move(to: string) {
    change({ ...view, end: to, day: to, pinned: false, scope: '当日', limit: 5 })
    setTip(false)
  }
  function select(date: string, fixed: boolean) {
    change({
      ...view,
      day: date,
      pinned: fixed,
      scope: '当日',
      limit: date === day && scope === '当日' ? view.limit : 5,
    })
    setTip(!fixed)
  }
  function keydown(event: ReactKeyboardEvent<HTMLButtonElement>, index: number) {
    const next: Record<string, number> = { ArrowLeft: index - 1, ArrowRight: index + 1, Home: 0, End: 6 }
    if (!Object.hasOwn(next, event.key)) return
    event.preventDefault()
    const target = next[event.key]
    if (!period[target]) return
    select(period[target].day, false)
    event.currentTarget.parentElement?.querySelectorAll('button')[target]?.focus()
  }
  const scopes: Scope[] = lease ? ['当日', '七天合计', '累计'] : ['当日', '七天合计']
  useEffect(() => {
    if (!tip && !pinned) return
    function escape(event: KeyboardEvent) {
      if (event.key !== 'Escape') return
      setTip(false)
      if (pinned) change({ ...view, pinned: false })
    }
    window.addEventListener('keydown', escape)
    return () => window.removeEventListener('keydown', escape)
  }, [tip, pinned, view, change])
  return (
    <div>
      <div className="bar controls">
        <h2>
          每日用量 <span className="mini">· Token</span>
        </h2>
        <div className="cluster">
          <button
            className="prev"
            aria-label="前七天"
            disabled={!days.length || start <= days[0].day}
            onClick={() => move(shift(end, -7))}
          >
            <Icon name="chev" />
          </button>
          <b>{range}</b>
          <button
            aria-label="后七天"
            disabled={end >= today}
            onClick={() => move(shift(end, 7) > today ? today : shift(end, 7))}
          >
            <Icon name="chev" />
          </button>
          {end !== today && <button onClick={() => move(today)}>最近七天</button>}
          {last && (last < start || last > end) && (
            <button onClick={() => move(last)}>最后有记录的一周</button>
          )}
        </div>
      </div>
      {!days.length && !report.total.total_tokens ? (
        <div className="empty">暂无用量记录，请调用模型后刷新。</div>
      ) : (
        <>
          {empty && <p className="sub">这七天暂无用量记录</p>}
          <div id="chart">
            <div className="axis mini" aria-hidden="true">
              <span>{fmt(top)}</span>
              <span>{fmt(top / 2)}</span>
              <span>0</span>
            </div>
            <div
              id="days"
              role="group"
              aria-label="每日用量，左右键换日，回车固定，Esc 解除"
              onMouseLeave={() => setTip(false)}
              onBlur={(e) => {
                if (!e.currentTarget.contains(e.relatedTarget)) setTip(false)
              }}
            >
              {period.map(({ day: date, record }, i) => (
                <button
                  key={date}
                  className="day"
                  aria-label={date + '，' + (record ? fmt(record.total_tokens) + ' Token' : '无记录')}
                  aria-controls="inspect"
                  tabIndex={date === day ? 0 : -1}
                  aria-pressed={scope === '当日' && date === day}
                  onMouseMove={() => {
                    // A newly mounted column can receive mouseenter without any pointer motion.
                    if (!pinned && (!tip || day !== date || scope !== '当日')) select(date, false)
                  }}
                  onClick={() => select(date, true)}
                  onFocus={() => setTip(true)}
                  onKeyDown={(e) => keydown(e, i)}
                >
                  <span className="column">
                    {!!record?.total_tokens && (
                      <span className="fill" style={{ height: (100 * record.total_tokens) / top + '%' }} />
                    )}
                  </span>
                  <span className="tick" data-short={date.slice(-2)}>
                    {date === today ? '今天' : date.slice(-2)}
                  </span>
                </button>
              ))}
              {tip && !pinned && scope === '当日' && (
                <Tip {...data} view={view} left={day >= period[3].day} middle={day === period[3].day} />
              )}
            </div>
          </div>
          <div className="bar tight" id="help">
            <span className="sub">
              {scope !== '当日'
                ? '选择日期柱，查看当日明细'
                : pinned
                  ? '已固定 ' + day.slice(5) + ' · 选其他日期可改选'
                  : '悬停或用方向键换日，点按固定'}
            </span>
            <button
              style={{ visibility: scope === '当日' ? 'visible' : 'hidden' }}
              className="jump"
              onClick={() => {
                setTip(false)
                change({ ...view, pinned: !pinned })
              }}
            >
              {pinned ? '解除固定' : '固定当日'}
            </button>
          </div>
          <div id="inspect">
            <div className="bar" id="scope">
              {lease ? (
                <h2>分模型用量</h2>
              ) : (
                <div className="tabs" data-audit={!byKey}>
                  {[true, false].map((k) => (
                    <button
                      key={String(k)}
                      aria-pressed={k === byKey}
                      onClick={() => change({ ...view, byKey: k, limit: 5 })}
                    >
                      {k ? 'Key 视角' : '模型视角'}
                    </button>
                  ))}
                </div>
              )}
              <div id="ranges" className="cluster tight">
                {scopes.map((s) => (
                  <button
                    key={s}
                    aria-pressed={scope === s}
                    onClick={() => change({ ...view, scope: s, pinned: s === '当日' && pinned, limit: 5 })}
                  >
                    {s}
                  </button>
                ))}
              </div>
            </div>
            <AuditTable {...data} view={view} change={change} open={open} range={range} />
          </div>
        </>
      )}
    </div>
  )
}
