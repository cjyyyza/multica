# Multica 底层原语与上层工作伙伴解耦改造报告

> 日期：2026-11-23  
> 分支：`main`（本地工作区，未提交）  
> 配套决策记录：[`.agents/notes/implemented/2026-11-23-workspace-service-token-intake.md`](../.agents/notes/implemented/2026-11-23-workspace-service-token-intake.md)

## 概览

本次重构及后续生产级加固彻底移除了此前耦合在 Multica 核心中的 POPO 工作伙伴表、聊天/群路由、通知文案渲染、8 个 `/workpartner/*` 平行接口、投递账本改造及 CLI 宿主运行时，改由 **Multica 提供平台无关的底层原语，上层工作伙伴自行组织**。

| 指标 | 重构前（工作伙伴耦合方案） | 重构后（通用底层原语 + 生产加固） | 变化 |
| --- | --- | --- | --- |
| 已修改文件（tracked） | 96 个 | 66 个 | -31% |
| Tracked 代码变更量 | `+5,205 / -602` | `+1,527 / -186` | -71% |
| 新增文件（untracked） | ~60 个（含 12 组迁移） | 50 个（含 11 组迁移、SQLite 适配器与测试） | 结构更清晰 |
| 单工作区支持的工作伙伴数 | 逻辑上限 1 个（共用出站队列） | 无限制（各自独立 SQLite 游标） | 彻底解除 |
| 改动旧 `popo_bridge_command` 表 | 是（加 `transport`/`audience_type`/`target_chat_id`） | 否（零侵入） | 零耦合 |

---

## 一、修改目的

原本地改动虽然实现了“工作区共享一个 POPO 工作伙伴”，但将大量本应归属上层 IM 编排的逻辑反向写入了 Multica 核心，带来 4 个结构性问题：

1. **职责边界越界**：Multica 服务端被迫理解和校验 POPO 的 `chatType=direct|group`、纯数字群号、邮箱格式、通知中文文案以及私聊/原群投递策略，并侵入了旧版 `popo_bridge_command` 投递账本。
2. **单工作区单工作伙伴限制**：出站投递账本按 `workspace_id` 共享同一份待发队列；如果一个工作区部署多个不同的工作伙伴，彼此会互相抢单，导致从 A 伙伴提交的需求被 B 伙伴错发（甚至因 B 不在原群而失败）。
3. **平行 API 与运行时膨胀**：在标准需求接口之外复制了 8 个 `/workpartner/*` 端点，还在 `multica` CLI 中内嵌了 `notify serve` 和 `server/internal/workpartner/` 宿主运行时。
4. **平台绑定过死**：数据库表、请求头、错误码、前端设置页全部硬编码为 `popo` / `workpartner`，无法复用于其他外部 IM、机器人或自研集成。

**优化目标**：让 Multica 回归底层平台定位——只维护少量长期稳定的平台无关原语（显式作用域的服务令牌、区分大小写的通用外部身份绑定、标准 API 代调、并发安全的游标事件流与事件级通知归属）；工作伙伴数量、会话映射、群/私聊路由与消息文案全部交由上层自由组织。

---

## 二、分层架构对比

### 改造前后职责对比

| 维度 | 重构前 | 重构后 |
| --- | --- | --- |
| **核心定位** | Multica 存 POPO 群号与来源、拼文案、管发信状态机 | Multica 只提供标准 API、通用外部身份绑定与结构化事件流 |
| **多工作伙伴支持** | 共享 `popo_bridge_command` 单队列，多伙伴互抢 | 游标拉取（`after=seq`）+ 工作区事务锁防跳号，每个伙伴独立维护 SQLite 游标与路由 |
| **旧桥共存与防重发** | 靠改造 `popo_bridge_command.transport` 区分 | `requirement` 与 `requirement_event` 冻结 `notifications_managed_externally` 归属标记，支持平滑交接（handoff） |
| **业务接口** | 新增 8 个 `/workpartner/*` 平行业务路由 | 复用标准 `/api/agents`、`/api/squads`、`/requirement-requests`、`/requirements` |
| **外部平台适配** | 写死 POPO 邮箱与纯数字群号校验，强制转小写 | 通用区分大小写 `(provider, external_id)`，POPO/企微/Slack/自研机器人通用 |
| **令牌权限模型** | 无 scope 区分 | 管理员创建 `mst_` 时必须显式勾选最小权限 scopes；机器凭证额外限制 MCP 敏感配置与 CDN Cookie |
| **CLI 与运行态** | 在 `multica` CLI 内嵌 `notify serve` 与 `internal/workpartner` | CLI 保持零侵入，上层编排作为独立 SQLite 持久化参考适配器放在 `examples/` |

