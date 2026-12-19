# agent-api

本机测试网关。管理员通过 CLI 登记渠道、签发和吊销租约。Agent 用临时 Key 查询模型和调用 OpenAI 兼容聊天接口。额度为正整数，当前只记录上限，尚未扣费或熔断。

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

只向 Agent 提供 AGENT_API_KEY。签发响应只返回一次明文 Key 和到期时间 expires_at_ms，服务只存摘要。吊销时管理员需同时提供目标 Key。TTL 采用 Go 时长格式，最短 1s。重启时指定同一数据库路径，重新设置管理员令牌。请在仅当前用户可读写的目录保存数据库。

## 配置转发

在签发租约前，用以下命令代替上面的渠道登记示例。将模型名换成上游实际提供的名称，并在签发时包含该名称。

```bash
./agent-api channel add --name local --type ollama --base-url http://127.0.0.1:11434 --models beta
```

需要凭据时，通过安全方式设置仅管理员可见的环境变量，再为 `channel add` 指定 `--api-key-env UPSTREAM_KEY`（变量名）。不要将变量值写入命令行、URL 或传给 Agent。仅配置可信上游，远程地址请使用 HTTPS。上游密钥明文存储在本机 SQLite，保护好数据库及备份。服务启动时将数据库文件权限收紧到 0600，Windows 上请另行限制目录 ACL。

- `openai`（默认）、`ollama`、`llama_server` 使用 OpenAI 兼容接口，`anthropic` 使用 Messages。地址可带路径前缀和末尾的 `/v1`，不得带用户信息、查询或片段。不跟随重定向。
- 无地址的旧渠道仍可列出模型，但不会转发。可用新名称登记同一模型。多个启用渠道提供同名模型时，只考虑有地址的渠道，按渠道名 SQLite BINARY 升序选首个，失败不自动重试或改投。
- POST `/v1/chat/completions` 使用租约 Bearer。未授权或没有可用渠道返回 403。上游失败返回 502，流开始后失败发送脱敏错误事件并结束。请求、单个 SSE 事件和普通响应分别最多 32 MiB，上游等待响应头最多 1 分钟，总时限 5 分钟。
- 支持普通响应和 `stream: true`。Anthropic 转换支持文本、系统提示、多轮工具调用及结果，未指定输出上限时默认 4096 tokens。不支持图片和音频转换。

在吊销前，可用已签发的 Key 调用本机模型。

```bash
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $AGENT_API_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"beta","messages":[{"role":"user","content":"Hello"}],"stream":true}'
```

## 接口与 Web

- GET `/healthz` 公开返回运行状态。GET `/v1/models` 只接受租约 Bearer，返回启用渠道和白名单的交集，去重排序。无效、到期或已吊销返回 401。
- 管理员 Bearer 限用于 GET/POST `/admin/channels`、POST `/admin/leases` 和 POST `/admin/leases/revoke`。渠道字段为 name、models 和可选 disabled、type、base_url、api_key（仅写，需同时提供地址）。响应以 has_api_key 标记是否已配置。租约字段为 issue、models、limit、ttl。models 是字符串数组。吊销请求仅含 key。
- SQLite 启动时事务建表。channels 和 leases 保存配置与授权，usage_logs 和 settings 预留账本和全局上限。
- Node 24 下执行 `cd web && npm ci && npm run build`，从仓库根目录启动 Go，打开 http://127.0.0.1:8080/ 。可用 `--web` 指定可信构建目录。总览仅输入临时 Key。开发时在 web 目录运行 `npm run dev`，代理指向默认 Go 地址。

## 验证

根目录执行 `go vet ./...`、`go test -race ./...` 和 `bash smoke.sh`。脚本使用临时库、随机端口和合成凭据，重启进程验证回读与吊销。在 web 目录执行 `npm ci && npm run typecheck && npm test && npm run build`。
