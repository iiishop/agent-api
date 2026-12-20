import { focusEntry, type Entry, type Source } from './useDetail'
import { useEffect, useLayoutEffect, useRef, useState, type MouseEvent } from 'react'
import { Icon, Refresh } from './Icon'
import { type Action, type Channel, channelTarget, describeError } from './admin'
import { useAdmin } from './useAdmin'
import { type Edit, Editor, editTitle, Panel } from './Forms'
import { Copy, LeaseList, timestamp } from './Leases'
import { ChannelReview } from './ChannelReview'
import { ChannelList, quota } from './Channels'

type Modal =
  | Edit
  | { kind: 'created'; id: string }
  | { kind: 'revoke'; id: string }
  | { kind: 'delete'; channel: Channel }

export function Console({
  token,
  invalidate,
  channels,
  checkHealth,
  showChannels,
  openDetail,
  restore,
}: {
  openDetail: (id: string, source: Source) => void
  restore?: Entry
  showChannels: () => void
  token: string
  invalidate: () => void
  channels: boolean
  checkHealth: () => void
}) {
  const origin = restore && 'history' in restore.source ? restore.source : undefined
  const [audit, setAudit] = useState(origin?.history ?? false)
  const [expanded, setExpanded] = useState(origin?.expanded ?? new Set<string>())
  const [moved, setMoved] = useState(false)
  const returning = useRef(restore)
  function toggle(id: string) {
    setExpanded((old) => {
      const next = new Set(old)
      if (!next.delete(id)) next.add(id)
      return next
    })
  }
  const { data, loading, failed, writing, review, acknowledge, channelAction, refresh, mutate } = useAdmin(
    token,
    invalidate,
    channels || audit,
  )
  useLayoutEffect(() => {
    const entry = returning.current
    if (!entry || !data || channels) return
    returning.current = undefined
    const found = focusEntry(entry, document.querySelector<HTMLElement>('.title .tabs [aria-pressed=true]'))
    setMoved(!found && !audit && data.leases.some((l) => l.id === entry.id && l.status !== 'active'))
  }, [data, audit, channels])
  const [modal, setModal] = useState<Modal>()
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')
  const [probes, setProbes] = useState(new Map<string, string>())
  function recordProbe(target: string, message: string) {
    setProbes((previous) => new Map(previous).set(target, message))
  }
  useEffect(() => {
    const targets = new Set(data?.channels.map(channelTarget))
    setProbes((previous) => {
      const next = new Map([...previous].filter(([target]) => targets.has(target)))
      return next.size === previous.size ? previous : next
    })
  }, [data?.channels])
  const [sync, setSync] = useState('')
  const syncId = useRef(0)
  useEffect(() => {
    if (!sync || sync === '刷新中') return
    const timer = setTimeout(() => setSync(''), 1500)
    return () => clearTimeout(timer)
  }, [sync])
  useEffect(() => {
    syncId.current++
    setSync('')
    setMessage('')
    setError('')
  }, [channels, audit])
  const disabled = failed || writing || !!review
  // Retain only the last pointer location, never the DOM node or event.
  // The next click can land on a newly mounted dialog control.
  const pointer = useRef<{ x: number; y: number; time: number } | null>(null)
  function capturePointer(event: MouseEvent) {
    if (!event.detail) return
    const last = pointer.current
    const { clientX: x, clientY: y, timeStamp: time } = event
    pointer.current = { x, y, time }
    if (review && last && time - last.time < 500 && Math.hypot(x - last.x, y - last.y) < 32) {
      event.preventDefault()
      event.stopPropagation()
    }
  }
  const returnTo = useRef<string | null>(null)
  useLayoutEffect(() => {
    if (review || modal || !returnTo.current) return
    const row = Array.from(document.querySelectorAll<HTMLElement>('.channels article')).find(
      (node) => node.getAttribute('aria-label') === returnTo.current,
    )
    const destination = row ?? document.querySelector('h1')
    destination?.focus()
    returnTo.current = null
  }, [review, modal])
  function open(next?: Modal) {
    setError('')
    setMessage('')
    setModal(next)
  }
  useEffect(() => {
    if (!message) return
    const timer = setTimeout(() => setMessage(''), 3500)
    return () => clearTimeout(timer)
  }, [message])

  function run(path: Action, body: object) {
    setError('')
    setMessage('')
    void mutate(
      path,
      body,
      (created) => {
        if (created) {
          setAudit(false)
          open({ kind: 'created', id: created.id })
        } else {
          open()
          if (path === 'leases/revoke' || path === 'channels/delete')
            requestAnimationFrame(() => document.querySelector('h1')?.focus())
          setMessage(
            {
              'channels/disable': '渠道已禁用',
              'channels/enable': '渠道已启用',
              'channels/delete': '渠道已删除，已保留历史用量',
              'leases/revoke': 'Key 已撤销',
              channels: '渠道已导入，同名渠道沿用历史累计用量',
              'channels/update': '渠道已更新',
              settings: '全局上限已保存',
              leases: 'Key 已创建',
              'channels/probe': '',
            }[path],
          )
        }
      },
      (reason) => {
        setError(describeError(reason, path))
      },
    )
  }

  function reload() {
    setMessage('')
    checkHealth()
    const ticket = ++syncId.current
    setSync('刷新中')
    void refresh().then((result) => {
      if (syncId.current === ticket) setSync(result ? '已刷新' : '失败')
    })
  }
  const lease =
    modal && 'id' in modal
      ? data?.leases.find((row) => row.id === modal.id && row.status === 'active')
      : undefined
  const stale = failed && (
    <div className="notice bad" role="alert">
      {data ? '刷新失败，当前为上次同步的数据，已暂停操作。' : '无法读取管理数据，请检查网关连接。'}
      <button onClick={reload}>重试</button>
    </div>
  )
  function close() {
    if (modal && 'channel' in modal && modal.channel) returnTo.current = modal.channel.name
    open()
  }
  function renderModal() {
    if (review) {
      return (
        <ChannelReview
          key={channelTarget(review)}
          conflict={review}
          capturePointer={capturePointer}
          current={data?.channels.find((row) => row.name === review.name)}
          loading={loading}
          failed={failed}
          retry={reload}
          close={() => {
            returnTo.current = review.name
            acknowledge()
          }}
        />
      )
    }
    if (!modal || !data) return
    const props = { close, busy: writing }
    const target = 'channel' in modal ? modal.channel : undefined
    if (target && !data.channels.some((row) => channelTarget(row) === channelTarget(target))) {
      return (
        <Panel title="渠道已变更" sheet={false} {...props}>
          {stale}
          <p role="alert">{target.name} 的配置已更改或移除，请重新打开确认。</p>
          <div className="foot">
            <button onClick={close}>返回列表</button>
          </div>
        </Panel>
      )
    }
    if (modal.kind === 'created') {
      return (
        <Panel title="Key 已创建" {...props}>
          {stale}
          {!lease || failed ? (
            <p>当前 Key 不可用，请核对列表。</p>
          ) : (
            <>
              <p>
                {lease.name} · {lease.id}
                <br />
                到期于 {timestamp(lease.expires_at)} UTC
              </p>
              <div className="result">
                API URL<code>{lease.api_url}</code>
                <Copy row={lease} disabled={disabled} verify={refresh} field="api_url" />
              </div>
              <div className="result">
                临时 Key<code>{lease.key}</code>
                <Copy row={lease} disabled={disabled} verify={refresh} field="key" />
              </div>
            </>
          )}
          <div className="foot">
            <button className="primary" onClick={close}>
              完成
            </button>
          </div>
        </Panel>
      )
    }
    if (modal.kind === 'revoke' || modal.kind === 'delete') {
      const channel = modal.kind === 'delete' ? modal.channel : undefined
      return (
        <Panel sheet={false} title={modal.kind === 'delete' ? '删除渠道' : '撤销 Key'} {...props}>
          {stale}
          <h3>{channel?.name ?? lease?.name}</h3>
          {channel ? (
            <p>
              {channel.base_url} · {channel.models.join('、')}
              <br />
              立即停止路由并清除凭据，保留审计记录。同名重导沿用历史累计用量。
            </p>
          ) : lease ? (
            <p>
              {lease.purpose} · {lease.id}
              <br />
              立即失效，历史记录将保留。此操作无法撤销。
            </p>
          ) : (
            <p>记录已失效或移除。</p>
          )}
          {error && <p role="alert">{error}</p>}
          <div className="foot">
            <button onClick={close} disabled={writing}>
              取消
            </button>
            <button
              className="destruct"
              disabled={disabled || (!lease && !channel)}
              onClick={() =>
                channel
                  ? run('channels/delete', { name: channel.name, revision: channel.revision })
                  : run('leases/revoke', { id: lease?.id })
              }
            >
              {writing ? '提交中…' : channel ? '确认删除' : '确认撤销'}
            </button>
          </div>
        </Panel>
      )
    }
    const conflict = modal.kind === 'settings' && data.limit !== modal.limit
    return (
      <Panel title={editTitle(modal)} {...props}>
        {stale}
        <Editor
          edit={modal}
          error={conflict ? '配置已更改，请关闭后重新打开。' : error}
          save={run}
          blocked={failed || conflict}
          {...props}
        />
      </Panel>
    )
  }

  const active = data?.leases.filter((row) => row.status === 'active') ?? []
  const history = data?.leases.filter((row) => row.status !== 'active') ?? []
  return (
    <>
      <div className="title bar">
        {!channels && data && (
          <div className="tabs" data-audit={audit}>
            <button aria-pressed={!audit} onClick={() => setAudit(false)}>
              有效 <small>{active.length}</small>
            </button>
            <button aria-pressed={audit} onClick={() => setAudit(true)}>
              历史 <small>{history.length}</small>
            </button>
          </div>
        )}
        <div className="flex">
          <Refresh onClick={reload} busy={sync === '刷新中'} result={sync} />
          {data && (channels || !audit) && (
            <button
              className="primary"
              disabled={disabled}
              onClick={() => open({ kind: channels ? 'channels' : 'leases' })}
            >
              <Icon name="plus" />
              {channels ? '导入渠道' : '创建 Key'}
            </button>
          )}
        </div>
      </div>
      {!modal && !review && stale}
      {!modal && error && <p role="alert">{error}</p>}
      {message && (
        <p className="notice" role="status">
          {message}
        </p>
      )}
      {!data ? (
        loading && <p role="status">正在读取…</p>
      ) : channels ? (
        <div className="enter" key="channels" onClickCapture={capturePointer}>
          <div className="panel setting bar">
            <div>
              <b>全局上限</b>　
              <span className={data.limit === 0 ? 'bad' : ''}>
                {data.limit === undefined ? '读取失败' : quota(data.limit)}
              </span>
              <p className="sub">所有渠道累计使用，设为 0 将禁止推理调用。</p>
            </div>
            {data.limit === undefined ? (
              <button onClick={reload}>重试</button>
            ) : (
              <button
                disabled={disabled}
                onClick={() => data.limit !== undefined && open({ kind: 'settings', limit: data.limit })}
              >
                调整上限
              </button>
            )}
          </div>
          <ChannelList
            rows={data.channels}
            channelAction={channelAction}
            probes={probes}
            recordProbe={recordProbe}
            disabled={failed || !!review}
            writing={writing}
            mutate={mutate}
            edit={(channel) => open({ kind: 'channels', channel })}
            remove={(channel) => open({ kind: 'delete', channel })}
          />
        </div>
      ) : (
        <div className="enter" key={audit ? 'history' : 'active'}>
          {audit && (
            <div className="tools">
              <b>历史记录 · 只读审计</b>
            </div>
          )}
          {audit && history.some((row) => row.status === 'unresolved') && (
            <div className="notice warn">
              待对账的用量尚未确认，相关额度仍被占用。请按 README「额度与恢复」核对后刷新。
            </div>
          )}
          {!audit && !data.channels.some((row) => !row.disabled && row.models.length > 0) && (
            <div className="notice warn">
              当前没有启用的渠道模型。<button onClick={showChannels}>前往上游渠道</button>
            </div>
          )}
          {moved && !audit && restore && (
            <div className="notice" role="status">
              该 Key 已移至历史
              <button
                onClick={() => {
                  returning.current = { ...restore, scroll: 0 }
                  setAudit(true)
                }}
              >
                查看历史
              </button>
            </div>
          )}
          <LeaseList
            expanded={expanded}
            toggle={toggle}
            inspect={(id) => openDetail(id, { history: audit, expanded })}
            rows={audit ? history : active}
            audit={audit}
            disabled={disabled}
            verify={refresh}
            remove={(id) => open({ kind: 'revoke', id })}
          />
        </div>
      )}
      {renderModal()}
    </>
  )
}
