# POPO 工作伙伴接入 Multica 需求流程：新人接手与配置指南

> 适用对象：准备在 POPO 工作伙伴侧进行配置、联调或二次开发的同学。  
> 本文档帮你快速搞懂：**整个功能是怎么运转的、示例和代码在哪里、有哪些 API 可用、具体怎么一步步配通，以及哪些红线不能踩。**

---

## 1. 先用一句话理解架构

**Multica 只做底层平台能力（需求本身、成员权限、外部身份绑定、结构化事件流）；POPO 里的群/私聊映射、机器人名称、话术和发信编排全部由上层工作伙伴自己组织。**

这种分层带来的直接好处是真正的多对多：

| 场景 | 是否支持 | 原因 |
| --- | --- | --- |
| **多个人共用 1 个工作伙伴** | 支持，互不冲突 | 每次请求在 Header 中传入当前真实发送人，Multica 实时解析为对应成员并按其本人权限执行 |
| **1 个工作区挂多个工作伙伴** | 支持，互不抢单 | 每个伙伴独立维护自己的 SQLite 路由表与事件游标（`after=seq`），各自轮询、各管各的单 |
| **1 个成员在同一工作区使用多个伙伴** | 只需绑定一次 | 外部身份按 `(workspace_id, provider, external_id)` 存放在工作区级，不绑具体机器人 |

### 一条铁律（必须记住）

工作伙伴只负责：**收想法（建单）+ 查状态/目标 + 发提醒**。  
所有拍板动作——**规划澄清、批准方案、阻塞答复、人工验收**——都必须在 Multica 网页端由成员本人完成。工作区服务令牌（`mst_`）在服务端被硬拦截，**没有任何审批或验收权限**。

---

## 2. 仓库里的示例与核心代码在哪

接手时不需要满仓库找文件，重点看下面这些目录即可：

### 上层工作伙伴参考示例（你最常打交道的位置）

| 路径 | 作用 |
| --- | --- |
| **`examples/popo-workpartner/shared-intake/`** | **全员共享工作伙伴参考适配器（推荐入口，直接可用）** |
| `examples/popo-workpartner/shared-intake/README.md` | 适配器配置、运行、旧数据导入与交接操作手册 |
| `examples/popo-workpartner/shared-intake/config.example.json` | 单个工作伙伴的配置文件模板 |
| `examples/popo-workpartner/shared-intake/workpartner-adapter.mjs` | 核心脚本（Node.js 22.13+，零外部依赖），提供 `intake` / `poll` / `handoff-status` 三个子命令 |
| `examples/popo-workpartner/shared-intake/workpartner-state.mjs` | 基于 Node.js 内置 SQLite 的本地状态机（事务保存路由、游标、待重试队列与交接记录） |
| `examples/popo-workpartner/shared-intake/workpartner-adapter.test.mjs` | 11 项完整端到端自测（起本地模拟 Multica + 真跑 Go CLI `dry-run`） |
| `examples/popo-workpartner/shared-intake/AGENTS.md` | 给上层工作伙伴智能体看的运行边界指令 |
| **`examples/workpartner-notifications/notify.example.json`** | **`multica notify send` 使用的发信配置模板（定义 `robotName` 等命名目标）** |
| `examples/popo-workpartner/`（根目录） | 旧版专用协调伙伴样例（供特定场景参考，与全员共享方案独立） |

### Multica 底层实现与文档（查细节时看）

| 路径 | 作用 |
| --- | --- |
| `server/internal/middleware/service_token_auth.go` | `mst_` 令牌鉴权、允许调用的 8 条路由白名单、Scope 与外部身份解析 |
| `server/internal/handler/service_token.go` | 工作区服务令牌管理接口（List / Create / Revoke） |
| `server/internal/handler/external_identity.go` | 通用外部身份绑定链接签发、预览、兑换、批量反查与个人解绑 |
| `server/internal/handler/requirement_events.go` | 游标拉取需求事件流接口（`GET /events/requirements`） |
| `apps/web/app/auth/bind/page.tsx` & `packages/views/auth/external-identity-bind-page.tsx` | 成员点击一次性绑定链接后打开的 `/auth/bind` 确认页 |
| `packages/views/settings/components/service-tokens-tab.tsx` | Multica 网页端 **Settings → Service tokens** 管理页 |
| `.agents/notes/implemented/2026-11-23-workspace-service-token-intake.md` | 架构决策记录（ADR，记录为什么这样设计与并发约束） |
| `docs/service-token-decoupling-report.md` | 本次底层解耦改造的完整变更清单 |