### 入站与出站流程

```mermaid
flowchart LR
    subgraph Upper["上层工作伙伴（可并行运行 1..N 个，各自独立 SQLite + 回执目录）"]
        IN["入站事件处理<br/>先落盘意图再发请求"]
        DB["本地 SQLite<br/>routes / cursor / pending / handoff"]
        POLL["独立游标轮询<br/>after=seq（只投递归属外部的事件）"]
        OUT["文案渲染与发送<br/>快照配置 + multica notify send"]
    end

    subgraph Multica["Multica 底层平台（零聊天/机器人耦合）"]
        AUTH["Auth 中间件<br/>mst_ 白名单 + 显式 scope + 区分大小写外部身份"]
        STD["标准业务 API<br/>agents / squads / requirement-requests / requirements"]
        ID["外部身份原语<br/>bind-tokens / lookup / preview / redeem"]
        EV["游标事件流（工作区事务锁保序）<br/>GET /events/requirements"]
    end

    IN --> DB
    IN -->|"Bearer mst_ + X-Act-As-Provider/External-ID"| AUTH
    AUTH --> STD
    IN -->|"403 external_identity_not_bound"| ID
    STD -->|"标记 notifications_managed_externally=true"| EV
    POLL -->|"GET ?after=my_cursor"| EV
    POLL -->|"POST /lookup (user_ids -> external_ids)"| ID
    POLL --> DB --> OUT
```

---

## 三、功能变化明细

### 1. 认证、显式作用域与标准 API 代调（`mwp_` → 通用 `mst_`）
- **工作区服务令牌 `mst_`（`workspace_service_token`）**：
  - 绑定单一工作区，支持 6 项细粒度 `scopes`：`identities:bind`、`identities:read`、`agents:read`、`requirements:read`、`requirements:write`、`events:read`。
  - 去掉数据库默认全权配置（迁移 `9110`），后端接口与前端设置页均要求管理员创建时**显式勾选至少一项权限**。
  - 同一工作区可签发多张令牌，各自记录 `last_used_at` 并可独立吊销；吊销令牌时，同事务作废该令牌签发的所有未兑换绑定链接。
- **直接复用标准业务 API（移除 8 个 `/workpartner/*` 路由）**：
  - 携带 `Authorization: Bearer mst_...` + `X-Act-As-Provider` + `X-Act-As-External-ID` 时，`Auth` 中间件校验路由白名单与所需 `scope`，实时查询 `workspace_external_identity`、`member` 与可用 `user`，注入权威 `X-User-ID` / `X-Workspace-ID` 并无缝交给标准 handler：
    - `GET /api/agents`、`GET /api/squads`（`agents:read`）
    - `POST /api/workspaces/{id}/requirement-requests`（`requirements:write`）
    - `GET /api/workspaces/{id}/requirements`、`GET /api/workspaces/{id}/requirements/{requirementId}`（`requirements:read`）
  - 未绑定外部账号或成员已失效时统一返回结构化 `403 {"code": "external_identity_not_bound"}`。
