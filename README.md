# agent-api

本机测试网关。管理员通过 CLI 登记渠道、签发和吊销租约。Agent 用临时 Key 查询有权使用的模型。当前只登记模型元数据，不接收上游凭据，不调用模型。额度为正整数，当前只记录上限，尚未扣费或熔断。

## 快速开始

需要 Go 1.26+。以下命令在仓库根目录用 Bash 执行，示例还使用 OpenSSL 和 jq。仅运行 Go 时无需 Node。

```bash
go build -o agent-api .
export AGENT_API_ADMIN="$(openssl rand -hex 32)"
./agent-api serve --db agent-api.db --output json &
server=$!
```

等终端显示监听地址后，在同一终端执行以下命令。每个命令都支持在末尾指定 `--addr 127.0.0.1:8080` 和 `--output json`。仅支持回环 IP。成功输出为 JSON，HTTP 错误返回 JSON 和非零退出码，命令参数或启动错误写入 stderr。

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

## 接口与 Web

- GET `/healthz` 公开返回运行状态。GET `/v1/models` 只接受租约 Bearer，返回启用渠道和白名单的交集，去重排序。无效、到期或已吊销返回 401。
- 管理员 Bearer 限用于 GET/POST `/admin/channels`、POST `/admin/leases` 和 POST `/admin/leases/revoke`。渠道字段为 name、models 和可选 disabled。租约字段为 issue、models、limit、ttl。models 是字符串数组。吊销请求仅含 key。
- SQLite 启动时事务建表。channels 和 leases 保存配置与授权，usage_logs 和 settings 预留账本和全局上限。
- Node 24 下执行 `cd web && npm ci && npm run build`，从仓库根目录启动 Go，打开 http://127.0.0.1:8080/ 。可用 `--web` 指定可信构建目录。总览仅输入临时 Key。开发时在 web 目录运行 `npm run dev`，代理指向默认 Go 地址。

## 验证

根目录执行 `go vet ./...`、`go test -race ./...` 和 `bash smoke.sh`。脚本使用临时库、随机端口和合成凭据，重启进程验证回读与吊销。在 web 目录执行 `npm ci && npm run typecheck && npm test && npm run build`。