---

## 3. 端到端业务流程

### 3.1 首次绑定与入站建单

```mermaid
sequenceDiagram
    participant U as 成员 (POPO)
    participant P as 上层工作伙伴 (Adapter)
    participant DB as 本地 SQLite
    participant M as Multica 服务端
    participant W as Multica 网页端 (/auth/bind)

    U->>P: 在群里或私聊发一个需求想法
    P->>DB: 先落盘来源路由与原始 payload (reserveRequest)
    P->>M: POST /requirement-requests<br/>(Bearer mst_ + X-Act-As-Provider + X-Act-As-External-ID + Idempotency-Key)

    alt 成员尚未绑定
        M-->>P: 403 { code: "external_identity_not_bound" }
        alt 来自群聊
            P-->>U: 群内只发文字提示：请私聊我完成账号绑定
        else 来自私聊
            P->>M: POST /external-identities/bind-tokens
            M-->>P: { bound: false, bind_url: "https://.../auth/bind?token=exbind_..." }
            P-->>U: 仅私聊发 bind_url（15 分钟有效）
            U->>W: 打开链接登录、核对工作区与双方账号、点「确认」
            W->>M: POST /api/external-identities/bind/redeem
            M-->>W: 绑定成功
        end
        U->>P: 回到原聊天重发原想法
    end

    M-->>P: 201 { id, chatSessionId, ... }（自动标记 notifications_managed_externally=true）
    P->>DB: 关联 externalRef <-> requirementId (linkRequirement)
    P-->>U: 回复已建单（附 Multica Chat 链接，后续澄清与审批在网页完成）
```

### 3.2 后台轮询与出站通知

```mermaid
sequenceDiagram
    participant Cron as 定时任务 / 守护进程
    participant P as 上层工作伙伴 (poll)
    participant DB as 本地 SQLite
    participant M as Multica 服务端
    participant CLI as multica notify send
    participant U as POPO 私聊 / 原群

    Cron->>P: 定时触发 poll
    P->>DB: 读取上次保存的 cursor
    P->>M: GET /events/requirements?after=<cursor>&limit=50
    M-->>P: 返回按 seq 严格递增的事件列表 + next_cursor
    P->>DB: 单事务保存：过滤归属本地路由且 notifications_managed_externally=true 的待发项 + 推进 cursor

    loop 逐条处理待发队列 (pending)
        alt action == "blocked"（点名阻塞提问）
            P->>M: POST /external-identities/lookup (user_ids: [target_user_id])
            M-->>P: 返回被点名成员的 POPO 账号
        else 其他状态更新
            Note over P: 使用本地路由记录的原群号或发起人私聊账号
        end
        P->>CLI: multica notify send --target <partner> --receiver <目标> --idempotency-key <稳定键> ...
        CLI-->>U: 以对应工作伙伴身份发消息，并在 <stateDatabase>.deliveries 记录回执
        P->>DB: 标记该事件已送达 (delivered)
    end
```

---

## 4. 完整 API 手册

所有工作伙伴调用的接口都使用工作区服务令牌鉴权：

```http
Authorization: Bearer mst_<你的服务令牌>
```

服务端把可用接口严格分为**两类（共 8 个）**。任何不在这 8 个里的接口（例如审批、验收、删成员、发 Chat 消息、改设置）都会被直接拒绝并返回 `403 service_token_route_denied`。

### 4.1 服务级接口（3 个，**禁止**携带 `X-Act-As-*` 头）

#### ① 签发一次性绑定链接

- **接口**：`POST /api/workspaces/{workspaceId}/external-identities/bind-tokens`
- **所需 Scope**：`identities:bind`
- **用途**：当成员首次使用时，为他的外部账号生成 15 分钟有效、一次性使用的绑定确认页链接。
- **请求体**：
  ```json
  {
    "provider": "popo",
    "external_id": "alice@corp.example"
  }
  ```
- **返回（尚未绑定，`201 Created`）**：
  ```json
  {
    "bound": false,
    "bind_url": "https://multica.example.com/auth/bind?token=exbind_...",
    "expires_at": "2026-11-23T12:15:00Z"
  }
  ```
- **返回（已绑定，`200 OK`）**：
  ```json
  {
    "bound": true,
    "user_id": "11111111-1111-1111-1111-111111111111"
  }
  ```