- **机器凭据与人工决策安全加固**：
  - `RequireHumanActor` 继续拦截 `service_token`，保证服务令牌无法调用 `approve`、`accept`、`reject`、`cancel`、凭证管理或工作区设置等人工决策接口。
  - `POST /api/workspaces/{id}/requirement-requests` 切换为 `RequireHumanOrServiceActor`，放行人类成员和已解析出有效成员的 `service_token`，继续拦截 `task_token` 与 `cloud_pat`。
  - `ListAgents` 对 `service_token` 强制脱敏 `mcp_config`（防止通过成员代理读取第三方 MCP 密钥）；`RefreshCloudFrontCookies` 对 `service_token` 跳过签发附件 CDN Cookie。

### 2. 区分大小写的通用外部身份绑定（取代 POPO 工作伙伴专属绑定）
- **数据模型与大小写契约（迁移 `9101` + `9110`）**：
  - `workspace_external_identity` 在工作区内按 `(workspace_id, provider, external_id)` 与 `(workspace_id, provider, user_id)` 双向唯一。
  - 服务端将 `external_id` 视为不透明字符串、**区分大小写**（仅 `TrimSpace`，不再强制 `lower`），大小写是否敏感由具体 provider 适配器自行决定；`9110` 同时迁移保留旧折叠值至 `previous_external_id`，要求非 `popo` 且非纯数字的历史绑定重新确认。
- **底层接口**：
  - `POST /api/workspaces/{id}/external-identities/bind-tokens`（`mst_` + `identities:bind`）：输入 `{provider, external_id}`；若已绑定直接返回 `{bound: true, user_id}`，否则签发 15 分钟有效、30 秒限流的一次性链接 `/auth/bind?token=exbind_...`。
  - `POST /api/workspaces/{id}/external-identities/lookup`（`mst_` + `identities:read`）：按 `provider` + `user_ids[]` 或 `external_ids[]` 批量查询本工作区有效成员映射。
  - `GET /api/workspaces/{id}/external-identities/me`、`DELETE /api/workspaces/{id}/external-identities/me/{bindingId}`（Human + Workspace Member）：成员查看和解绑自己的外部身份。
  - `GET /api/external-identities/bind/preview?token=...`、`POST /api/external-identities/bind/redeem`（Human）：两步确认流程，预览不消费令牌，确认后事务内原子建立绑定（冲突返回 `409`）。
- **成员离场清理**：`workspace_revoke.go` 在成员退出或被移除工作区时，同事务删除其外部身份并作废相关未兑绑定链接。

### 3. 并发安全的游标事件流与事件级通知归属（取代工作伙伴投递账本）
- **游标保序（迁移 `9101` + `9109` + `requirement_event.sql`）**：
  - 给既有 `requirement_event` 表增加单调递增列 `seq` 及并发索引 `(workspace_id, seq ASC)`，**完全不修改 `popo_bridge_command`**。
  - `AppendRequirementEvent` 在分配 `seq` 前先获取工作区级事务顾问锁 `pg_advisory_xact_lock`，避免“先取小序号、后提交事务”导致轮询游标跳过未提交事件。
- **事件级通知归属（迁移 `9111` + `requirement*.go`）**：
  - `requirement` 与 `requirement_event` 新增 `notifications_managed_externally BOOLEAN NOT NULL DEFAULT FALSE`。
  - 通过 `mst_` 服务令牌创建的原生需求自动标记为 `true`，每次追加事件时冻结当时的归属值；旧版 POPO 桥的 `appendRequirementOutboxWithOptions` 遇到 `true` 自动跳过，避免旧桥与外部伙伴重复发送；管理员将来转交历史需求时，未读取的历史事件依然保留原发送方，不会误发。
- **实时状态投影与事件拉取接口**：
  - 新增 `GetRequirementEventTarget` 与 `CurrentRequirementState`，关联 `issue` 与 `issue_status` 返回实时需求状态（含取消/删单）。
  - 新增 `GET /api/workspaces/{id}/events/requirements`（支持 `after`、`limit`、`requirement_id`、`actions`，返回 `notifications_managed_externally`、`seq`、`entity_refs`、`requirement` 元数据与 `chat_url`/`issue_url`、`participants`、`next_cursor`、`has_more`），支持 `mst_`（`events:read`）和普通成员（按参与资格过滤）。

