# agent-api

本机测试网关。管理员通过 CLI 登记渠道、签发和吊销租约。Agent 用临时 Key 查询模型和调用 OpenAI 兼容聊天接口。按上游已报告的 token 用量限制 Key、渠道及全局调用。

## 快速开始

需要 Go 1.26+。以下命令在仓库根目录用 Bash 执行，示例还使用 OpenSSL 和 jq。仅运行 Go 时无需 Node。

```bash
go build -o agent-api .
export AGENT_API_ADMIN="$(openssl rand -hex 32)"
./agent-api serve --db agent-api.db --output json &
server=$!
```

等终端显示监听地址后，在同一终端执行以下命令。每个命令都支持在末尾指定 `--addr 127.0.0.1:8080` 和 `--output json`。仅支持回环 IP。成功时 stdout 输出 JSON。错误写入 stderr 并以非零码退出，HTTP 错误为含 status 和 error 的 JSON。用 `--help` 查看各命令的必填项。

```bash
./agent-api status --output json
./agent-api channel add --name local --models alpha,beta --output json
./agent-api channel list --output json
issued=$(./agent-api lease issue --issue demo-1 --models beta,gamma --limit 100 --ttl 1h --output json)
export AGENT_API_KEY="$(jq -er .key <<<"$issued")"
unset issued
env -u AGENT_API_ADMIN ./agent-api models --output json
./agent-api lease revoke --output json
./agent-api models --output json  # 预期 401，非零退出
kill "$server"
unset AGENT_API_KEY AGENT_API_ADMIN
```

只向 Agent 提供 AGENT_API_KEY。请在仅当前用户可读写的目录保存数据库。管理员令牌应使用随机值并安全保存。重启时用同一数据库和同一管理员令牌才能解密已有 Key。更换管理员令牌或升级只有摘要的旧库后，原 Key 仍可鉴权和吊销，列表会显示 `key_available: false`，无法回显。

## 管理命令

```bash
./agent-api import --name local --type ollama --base-url http://127.0.0.1:11434 --models beta --quota 50000
./agent-api channel probe --name local
./agent-api channel disable --name local
./agent-api channel enable --name local
./agent-api quota --global 100000
./agent-api create --name demo --purpose review --quota 5000 --ttl 24h
./agent-api list
./agent-api delete --name demo
./agent-api list --all
```

- 无参数 `create` 从 stdin 依次询问名称、用途、额度和有效时长，提示写 stderr。有效时长用 Go 时长格式，整秒，默认 24h，范围 1s 到 720h。省略 `--models` 时快照当前启用渠道模型的并集，无模型时拒绝。返回 `api_url`（含 /v1）、`key`、`id`、Unix 秒 `issued_at` 与 `expires_at`。
- `list` 仅列有效且 Key 额度未耗尽的租约，含可恢复的明文 Key，请勿记录输出。`--all` 包含失效记录并隐藏失效 Key。`delete` 默认使用 AGENT_API_KEY，也可按 `--id` 或 `--name` 吊销，同名冲突返回 409，改用 ID。吊销清除密文，保留审计。
- `import` 要求地址，凭据使用 `--api-key-env`。拒绝监听地址、自签 Key 及管理员令牌。测活发送 GET /v1/models，仅检查 HTTP 2xx，不调用推理。渠道与全局额度省略时不限，设为 0 时禁止调用。

## 配置转发

在签发租约前，用以下命令代替上面的渠道登记示例。将模型名换成上游实际提供的名称，并在签发时包含该名称。

```bash
./agent-api channel add --name local --type ollama --base-url http://127.0.0.1:11434 --models beta
```

需要凭据时，通过安全方式设置仅管理员可见的环境变量，再为 `channel add` 指定 `--api-key-env UPSTREAM_KEY`（变量名）。不要将变量值写入命令行、URL 或传给 Agent。仅配置可信上游，远程地址请使用 HTTPS。上游密钥明文存储在本机 SQLite，保护好数据库及备份。服务启动时将数据库文件权限收紧到 0600，Windows 上请另行限制目录 ACL。

- `openai`（默认）、`ollama`、`llama_server` 使用 OpenAI 兼容接口，`anthropic` 使用 Messages。地址可带路径前缀和末尾的 `/v1`，不得带用户信息、查询或片段。不跟随重定向。
- 无地址的旧渠道仍可列出模型，但不会转发。可用新名称登记同一模型。多个启用渠道提供同名模型时，只考虑有地址的渠道，按渠道名 SQLite BINARY 升序选首个，失败不自动重试或改投。
- POST `/v1/chat/completions` 使用租约 Bearer。凭据无效、已过期、已吊销或不是租约凭据时返回 401。租约有效但模型未授权或没有可用渠道时返回 403。上游 4xx/5xx 保留状态码，仅返回标准错误文本，网关连接、重定向或协议故障返回 502，流开始后失败发送脱敏错误事件并结束。请求、单个 SSE 事件和普通响应分别最多 32 MiB，上游等待响应头最多 1 分钟，总时限 5 分钟。
- 支持普通响应和 `stream: true`。Anthropic 转换支持文本、系统提示、多轮工具调用及结果，未指定输出上限时默认 4096 tokens。不支持图片和音频转换。

在吊销前，可用已签发的 Key 调用本机模型。

```bash
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $AGENT_API_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"beta","messages":[{"role":"user","content":"Hello"}],"stream":true}'
```

## 接口与 Web

管理授权后打开「Token 审计」，可按 UTC 日查看今日与七天用量。悬停、轻触或用方向键选择日期，点击或按回车固定，Esc 解除。切换 Key 和模型视角可核对同一范围的归因，通过「前七天」继续追溯。点击贡献行名称或有效、历史列表中的「用量详情」查看单 Key 累计及逐日模型明细。只有总量时四项显示「—」。外部调用或撤销后点击刷新。