- **常见错误码**：
  - `429 bind_token_rate_limited`：同一账号 30 秒内重复申请（响应头带 `Retry-After`）
  - `503 app_url_not_configured`：服务端未配置绝对地址 `MULTICA_APP_URL`

#### ② 批量反查成员外部身份

- **接口**：`POST /api/workspaces/{workspaceId}/external-identities/lookup`
- **所需 Scope**：`identities:read`
- **用途**：把事件流里的 `user_id` 批量转换成 POPO 账号（或反过来用 `external_ids` 查 `user_id`），单批最多 200 条，仅返回本工作区当前有效成员。
- **请求体（`user_ids` 与 `external_ids` 二选一）**：
  ```json
  {
    "provider": "popo",
    "user_ids": ["11111111-1111-1111-1111-111111111111"]
  }
  ```
- **返回（`200 OK`）**：
  ```json
  {
    "identities": [
      {
        "id": "22222222-2222-2222-2222-222222222222",
        "workspace_id": "00000000-0000-0000-0000-000000000000",
        "user_id": "11111111-1111-1111-1111-111111111111",
        "provider": "popo",
        "external_id": "alice@corp.example",
        "bound_at": "2026-11-23T10:00:00Z",
        "updated_at": "2026-11-23T10:00:00Z"
      }
    ]
  }
  ```

#### ③ 游标拉取需求生命周期事件

- **接口**：`GET /api/workspaces/{workspaceId}/events/requirements`
- **所需 Scope**：`events:read`
- **查询参数**：
  - `after`：上次消费到的游标 `seq`（非负整数，首次传 `0`）
  - `limit`：每页条数（`1`~`100`，默认 `50`）
  - `requirement_id`（可选）：只看某条需求的事件
  - `actions`（可选）：逗号分隔的动作过滤，如 `opened,candidate_submitted,blocked,ready_for_acceptance,accepted`
- **返回（`200 OK`）**：
  ```json
  {
    "events": [
      {
        "notifications_managed_externally": true,
        "seq": 42,
        "id": "33333333-3333-3333-3333-333333333333",
        "workspace_id": "00000000-0000-0000-0000-000000000000",
        "requirement_id": "44444444-4444-4444-4444-444444444444",
        "action": "blocked",
        "from_state": "executing",
        "to_state": "blocked",
        "actor_type": "agent",
        "actor_id": "55555555-5555-5555-5555-555555555555",
        "entity_refs": {
          "target_user_id": "11111111-1111-1111-1111-111111111111",
          "comment_id": "66666666-6666-6666-6666-666666666666"
        },
        "requirement": {
          "id": "44444444-4444-4444-4444-444444444444",
          "external_ref": "popo:v1:...",
          "state": "blocked",
          "revision": 3,
          "requester_id": "11111111-1111-1111-1111-111111111111",
          "chat_session_id": "77777777-7777-7777-7777-777777777777",
          "issue_id": "88888888-8888-8888-8888-888888888888",
          "chat_url": "https://multica.example.com/my-ws/chat?requirement=44444444-...",
          "issue_url": "https://multica.example.com/my-ws/issues/88888888-..."
        },
        "participants": [
          {
            "user_id": "11111111-1111-1111-1111-111111111111",
            "roles": ["approver", "requester"]
          }
        ],
        "created_at": "2026-11-23T11:00:00Z"
      }
    ],
    "next_cursor": "42",
    "has_more": false
  }
  ```
- **说明**：
  - 服务端在写入事件时获取了工作区级事务锁，保证 `seq` 严格按提交顺序可见，轮询推进 `next_cursor` 不会漏事件。
  - **一定要检查每条事件的 `notifications_managed_externally === true`**，不要把属于 Multica 旧桥或人工建单的事件重复发一遍。

---

### 4.2 代成员调用的标准业务接口（5 个，**必须**带成员身份头）

以下 5 个接口都是 Multica 原生标准接口。调用时除了 `Authorization: Bearer mst_...`，必须同时附带这两个 Header：

```http
X-Act-As-Provider: popo
X-Act-As-External-ID: alice@corp.example
```

> **大小写规则**：Multica 服务端对 `X-Act-As-External-ID` **区分大小写**（原样匹配）。POPO 邮箱本身大小写不敏感，因此适配器在 `provider === "popo"` 时统一转小写；对接其他区分大小写的平台时请保留原始大小写。