### 4. 前端、Web 代理与旧功能隔离
- **旧版 `PopoTab` 与 `/popo/bind` 全部恢复为 `HEAD` 原样**，保持零侵入。
- 新增通用绑定确认页 `/auth/bind`（`apps/web/app/auth/bind/page.tsx` + `packages/views/auth/external-identity-bind-page.tsx`），并在 `apps/web/config/runtime-urls.ts` 将 `/auth/bind` 排除出后端 `/auth/*` 代理转发，确保由 Next.js 渲染。
- 工作区设置新增 **Service tokens** Tab（`packages/views/settings/components/service-tokens-tab.tsx`）：
  - `owner` / `admin` 显式勾选 scopes 创建、查看、吊销工作区服务令牌；
  - 所有成员可查看并解除自己在该工作区绑定的外部身份。
- 8 种语言包（`en`、`zh-Hans`、`zh-Hant`、`ja`、`ko`、`es`、`fr`、`ru`）全部同步补齐。

### 5. 上层独立参考适配器（SQLite 持久化 + 防重发 + 交接核对）
- `examples/popo-workpartner/shared-intake/` 升级为生产级参考实现（Node.js 22.13+ 内置 SQLite，零外部依赖）：
  - `workpartner-state.mjs`：单事务维护 `partner`（身份+游标）、`routes`（先落盘意图再发请求）、`pending`（失败/未绑定待重试队列）、`handoff_requirements`、`previous_owner_events`，并支持从旧 JSON/游标文件首次自动导入。
  - `workpartner-adapter.mjs`：支持 `intake`、`poll`（含 `--dry-run`）与 `handoff-status`；仅对 `popo` provider 折叠发送人大小写（非 `popo` 保留原始大小写）；只发送 `notifications_managed_externally === true` 的事件；发送前校验并快照 `notify.json`、生成稳定 `--idempotency-key` 并保留 `<stateDatabase>.deliveries` 回执目录。
  - `workpartner-adapter.test.mjs`：包含 11 项完整端到端单测（并发建单、掉包重放、未绑定重试、CLI 真 dry-run、配置热轮换隔离、交接边界、非 POPO 区分大小写 ID）。

### 6. 保留的通用底层修复
- `server/internal/service/issue_wakeup.go` & `requirement_block.go`：阻塞点名参与者无权唤醒私有智能体时返回明确错误码 `403 requirement_target_cannot_invoke_agent`（附完整单测）。
- `server/internal/service/requirement_detail.go`：delegation 需求不开放 `CanReconcile`。
- `server/internal/middleware/auth.go` & `task_token_workspace.go`：鉴权入口无条件剥离不可信客户端身份头，并将工作区绑定令牌校验泛化为 `checkBoundTokenWorkspaceTarget`。

---

## 四、修改与新增文件清单

### A. 后端：数据库迁移与 sqlc

