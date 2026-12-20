import { useEffect, useRef, useState } from 'react'
import { Icon, Refresh } from './Icon'
import { type Action, describeError } from './admin'
import { useAdmin } from './useAdmin'
import { type Edit, Editor, editTitle, Panel } from './Forms'
import { Copy, LeaseList, timestamp } from './Leases'
import { ChannelList, quota, type ProbeResult } from './Channels'

type Modal =
  | Edit
  | { kind: 'created'; id: string }
  | { kind: 'revoke'; id: string }
  | { kind: 'delete'; name: string }

export function Console({
  token,
  invalidate,
  channels,
  checkHealth,
  showChannels,
}: {
  showChannels: () => void
  token: string
  invalidate: () => void
  channels: boolean
  checkHealth: () => void
}) {
  const [audit, setAudit] = useState(false)
  const { data, loading, failed, writing, channelAction, refresh, mutate } = useAdmin(
    token,
    invalidate,
    channels || audit,
  )
  const [modal, setModal] = useState<Modal>()
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')
  const [probes, setProbes] = useState(new Map<string, ProbeResult>())
  function recordProbe(name: string, result?: ProbeResult) {
    setProbes((previous) => {
      const next = new Map(previous)
      if (result) next.set(name, result)
      else next.delete(name)
      return next
    })
  }
  const [channelRevision, setChannelRevision] = useState<Record<string, number>>({})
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
  const disabled = failed || writing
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
          if ((path === 'channels/update' || path === 'channels/delete') && 'name' in body) {
            recordProbe(String(body.name))
            const name = String(body.name)
            setChannelRevision((previous) => ({ ...previous, [name]: (previous[name] ?? 0) + 1 }))
          }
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
  const close = () => open()
  function renderModal() {
    if (!modal || !data) return
    const props = { close, busy: writing }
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
      const channel =
        modal.kind === 'delete' ? data.channels.find((row) => row.name === modal.name) : undefined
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
                  ? run('channels/delete', { name: channel.name })
                  : run('leases/revoke', { id: lease?.id })
              }
            >
              {writing ? '提交中…' : channel ? '确认删除' : '确认撤销'}
            </button>
          </div>
        </Panel>
      )
    }
    const conflict =
      modal.kind === 'settings'
        ? data.limit !== modal.limit
        : modal.kind === 'channels' &&
          modal.channel &&
          JSON.stringify(modal.channel) !==
            JSON.stringify(data.channels.find((row) => row.name === modal.channel?.name))
    return (
      <Panel title={editTitle(modal)} {...props}>
        {stale}
        <Editor
          edit={modal}
          error={conflict ? '配置已更改，请关闭后重新打开。' : error}
          save={run}
          blocked={failed || !!conflict}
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
      {!modal && stale}
      {!modal && error && <p role="alert">{error}</p>}
      {message && (
        <p className="notice" role="status">
          {message}
        </p>
      )}
      {!data ? (
        loading && <p role="status">正在读取…</p>
      ) : channels ? (
        <div className="enter" key="channels">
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
            revisions={channelRevision}
            disabled={failed}
            mutate={mutate}
            edit={(channel) => open({ kind: 'channels', channel })}
            remove={(name) => open({ kind: 'delete', name })}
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
          <LeaseList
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