| 方法与路径 | Scope | 关键参数 / 请求体 | 说明 |
| --- | --- | --- | --- |
| `GET /api/agents` | `agents:read` | 可选 `?include_archived=true` | 返回该成员有权查看的智能体（服务端自动脱敏 `mcp_config` 密钥） |
| `GET /api/squads` | `agents:read` | 无 | 返回该成员可见的小队列表 |
| `POST /api/workspaces/{id}/requirement-requests` | `requirements:write` | Header: `Idempotency-Key`<br>Body: `{ externalRef, idea, agentId 或 squadId, projectId?, participants? }` | 以该成员本人身份创建原生需求、开 Chat、起首个 Plan 任务，并自动标记 `notifications_managed_externally=true` |
| `GET /api/workspaces/{id}/requirements` | `requirements:read` | `?limit=25&offset=0&externalRef=...` | 仅返回该成员参与的需求列表 |
| `GET /api/workspaces/{id}/requirements/{requirementId}` | `requirements:read` | 无 | 返回单条需求详情（含当前状态、候选方案、阻塞问题等，严格按该成员权限过滤） |

**常见错误码（代调接口）**：
- `403 external_identity_not_bound`：该外部账号尚未绑定或成员已被移出工作区 → 触发绑定流程。
- `403 service_token_scope_denied`：该 `mst_` 令牌未勾选对应 Scope → 让管理员补签新令牌。
- `403 service_token_workspace_mismatch`：令牌与目标工作区不匹配。
- `409 requirement_source_already_exists`：相同的 `externalRef` 已建过单（响应中带 `existing_requirement_id`，可直接复用）。

---

### 4.3 网页端人工管理接口（供了解，工作伙伴**不能**用 `mst_` 调用）

- 管理员在 **Settings → Service tokens** 使用：
  - `GET / POST /api/workspaces/{id}/service-tokens`、`DELETE /api/workspaces/{id}/service-tokens/{tokenId}`
- 成员在 **Settings → Service tokens → My external identities** 使用：
  - `GET /api/workspaces/{id}/external-identities/me`、`DELETE /api/workspaces/{id}/external-identities/me/{bindingId}`
- 成员打开 `/auth/bind?token=...` 时浏览器使用：
  - `GET /api/external-identities/bind/preview?token=...`、`POST /api/external-identities/bind/redeem`

---

## 5. 从零配置工作伙伴：6 步实操指南

### 前置条件

1. 部署机安装 **Node.js `>= 22.13`**（用于内置 `node:sqlite` 模块，无需 `npm install`）。
2. 部署机安装包含 `notify` 子命令的 **`multica` CLI**，并在同一运行账号下登录好支持 `use_robot_send_msg`、`userinfo_search`、`team_info_query` 的 **`popo-cli`**。
3. 确认 Multica 服务端环境变量已正确配置绝对地址 `MULTICA_APP_URL`（用于生成 `/auth/bind` 和需求跳转链接）。
4. 给工作伙伴准备一个**仅本运行账号可读写**的本地持久目录（例如 `/var/lib/multica-workpartner/`），用来放 SQLite 和投递回执。

---

### 第 1 步：在 Multica 创建工作区服务令牌（`mst_`）

找目标工作区的 Owner / Admin：
1. 进入 Multica 网页端 → **Settings → Service tokens**。
2. 填写令牌名称（建议按工作伙伴命名，例如 `POPO 研发需求伙伴 A`）。
3. **显式勾选最小权限 Scopes**：
   - **最小必备（4 项）**：`identities:bind`、`identities:read`、`requirements:write`、`events:read`
   - **按需加选（2 项）**：如果工作伙伴还要帮用户列智能体/小队或查询需求详情，再勾选 `agents:read`、`requirements:read`
4. 点击创建后**立即复制明文 `mst_...`**（弹窗关闭后不可再看），通过受保护的环境变量注入部署环境：
   ```bash
   export MULTICA_SERVICE_TOKEN="mst_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
   ```

---

### 第 2 步：准备 POPO 发信配置（`notify.json`）

参考 `examples/workpartner-notifications/notify.example.json`，在部署环境创建 `/etc/multica/notify.json`（权限 `0600`），为每个工作伙伴定义一个**命名目标**（`targets` 下的 key）：

```json
{
  "version": 1,
  "defaultTarget": "partner-a",
  "appUrl": "https://multica.example.com",
  "targets": {
    "partner-a": {
      "robotName": "团队需求工作伙伴 A",
      "receiver": "1234567"
    },
    "partner-b": {
      "robotName": "团队需求工作伙伴 B",
      "receiver": "7654321"
    }
  }
}
```