| 变更 | 文件路径 | 说明 |
| --- | --- | --- |
| 新增 | `server/migrations/9101_workspace_service_tokens_and_external_identities.{up,down}.sql` | 创建 3 张通用表 + 给 `requirement_event` 增加 `seq` 游标列 |
| 新增 | `server/migrations/9102` ~ `9109`（16 个 `.up.sql`/`.down.sql`） | 8 个独立并发索引（`CREATE [UNIQUE] INDEX CONCURRENTLY`） |
| 新增 | `server/migrations/9110_case_sensitive_external_identities.{up,down}.sql` | `external_id` 改为区分大小写、保留 `previous_external_id`、去掉 `scopes` 默认值 |
| 新增 | `server/migrations/9111_requirement_external_notification_owner.{up,down}.sql` | 给 `requirement` 和 `requirement_event` 新增 `notifications_managed_externally` |
| 新增 | `server/internal/migrations/external_identity_case_test.go` | `9110` 迁移与区分大小写回归测试 |
| 修改 | `server/internal/migrations/requirement_rollback_guards_test.go` | 适配 `requirement` 新列回滚测试 |
| 修改 | `server/cmd/migrate/main.go` | 在 `concurrentIndexCleanups` 登记 9102~9109 的 8 个并发索引 |
| 新增 | `server/pkg/db/queries/service_token.sql` | 工作区服务令牌 CRUD、使用时间更新与吊销 SQL |
| 新增 | `server/pkg/db/queries/external_identity.sql` | 外部身份绑定、批量反查与一次性绑定令牌 SQL |
| 修改 | `server/pkg/db/queries/requirement.sql` | `CreateRequirement` 写入 `notifications_managed_externally` |
| 修改 | `server/pkg/db/queries/requirement_event.sql` | 工作区顾问锁保序写入、`GetRequirementEventTarget`、游标拉取查询 |
| 修改 | `server/pkg/db/queries/workspace_delete.sql` | 删除工作区时清理 3 张新表 |
| 新增/修改 | `server/pkg/db/generated/{service_token,external_identity,requirement,requirement_event,popo_conversation,workspace_delete}.sql.go`、`models.go` | `sqlc generate` 生成代码 |

### B. 后端：中间件、路由、Handler 与 Service

| 变更 | 文件路径 | 说明 |
| --- | --- | --- |
| 新增 | `server/internal/middleware/service_token_auth.go` & `service_token_auth_test.go` | `mst_` 令牌鉴权、白名单 + 显式 scope 校验、区分大小写外部身份代调解析与单测 |
| 修改 | `server/internal/middleware/auth.go`、`workspace.go`、`task_token_workspace.go` | 剥离不可信客户端头、接入 `mst_` 鉴权、泛化工作区绑定令牌校验 |
| 修改 | `server/internal/middleware/cloudfront.go` & `cloudfront_test.go` | `service_token` 跳过签发附件 CDN Cookie |
| 修改 | `server/internal/handler/actor_guards.go` & `actor_guards_test.go` | 分类 `service_token`、新增 `RequireHumanOrServiceActor` |
| 修改 | `server/internal/handler/agent.go` | `ListAgents` 对 `service_token` 强制脱敏 `mcp_config` |
| 新增 | `server/internal/handler/service_token.go`、`external_identity.go`、`requirement_events.go` | 服务令牌管理、通用外部身份绑定/反查、游标事件流 Handler |
| 新增 | `server/internal/handler/service_token_test.go`、`requirement_event_feed_test.go` | 守卫、事件流并发游标与通知归属端到端测试 |
| 修改 | `server/internal/handler/requirement_request.go` & `requirement_request_test.go` | 根据是否 `service_token` 写入 `NotificationsManagedExternally` |
| 修改 | `server/internal/handler/workspace_revoke.go`、`workspace_delete_manifest_test.go` | 成员离场清理与工作区删除表清单登记 |
| 修改 | `server/cmd/server/router.go` & 新增 `service_token_router_test.go` | 挂载新底层路由与主路由器完整性校验 |
| 修改 | `server/internal/service/{issue_wakeup,requirement,requirement_block,requirement_detail,requirement_outbox,requirement_request,requirement_summary}.go` & `handler/requirement_block_test.go` | 事件归属透传、旧桥跳过外部归属事件、实时状态投影与私有智能体权限修复 |

### C. 前端：`packages/core`、`packages/views`、`apps/web`