- GET `/healthz` 公开返回运行状态。GET `/v1/models` 只接受租约 Bearer，返回启用渠道和白名单的交集，去重排序。成功响应头 `X-Lease-Expires-At-Ms` 提供当前租约到期时间（Unix 毫秒），供独立模型查询页到期清空。无效、到期或已吊销返回 401。
- 以下管理接口仅接受管理员 Bearer。GET/POST `/admin/channels` 支持 name、models 和可选 disabled、type、base_url、quota、api_key（仅写）。GET/POST `/admin/settings` 读取或设置 global_limit，null 表示不限，0 禁止调用。
- POST `/admin/channels/update` 按 name 和 revision 更新，未传字段保留，quota 传 null 取消上限。api_key 留空保留，传 null 清除，传非空值替换。已有凭据时修改地址必须重新提供或显式清除凭据，否则返回 400 api_key_required。导入和更新遇到自身地址或自身 Key 时分别返回 400 `{"error":"self_url"}` 或 `{"error":"self_key"}`。
- POST `/admin/channels/delete` 接收 name 和 revision，清空渠道凭据并停止接收新请求，保留在途结算和审计。同名重新导入沿用累计用量。
- 渠道列表与保存回执中的 `revision` 是该名称下的配置版本。更新或同名重导会递增，单独启停不变。管理台刷新后只保留同版本的测活结果。
- Web 对 `/admin/channels/{update|delete|enable|disable|probe}` 发起 POST 时同时提交名称和正整数版本，例如 `{"name":"demo","revision":2}`。编辑、删除使用打开弹窗时的版本，启停、测活使用点击行的版本。update 和 delete 必须传版本。旧 CLI 的 enable、disable 和 probe 可以省略版本，此时操作该名称的当前渠道。
- 显式无效版本（包括 null 和 0）返回 400，已移除返回 404，版本不符返回 409 `{"error":"channel_changed"}`，不写入也不发起测活。导入重名仍返回普通 409。遇到渠道变更时管理台清除旧输入并回读，请重新打开确认，操作不会自动重放。
- POST `/admin/leases` 接收 name、purpose、quota 及可选 models、ttl，兼容 issue、models、limit、ttl。GET `/admin/leases?all=true` 查历史。POST `/admin/leases/revoke` 接收 key、id、name 之一。
- Anthropic 转换后的聊天回包中，`usage.total_tokens` 只计输入与输出。额度账本和 Web 审计还计入上游单独报告的缓存读取（`cache_read_tokens`）和写入（`cache_write_tokens`）。例如输入 10、输出 5、缓存读 3、写 2 时，回包为 15，额度扣减与审计总量为 20。
- GET `/admin/audit` 返回 UTC 日期 `today`、今日用量 `today_usage`、累计用量 `total`、累计分模型 `models` 和按请求准入日期升序的 `days`。无记录的日期省略。每日按 `keys`（key_id、name）和 `models` 分组。各层保留输入、输出、缓存读写四项，以账本 `total_tokens` 为准。
- GET `/admin/audit?key_id=ID` 使用列表 ID 区分同名 Key，返回单 Key 统计和不含密钥的 `lease`，省略每日 keys。无用量时 days、models 为空数组，未知 ID 返回 404。生效 `issued_at`、计划到期 `expires_at` 和首次撤销 `revoked_at` 均为 Unix 秒。v5 新增 `leases.revoked_at`，重复撤销不改写。旧版已撤销记录该值为 null，表示撤销时间未知。
- GET `/admin/usage?group=day` 按 UTC 日统计，group 可换为 key、model 或 logs（逐次记录），附加 `&key_id=ID` 过滤。各组含 calls、input_tokens、output_tokens、cache_read_tokens、cache_write_tokens 和 total_tokens。OpenAI prompt 中已包含的缓存读取只计一次。仅有总量时保留总量，不推算拆分。

## 额度与恢复

启动时事务升级 SQLite 至 v5，升级前停服并备份，降级须恢复备份。用量为数据库内累计值。准入时原子检查授权和额度，任一受限范围有在途请求或累计已达上限即返回 429，不发往上游、不新增账本行。上游返回 429 则记录 upstream_429，扣减 0。单次调用的实际用量要到上游响应后才知道，最后一笔可能越过剩余额度，后续请求会被拦截。

流式按累计快照结算。请使用支持 usage 的上游，OpenAI 流式请显式传 `"stream_options":{"include_usage":true}`。收到完整用量后断开仍按实结算。上游明确拒绝的请求释放预留。

上游接受请求后，如果未报告有效用量（no_usage）、仅收到部分计数（partial_usage）、响应中断（interrupted）或客户端断开且没有计数（disconnected 且 units 为 0），网关保留已有计数并继续占用该 Key 和已设限的渠道、全局额度。后续命中任一范围返回 429，重启后仍生效。该 Key 在 `list --all` 显示 unresolved，默认列表隐藏。崩溃或结算失败留下的 pending 也会阻止准入。

恢复时通过 `GET /admin/usage?group=logs` 核对行 ID 和状态，确认请求已结束，停掉所有共用该库的服务并备份。根据上游记录核实完整用量，在 SQLite 事务中按 ID 和原状态匹配 usage_logs 行，覆盖四项计数、units（合计）和 status（改为 reconciled），确认仅一行变更再提交。不要累加部分计数、删除记录或在用量未核实时释放预留。重启后按修正后的余额准入。

## 验证

根目录执行 `go vet ./...`、`go test -race ./...` 和 `bash smoke.sh`。脚本使用临时库、随机端口和合成凭据，重启进程验证回读与吊销。在 web 目录执行 `npm ci && npm run typecheck && npm test && npm run build`。