> **注意**：
> - `robotName` 必须和 POPO 里的工作伙伴**完整名称一字不差**。
> - `targets` 里的 `receiver` 只是基础校验占位，真正发消息时适配器会通过 `--receiver` 动态指定当前事件对应的私聊账号或原群号。
> - 多个工作伙伴可以共用同一份 `notify.json`，只需各自对应不同的命名目标 key（`partner-a`、`partner-b`）。

---

### 第 3 步：准备当前工作伙伴的适配器配置

复制 `examples/popo-workpartner/shared-intake/config.example.json` 到部署目录（例如 `/etc/multica/partner-a.json`）：

```json
{
  "multicaServer": "https://multica.example.com",
  "workspaceId": "00000000-0000-0000-0000-000000000000",
  "provider": "popo",
  "robotName": "团队需求工作伙伴 A",
  "notifyConfig": "/etc/multica/notify.json",
  "notifyTarget": "partner-a",
  "stateDatabase": "/var/lib/multica-workpartner/partner-a.sqlite",
  "defaultTarget": {
    "type": "agent",
    "id": "00000000-0000-0000-0000-000000000001"
  }
}
```

字段核对表：
- `notifyTarget`：必须与 `notify.json` 里的某个目标 key 匹配，且其 `robotName` 必须和这里的 `robotName` 完全一致（适配器启动时会强校验，防止发错机器人）。
- `stateDatabase`：**每个工作伙伴必须使用独立的 SQLite 文件**；适配器会自动在同目录生成 `<stateDatabase>.deliveries` 目录存放 `multica notify send` 的防重发回执。
- `defaultTarget`：`type` 可选 `"agent"` 或 `"squad"`，`id` 填对应 UUID。
- **接入第二个工作伙伴**：复制一份 `/etc/multica/partner-b.json`，修改 `robotName`、`notifyTarget`、`stateDatabase`（以及按需修改 `defaultTarget` 或单独签发一张 `mst_`），互不干扰。

---

### 第 4 步：接入入站消息（`intake`）

当你的 POPO 宿主收到成员发给工作伙伴的消息时，从**平台原始回调元数据**提取发送人、会话类型、群号/会话 ID 和稳定消息 ID，调用适配器：

```bash
# 群聊场景（--chat-id 必须是纯数字群号）
node examples/popo-workpartner/shared-intake/workpartner-adapter.mjs intake \
  --config /etc/multica/partner-a.json \
  --sender alice@corp.example \
  --chat-type group \
  --chat-id 123456 \
  --event-id popo-msg-987654 \
  --idea "给仪表盘加一个按周导出 CSV 的按钮"

# 私聊场景
node examples/popo-workpartner/shared-intake/workpartner-adapter.mjs intake \
  --config /etc/multica/partner-a.json \
  --sender alice@corp.example \
  --chat-type direct \
  --event-id popo-msg-987655 \
  --idea "帮我排查登录页慢加载的问题"
```

根据命令标准输出的 JSON `action` 字段决定宿主回复：

| 返回的 `action` | 含义 | 宿主应该怎么回复 |
| --- | --- | --- |
| `created` | 建单成功（含 `requirementId`、`chatSessionId`） | 告知成员已提交需求，引导去 Multica 澄清/批准 |
| `prompt_dm_to_bind` | 群聊里遇到未绑定成员 | 在群里发纯文字提示：「请私聊我完成账号绑定，绑定后再回到本群重发」 |
| `send_dm_bind_link` | 私聊里遇到未绑定成员（含 `response.bind_url`） | **仅在私聊**把 `bind_url` 发给本人，请他打开确认后再重发原消息 |
| `retry_intake` | 并发瞬间刚完成绑定 | 直接用原 `--event-id` 重试本次 `intake` |

---

### 第 5 步：接入出站通知轮询（`poll`）

先用 `--dry-run` 预演（不会改动游标、不会真正发 POPO 消息）：

```bash
node examples/popo-workpartner/shared-intake/workpartner-adapter.mjs poll \
  --config /etc/multica/partner-a.json \
  --dry-run
```

确认输出的目标机器人、收件人、标题和链接无误后，交给 systemd timer / cron / 常驻循环定时执行（例如每 5~10 秒跑一次）：

```bash
node examples/popo-workpartner/shared-intake/workpartner-adapter.mjs poll \
  --config /etc/multica/partner-a.json
```

