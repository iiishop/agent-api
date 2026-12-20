import { useEffect, useLayoutEffect, useRef, useState, type FormEvent, type MouseEventHandler, type ReactNode } from 'react'
import { Icon } from './Icon'
import type { Action, Channel } from './admin'

export const providers = {
  openai: 'OpenAI 兼容',
  anthropic: 'Anthropic',
  ollama: 'Ollama',
  llama_server: 'llama-server',
}

export function Panel({
  title,
  children,
  close,
  busy,
  sheet = true,
  onClickCapture,
}: {
  sheet?: boolean
  onClickCapture?: MouseEventHandler
  title: string
  children: ReactNode
  close: () => void
  busy: boolean
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  useLayoutEffect(() => {
    const node = dialog.current!
    node.showModal()
    return () => node.close()
  }, [])
  useEffect(() => {
    dialog.current?.querySelector('h2')?.focus()
  }, [title])
  return (
    <dialog
      className={sheet ? 'sheet' : ''}
      ref={dialog}
      onClickCapture={onClickCapture}
      aria-labelledby="panel-title"
      onCancel={(event) => {
        event.preventDefault()
        if (!busy) close()
      }}
    >
      <div className="bar">
        <h2 tabIndex={-1} id="panel-title">
          {title}
        </h2>
        <button className="link" type="button" aria-label="关闭" disabled={busy} onClick={close}>
          <Icon name="close" />
        </button>
      </div>
      <div className="enter" key={title}>
        {children}
      </div>
    </dialog>
  )
}

export type Edit =
  | { kind: 'leases' }
  | { kind: 'settings'; limit: number | null }
  | { kind: 'channels'; channel?: Channel }

export function editTitle(edit: Edit) {
  if (edit.kind === 'leases') return '创建 Key'
  if (edit.kind === 'settings') return '全局上限'
  return edit.channel ? '编辑渠道' : '导入渠道'
}

function Limit({ label, value, required }: { label: string; value?: number | null; required?: boolean }) {
  const [limited, setLimited] = useState(value != null || !!required)
  return (
    <div>
      {!required && (
        <label>
          {label} · token
          <select
            name="scope"
            value={limited ? 'cap' : 'none'}
            onChange={(event) => setLimited(event.target.value === 'cap')}
          >
            <option value="none">不限</option>
            <option value="cap">设置上限</option>
          </select>
        </label>
      )}
      {limited && (
        <label>
          {required ? '额度上限 · token' : '累计上限'}
          <input
            name="quota"
            type="number"
            inputMode="numeric"
            min={required ? 1 : 0}
            max={Number.MAX_SAFE_INTEGER}
            defaultValue={value ?? ''}
            required
          />
          <small>{required ? '请输入正整数' : '0 会禁止此范围内的推理调用。'}</small>
        </label>
      )}
      {!required && <small>修改上限不重置历史用量。达到上限后将禁止新调用。</small>}
    </div>
  )
}

function durationSeconds(value: string) {
  if (!/^(?:[0-9]+[hms])+$/.test(value)) return 0
  let seconds = 0
  for (const [, n, unit] of value.matchAll(/([0-9]+)([hms])/g)) {
    seconds += Number(n) * (unit === 'h' ? 3600 : unit === 'm' ? 60 : 1)
  }
  return seconds
}

export function Editor({
  edit,
  busy,
  error,
  save,
  close,
  blocked,
}: {
  edit: Edit
  busy: boolean
  error: string
  save: (path: Action, body: object) => void
  close: () => void
  blocked: boolean
}) {
  const [invalid, setInvalid] = useState('')
  const [clearKey, setClearKey] = useState(false)
  const formRef = useRef<HTMLFormElement>(null)
  const problem = invalid || error
  const problemField = /额度/.test(problem)
    ? 'quota'
    : /地址|Base URL/.test(problem) && !/重填|重新填写/.test(problem)
      ? 'base_url'
      : /上游 Key|凭据/.test(problem)
        ? 'api_key'
        : /时长/.test(problem)
          ? 'ttl'
          : /模型/.test(problem)
            ? 'models'
            : 'name'
  useEffect(() => {
    if (!problem) return
    const field = formRef.current?.elements.namedItem(problemField)
    if (!(field instanceof HTMLElement)) return
    field.setAttribute('aria-invalid', 'true')
    field.setAttribute('aria-describedby', 'form-error')
    field.focus()
    return () => {
      field.removeAttribute('aria-invalid')
      field.removeAttribute('aria-describedby')
    }
  }, [problem, problemField])
  const channel = edit.kind === 'channels' ? edit.channel : undefined
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || blocked) return
    const form = new FormData(event.currentTarget)
    const secret = event.currentTarget.elements.namedItem('api_key')
    if (secret instanceof HTMLInputElement) secret.value = ''
    const field = (name: string) => String(form.get(name) ?? '').trim()
    if ((edit.kind === 'leases' || field('scope') === 'cap') && !field('quota'))
      return setInvalid('请填写额度上限。')
    const quota = field('quota') ? Number(field('quota')) : null
    if (quota !== null && (!Number.isSafeInteger(quota) || quota < (edit.kind === 'leases' ? 1 : 0)))
      return setInvalid('请输入范围内的整数额度。')
    setInvalid('')
    if (edit.kind === 'settings') return save('settings', { global_limit: quota })
    const name = field('name')
    const models = [
      ...new Set(
        field('models')
          .split(/[,，\n]/)
          .map((id) => id.trim())
          .filter(Boolean),
      ),
    ]
    const overLimit = (value: string) => new TextEncoder().encode(value).length > 256
    if ([name, field('purpose'), ...models].some(overLimit))
      return setInvalid('名称、用途和单个模型名最长为 256 字节。')
    if (!name || (field('models') && !models.length)) return setInvalid('请检查名称和模型列表。')
    if (edit.kind === 'leases') {
      const seconds = durationSeconds(field('ttl'))
      if (seconds < 1 || seconds > 2592000) return setInvalid('有效时长请输入 1s 到 720h，例如 1h30m。')
      const ttl = seconds + 's'
      const purpose = field('purpose')
      if (!purpose) return setInvalid('请填写用途。')
      return save('leases', { name, purpose, ttl, quota, ...(models.length && { models }) })
    }
    const base_url = field('base_url')
    if (!models.length || !/^https?:\/\//i.test(base_url))
      return setInvalid('请填写 HTTP(S) 地址和至少一个模型。')
    const api_key = field('api_key')
    if (channel?.has_api_key && !clearKey && !api_key && base_url.replace(/\/+$/, '') !== channel.base_url) {
      return setInvalid('修改地址须重新填写上游 Key，或勾选清除已保存的上游 Key。')
    }
    save(channel ? 'channels/update' : 'channels', {
      name: channel?.name ?? name,
      ...(channel && { revision: channel.revision }),
      models,
      base_url,
      type: field('type'),
      quota,
      api_key: clearKey ? null : api_key || undefined,
    })
  }
  return (
    <form ref={formRef} autoComplete="off" onSubmit={submit}>
      <fieldset disabled={busy}>
        {edit.kind !== 'settings' && (
          <label>
            名称
            <input name="name" required readOnly={!!channel} defaultValue={channel?.name} maxLength={256} />
          </label>
        )}
        {edit.kind === 'leases' && (
          <>
            <label>
              用途
              <input name="purpose" required maxLength={256} />
            </label>
            <Limit label="额度上限" required />
            <label>
              有效时长
              <input name="ttl" required defaultValue="24h" />
              <small>最短 1s，最长 720h（30 天），精确到秒。支持 1h30m。</small>
            </label>
          </>
        )}
        {edit.kind === 'channels' && (
          <>
            <label>
              类型
              <select name="type" defaultValue={channel?.type}>
                {Object.entries(providers).map(([type, name]) => (
                  <option value={type} key={type}>
                    {name}
                  </option>
                ))}
              </select>
            </label>
            <label>
              Base URL
              <input
                name="base_url"
                type="url"
                required
                defaultValue={channel?.base_url}
                placeholder="https://api.example.com/v1"
              />
              <small>仅填写可信地址，远程建议 HTTPS。不要包含凭据、查询或片段。</small>
            </label>
            <label>
              上游 Key
              <input
                type="password"
                spellCheck={false}
                name="api_key"
                disabled={clearKey}
                key={String(clearKey)}
                autoComplete="new-password"
                placeholder={channel?.has_api_key ? '已配置，留空保留' : '可选'}
              />
              <small>
                {channel?.has_api_key ? '修改地址须重填或清除凭据。' : '仅写入，保存后无法查看。'}
              </small>
            </label>
          </>
        )}
        {edit.kind !== 'settings' && (
          <label>
            {edit.kind === 'leases' ? '模型范围（可选）' : '模型列表'}
            <textarea
              name="models"
              rows={2}
              defaultValue={channel?.models.join('\n')}
              required={edit.kind === 'channels'}
              placeholder="用逗号或换行分隔"
            />
            {edit.kind === 'leases' && <small>留空使用签发时已启用渠道的全部模型。</small>}
          </label>
        )}
        {channel?.has_api_key && (
          <label className="check">
            <input
              type="checkbox"
              checked={clearKey}
              onChange={(event) => setClearKey(event.target.checked)}
            />
            清除已保存的上游 Key
          </label>
        )}
        {edit.kind === 'channels' && !channel && <small>同名渠道重新导入后沿用历史累计用量。</small>}
        {edit.kind === 'channels' && <Limit label="渠道上限" value={channel?.quota} />}
        {edit.kind === 'settings' && <Limit label="全局上限" value={edit.limit} />}
      </fieldset>
      {(invalid || error) && (
        <p id="form-error" role="alert">
          {invalid || error}
          {edit.kind === 'channels' && ' 如需写入凭据，请重新填写。'}
        </p>
      )}
      <div className="foot">
        <button type="button" disabled={busy} onClick={close}>
          取消
        </button>
        <button className="primary" disabled={busy || blocked}>
          {busy
            ? '提交中…'
            : edit.kind === 'channels' && !channel
              ? '导入并启用'
              : edit.kind === 'settings' || channel
                ? '保存'
                : editTitle(edit)}
        </button>
      </div>
    </form>
  )
}
