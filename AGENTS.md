# 贡献约定

- 仓库文档白名单仅含根目录 README.md 与 AGENTS.md。过程记录、截图、验收证据留在工单。
- 公开仓库严禁提交真实凭据、个人数据、数据库、日志和构建产物。测试只用本地合成数据。管理员令牌不得传给 Agent 或注入前端，禁止记录 Authorization、请求体和签发响应。
- 根目录用 `go run . serve` 起服，先设置随机 AGENT_API_ADMIN。默认仅监听回环地址。Web 在 web 目录执行 `npm ci && npm run dev`。
- 开发时运行受影响的定向测试。交付前执行 `go vet ./...`、`go test -race ./...`、`bash smoke.sh`，在 web 目录执行 `npm run typecheck && npm test && npm run build`。