轮询机制要点：
- 单次拉取最多 50 条事件，在本地 SQLite 单事务中同时写入待发队列和更新游标。
- 如果某条阻塞提问的被点名成员还没绑定 POPO，或某次网络抖动导致发送失败：**该条会留在 `pending` 表里等待下次 `poll` 自动重试，不会阻塞其他通知，也不会丢失**；命令会打印失败原因并以非零状态退出便于告警。

---

### 第 6 步：先在本地跑通自动化自测

在接真实 POPO 之前，直接在仓库根目录运行自带测试套件（无需连接真实 Multica 或 POPO）：

```bash
node --test examples/popo-workpartner/shared-intake/workpartner-adapter.test.mjs
```

预期 **11/11 全部通过**。它会自动启动本地模拟 Multica HTTP 服务，并真实调用当前仓库里的 Go CLI `dry-run`，完整验证并发入站、掉包重放、未绑定重试、配置轮换隔离、交接边界和大小写保留。

---

## 6. 日常运维与故障排查

### ① 发送结果出现 `unknown` 怎么办？
POPO 接口本身没有服务端幂等键。当 `multica notify send` 发生网络超时或中断、无法确定消息是否已经发出时，CLI 会把该条投递记录标记为 `unknown` 并拒绝自动重发（防止重复 @ 人刷屏）。

处理步骤：
1. 到目标 POPO 群或私聊人工核实消息到底发没发出去。
2. 如果**确认已发出**，拿到真实的 POPO 消息 ID，用同一套 `--config`、`--target` 和 `--state-dir <stateDatabase>.deliveries` 执行回执确认：
   ```bash
   multica notify confirm-delivery \
     --config /etc/multica/notify.json \
     --target partner-a \
     --state-dir /var/lib/multica-workpartner/partner-a.sqlite.deliveries \
     --idempotency-key <日志里的 key> \
     --message-id <真实 POPO 消息 ID>
   ```
3. 下一次 `poll` 会自动读取确认后的回执并清理待发项。

### ② 成员换绑或绑定报 `409 external_identity_conflict`
原因：该 POPO 账号已被其他 Multica 成员绑定，或者当前 Multica 账号已经绑过另一个 POPO 账号。  
解决：让成员登录 Multica 网页端 → **Settings → Service tokens → My external identities** 先解除旧绑定，再重新走私聊绑定链接。

### ③ 从旧版 JSON 适配器或旧 POPO 桥迁移交接（Handoff）
1. 停掉旧进程，在新配置里保留原 `stateFile` 和 `cursorFile`，同时新增 `notifyTarget` 和全新的 `stateDatabase`。首次真实运行时会自动原子导入历史路由与游标。
2. 查看哪些本地需求仍有非外部归属的历史事件被保留：
   ```bash
   node examples/popo-workpartner/shared-intake/workpartner-adapter.mjs handoff-status \
     --config /etc/multica/partner-a.json
   ```
3. 把输出的需求 ID 列表交给工作区管理员核对旧桥在途投递后，再决定是否切转后续通知归属（具体 SQL 见 `examples/popo-workpartner/shared-intake/README.md`）。

---

## 7. 必须遵守的 6 条红线

1. **绝不在群里发绑定链接**：`bind_url` 是一次性个人确认链接，只能在本人私聊里发送；群聊只发纯文字引导。
2. **发送人与会话元数据绝不交给大模型填写**：`--sender`、`--chat-type`、`--chat-id`、`--event-id` 必须由宿主直接取自 POPO 回调原始字段；大模型只产出 `idea`（需求内容）。群聊时也要按发送人隔离模型上下文，防止隐私串聊。
3. **重投消息必须复用同一个 `--event-id`**：这样才能命中本地保存的原始 payload 和幂等键，避免重复建单。
4. **绝不把 `mst_` 令牌写入 JSON、代码仓库或日志**：只通过部署机环境变量或密钥管理注入；一旦怀疑泄露，立刻在 **Settings → Service tokens** 吊销。
5. **成对备份、独立隔离本地状态**：每个工作伙伴独占一份 `stateDatabase` 和 `<stateDatabase>.deliveries`，迁移机器时必须一起停机迁移，切勿删目录“清缓存”重跑。
6. **尊重事件归属标记**：永远只投递 `notifications_managed_externally === true` 的事件，避免与旧桥或人工通知流重复打扰用户。