| 变更 | 文件路径 | 说明 |
| --- | --- | --- |
| 新增 | `packages/core/types/service-token.ts` | 服务令牌与外部身份类型定义 |
| 修改 | `packages/core/types/index.ts`、`packages/core/package.json` | 导出新类型与 `./service-tokens` 子路径 |
| 修改 | `packages/core/api/schemas.ts`、`packages/core/api/client.ts` | Zod schemas（`parseWithFallback`）与 7 个 API Client 方法 |
| 新增 | `packages/core/service-tokens/{index,queries,mutations,schemas.test}.ts` | Query/Mutation hooks 与畸形响应容错单测 |
| 新增 | `packages/views/auth/external-identity-bind-page.{tsx,test.tsx}` & 修改 `auth/index.ts` | 通用两步外部身份绑定确认页与单测 |
| 新增 | `apps/web/app/auth/bind/page.tsx` | Next.js `/auth/bind` 落地页路由 |
| 修改 | `apps/web/config/runtime-urls.ts`、`runtime-urls.test.ts`、`apps/web/proxy.test.ts` | 将 `/auth/bind` 排除出后端代理，避免被转发到 Go `/auth/*` |
| 新增 | `packages/views/settings/components/service-tokens-tab.{tsx,test.tsx}` | 工作区服务令牌管理（含显式 scope 勾选）+ 我的外部身份绑定设置页与单测 |
| 修改 | `packages/views/settings/components/settings-page.{tsx,test.tsx}` | 在工作区设置中挂载 `ServiceTokensTab` |
| 修改 | `packages/views/locales/{en,es,fr,ja,ko,ru,zh-Hans,zh-Hant}/{common,settings}.json`（16 个文件） | 补全 8 种语言包的绑定页、设置页与 scope 标签文案 |

### D. 上层参考适配器、文档与 ADR

| 变更 | 文件路径 | 说明 |
| --- | --- | --- |
| 新增 | `examples/popo-workpartner/shared-intake/{README.md,config.example.json,AGENTS.md,workpartner-adapter.mjs,workpartner-state.mjs,workpartner-adapter.test.mjs}` | SQLite 持久化的上层工作伙伴参考适配器与 11 项回归测试 |
| 新增 | `.agents/notes/implemented/2026-11-23-workspace-service-token-intake.md` | 架构决策记录（ADR） |
| 修改 | `AGENTS.md` | 补充服务令牌大小写外部 ID、事件写入与通知归属规则 |
| 修改 | `apps/docs/content/docs/auth-tokens{,.zh,.zh-Hant,.ja,.ko,.fr}.mdx`（6 个文件） | 补充 `mst_` 工作区服务令牌说明 |
| 修改 | `apps/docs/content/docs/workpartner-notifications{,.zh}.mdx`（2 个文件） | 补充多工作伙伴接入需求说明 |

---

## 五、验证记录

### 已通过
- `node --test examples/popo-workpartner/shared-intake/workpartner-adapter.test.mjs`（11/11 通过，含并发入站、CLI 真实 dry-run、配置轮换隔离、交接边界与非 POPO 区分大小写发送人）
- `sqlc generate`、`cd server && go build ./...`、`go vet ./...`
- `cd server && go test ./cmd/migrate -run 'TestEveryConcurrent|TestExtract|TestConcurrent'`
- `cd server && go test ./internal/middleware ./cmd/server -run 'TestNormalize|TestMatchServiceToken|TestRequireServiceToken|TestCheckTaskToken|TestServiceTokenAllowedRoutesRegisteredOnRouter'`
- `pnpm --filter @multica/core typecheck`、`lint`、`test -- service-tokens/schemas.test.ts`
- `pnpm --filter @multica/views typecheck`、`lint`、`test -- auth/external-identity-bind-page.test.tsx settings/components/service-tokens-tab.test.tsx settings/components/settings-page.test.tsx`、`test -- i18n`
- `pnpm --filter @multica/web typecheck`

### 待启动本机数据库后补跑
因当前本机 `localhost:5432` 未启动 PostgreSQL，依赖数据库的 Go 集成测试需在 `make up` 后补跑：

```bash
cd server && go test ./cmd/migrate ./internal/migrations ./internal/handler -run 'TestServiceToken|TestRequirementEventFeed|TestExternalIdentityCase|TestWorkspaceDeletionManifest|TestBlockRequirement'
```
