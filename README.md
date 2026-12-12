# LLM Gateway

> 一个兼容 **OpenAI** 与 **Anthropic** 双协议的大模型 API 网关，用于开发、测试和生产环境的统一接入与流量管理。

[![Go](https://img.shields.io/badge/Go-1.x-00add8?logo=go)](backend/go.mod)
[![React](https://img.shields.io/badge/React-19-61dafb?logo=react)](frontend/package.json)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-15-336791?logo=postgresql)](docker/docker-compose.yml)
[![License](https://img.shields.io/badge/License-MIT-green)](LICENSE)

---

## 为什么选择 LLM Gateway

- **一套接入，双协议兼容** —— 同一个网关同时暴露 OpenAI `/v1/chat/completions` 与 Anthropic `/v1/messages` 接口，客户端无需关心后端实际协议。
- **数据库驱动路由** —— 通配符匹配 + 优先级排序，路由规则变更即时生效，无需重启。
- **完整的可观测性** —— 全量请求/响应日志、对话气泡预览（文本/图片/工具调用直接还原渲染，图片支持 base64 与 URL）、Token 用量统计、每日/每小时趋势图、模型占比饼图。
- **开箱即用的管理后台** —— React + Ant Design 构建的 Web UI，厂商、路由、模型、日志、统计一站管理。
- **流式透明转发** —— SSE 流式响应逐块透传，后台聚合记录，不增加客户端延迟。

---

## 目录

- [快速开始](#快速开始)
- [支持的接口](#支持的接口)
- [架构与项目结构](#架构与项目结构)
- [配置说明](#配置说明)
- [管理后台 API](#管理后台-api)
- [使用示例](#使用示例)
- [数据库迁移](#数据库迁移)
- [环境变量](#环境变量)
- [技术栈](#技术栈)
- [许可证](#许可证)

---

## 快速开始

四步跑起来：

```bash
# 1. 启动 PostgreSQL
docker compose -f docker/docker-compose.db.yml up -d

# 2. 建表 / 升级 schema（必须，且只需在结构变更后跑）
cd backend
go run ./cmd/gateway migrate

# 3. 启动后端（默认端口 5002）
go run ./cmd/gateway

# 4. 启动管理后台（开发模式，端口 18888）
cd frontend
nvm install # 按 .nvmrc 安装并切换到 Node.js 24.22.1 LTS
corepack enable # 使用 package.json 中指定的 pnpm 版本
pnpm install
pnpm dev
```

启动后：
- **网关接口**：`http://127.0.0.1:5002/v1`
- **管理后台**：`http://localhost:18888`

> 客户端 SDK 的 Base URL 配置为 `http://127.0.0.1:5002/v1` 即可接入。

> 第 2 步不能省：**后端启动时不迁移、只校验版本**，schema 落后于二进制就会拒绝启动
> （这是刻意的——本机 dev 后端连着生产库时，启动本身不可能改动生产 schema）。
> `go run ./cmd/gateway migrate -status` 可以只读查看当前版本。

---

## 支持的接口

| 协议 | 接口 | 说明 |
|------|------|------|
| OpenAI | `POST /v1/chat/completions` | 聊天补全，支持流式 / 非流式、工具调用、函数调用 |
| OpenAI | `GET /v1/models` | 模型列表 |
| Anthropic | `POST /v1/messages` | Messages API，支持流式 / 非流式、Content Block、工具调用、扩展思考 |

详细协议兼容性（请求/响应字段、SSE 事件类型、错误格式等）参见 [需求文档](需求文档.md)。

---

## 架构与项目结构

```
.
├── backend/
│   ├── cmd/gateway/               # HTTP 服务入口 + migrate 子命令
│   ├── internal/
│   │   ├── auth/                  # 密码 + JWT + API Key
│   │   ├── config/                # env 加载
│   │   ├── db/                    # pgx 连接池 + 迁移 + CRUD
│   │   ├── handlers/              # gin 路由（chat / anthropic / admin / auth / test）
│   │   ├── middleware/            # auth + CORS
│   │   ├── models/                # 领域类型
│   │   ├── proxy/                 # OpenAI / Anthropic 转发 + SSE
│   │   └── token/                 # tiktoken + 用量归一化
│   ├── Dockerfile                 # 多阶段构建（distroless）
│   ├── go.mod
│   └── README.md
├── frontend/
│   ├── src/
│   │   ├── App.tsx                # 主布局（侧边栏 + 内容区）
│   │   ├── ConfigProvider.tsx     # 厂商管理
│   │   ├── ConfigRoute.tsx        # 路由管理
│   │   ├── ConfigExposedModel.tsx # 模型列表管理
│   │   ├── ConfigManager.tsx      # 配置管理入口
│   │   ├── LogViewer.tsx          # 请求日志查看
│   │   ├── TokenStats.tsx         # Token 用量统计仪表板
│   │   └── JsonViewer.tsx         # JSON 查看器（Monaco Editor）
│   ├── vite.config.ts             # Vite 配置（端口 18888，代理 /api、/v1）
│   └── package.json
├── docker/
│   ├── docker-compose.yml         # backend + frontend + 一次性 migrate 任务
│   └── docker-compose.db.yml      # PostgreSQL 容器
├── README.md
└── 需求文档.md
```

---

## 配置说明

所有配置通过管理后台 Web UI 或 Admin API 动态管理，变更即时生效，无需重启。

### 大模型厂商（Provider）

管理第三方 API 厂商的连接信息：

| 字段 | 说明 |
|------|------|
| `name` | 厂商名称（唯一） |
| `base_url` | 接口基础地址 |
| `api_key` | API 密钥 |
| `protocol` | `openai` 或 `anthropic` |

### 模型路由（Model Route）

定义请求路由规则，将模型名映射到目标厂商：

| 字段 | 说明 |
|------|------|
| `model_pattern` | 通配符匹配（如 `gpt-4*`、`claude-*`、`*`） |
| `provider_id` | 目标厂商 ID |
| `target_model` | 目标模型名（可选，不填则保留原始模型名） |
| `timeout` | 请求超时（秒），`-1` 表示不超时（永久等待），其他正整数为超时秒数，默认 `-1` |
| `priority` | 优先级，数值越大越先匹配 |
| `log_requests` / `log_responses` | 日志开关 |
| `is_active` | 是否启用 |
| `team_id` | 所属团队（必填）。路由按团队隔离，**没有公共路由** |

**匹配逻辑**：只在该团队的路由里按优先级降序遍历启用规则，用通配符匹配模型名，OpenAI / Anthropic / Responses 协议路由相互隔离，命中首条即停止，无匹配则返回 404。

### 暴露模型（Exposed Model）

按团队隔离的模型白名单：既是 `GET /v1/models` 的返回内容，也是 `/v1/*` 转发前的**授权判定**——不在调用者团队清单里的模型一律 403，root 也不例外。同名模型可以被不同团队各自登记一条，并支持对每个模型进行 OpenAI / Anthropic 协议连通性测试。

> `/api/*` 与 `/v1/*` 均实时核验账户状态与当前团队。JWT 绑定密码和权限版本；删除、禁用、改密、调整角色或团队后，旧 JWT 失效，用户需重新登录。JWT 签名密钥必须独立随机生成，缺失、过短或使用公开默认值时服务拒绝启动。升级与密钥轮换见 [认证安全说明](backend/docs/security-authentication.md)。

---

## 管理后台 API

所有接口以 `/api` 为前缀，RESTful 风格：

| 模块 | 资源路径 | 支持方法 |
|------|----------|----------|
| 厂商 | `/api/provider[/<id>]` | GET / POST / PUT / DELETE |
| 路由 | `/api/route[/<id>]` | GET / POST / PUT / DELETE |
| 模型 | `/api/exposed_model[/<id>]` | GET / POST / PUT / DELETE |
| 模型测试 | `/api/exposed_model/<id>/test_time` | PUT |
| 请求日志 | `/api/logs` | GET（`limit` / `offset` / `model` / `protocol` / `status_code` / `request_search` / `response_search` / `start_time` / `end_time`） |
| 今日统计 | `/api/logs/today_stats` | GET |
| 删除请求日志 | `/api/logs[/<id>]` | DELETE（批量请求体：`{"ids":[1,2]}`，1–500 个正整数 ID） |
| Token 统计 | `/api/stats/daily_tokens` | GET（`start_date` / `end_date` / 可选的 `api_key_id`） |

Token 统计按 `DB_TIMEZONE` 包含起止日期，单日按小时、多日按天展示。`data.api_keys` 按调用网关的 Key ID 汇总请求次数、输入、输出和总 Token，返回所属用户、当前名称和脱敏前缀。传入正整数 `api_key_id` 可同时筛选时间趋势、模型分布和 Key 用量。普通用户仅看自己，管理员仅看本团队，root 可看全部。

升级前执行 `gateway migrate` 应用 v4，更新后的网关将认证得到的 Key ID 写入 `api_logs.api_key_id`。已删除的 Key 按原 ID 保留统计。旧版网关写入的日志没有 Key ID，按用户单列为「未记录 Key」，计入总量。统计仅覆盖已落库且未删除的请求日志。

请求日志的 `request_search` 和 `response_search` 分别在请求、返回 JSON 内容中做不区分大小写的字面包含匹配（`%`、`_` 不作为通配符），同时传入时按 AND 组合。时间条件筛选 `created_at`，使用带时区的 RFC3339 时间，起始边界包含、结束边界不包含，也支持只传一端；页面按本地时区选择，将结束时间转换为下一秒的开头，包含用户所选的完整结束秒。列表和总数共用筛选条件，翻页、刷新保留已应用的条件。

内容搜索仅在填写对应条件时读取该 JSON 列，列表仍不返回完整请求/响应。建议配合时间范围使用；迁移 v2 新增 `created_at` 索引以缩小时间查询范围，JSON 子串匹配本身仍需扫描候选记录。升级时须先运行 `gateway migrate`（Compose 自动执行），大表建索引期间会阻塞写入，建议在低峰期执行。

---

请求日志支持单条和当前页勾选批量物理删除，确认后永久删除所选记录及请求、响应内容；翻页、调整每页条数、筛选或刷新时清空勾选。每页条数可选 20、50、100、200、500。仅 root 和管理员可删除，管理员限本团队，root 可处理全部日志。批量接口返回 `data.deleted_logs` 实际删除数量，重复、不存在或权限范围外的 ID 不计入数量。删除会同步影响日志统计和会话聚合。

## 使用示例

### OpenAI 协议

```bash
curl http://127.0.0.1:5002/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer any-key" \
  -d '{
    "model": "gpt-4-turbo",
    "messages": [{"role": "user", "content": "你好"}]
  }'
```

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:5002/v1", api_key="any-key")
resp = client.chat.completions.create(
    model="gpt-4-turbo",
    messages=[{"role": "user", "content": "你好"}],
)
print(resp.choices[0].message.content)
```

### Anthropic 协议

```bash
curl http://127.0.0.1:5002/v1/messages \
  -H "Content-Type: application/json" \
  -H "x-api-key: any-key" \
  -H "anthropic-version: 2023-06-01" \
  -d '{
    "model": "claude-sonnet-4-20250514",
    "max_tokens": 1024,
    "messages": [{"role": "user", "content": "你好"}]
  }'
```

```python
import anthropic

client = anthropic.Anthropic(base_url="http://127.0.0.1:5002", api_key="any-key")
msg = client.messages.create(
    model="claude-sonnet-4-20250514",
    max_tokens=1024,
    messages=[{"role": "user", "content": "你好"}],
)
print(msg.content[0].text)
```

> 更多示例（流式请求、工具调用等）请参见 [需求文档](需求文档.md)。

---

## 数据库迁移

结构变更走**显式迁移**，不在应用启动路径上：

```bash
go run ./cmd/gateway migrate            # 应用缺失的版本
go run ./cmd/gateway migrate -status    # 只读查看当前版本 / 待应用 / 漂移
```

- 迁移集在 `backend/internal/db/migrations.go`，每个版本一个事务，跑在一条专用连接上并用 `pg_advisory_lock` 串行化（并发跑多个 `migrate` 会排队，不会重复应用）。
- 版本表 `schema_migrations` 记录 `version` / `name` / `checksum` / `applied_at` / `execution_ms` / `app_version`。
- **启动只校验**（`db.Init`）：库落后于二进制、或从未迁移 → 拒绝启动并打印期望/实际版本；库比二进制新 → 只 WARN 并继续（保住「回滚镜像」这条路）；已应用迁移的 SQL 文本被改动 → 启动 WARN、`migrate` 报错。
- 容器部署：`docker/docker-compose.yml` 里有一次性 `migrate` 任务，backend 通过 `depends_on: service_completed_successfully` 等它跑完。
- 应用 Compose 项目名固定为 `llm-gateway-app`，与独立 PostgreSQL 项目隔离；不要用 `-p` 或 `COMPOSE_PROJECT_NAME` 将两者设为同名。迁移服务的 `command` 只传 `migrate`，镜像入口已是 `/app/gateway`。
- 从旧项目名升级时，先备份 Compose 文件和 `.env`，保留端口、数据库连接及 JWT 密钥；停止并删除旧的 `llm_gateway_backend`、`llm_gateway_frontend` 容器后，再执行新版 Compose 的 `up -d`。保留 PostgreSQL 容器和数据卷，不使用 `--remove-orphans` 或 `down -v`。

加迁移的规则：**只追加新版本，不改已发布版本的 SQL 文本**（checksum 会拦）；不得用 `CREATE INDEX CONCURRENTLY` / `VACUUM`（不能跑在事务里，有测试拦）。

---

## 环境变量

数据库连接参数可通过环境变量覆盖：

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `DB_HOST` | `localhost` | 数据库主机 |
| `DB_PORT` | `5432` | 数据库端口 |
| `DB_NAME` | `llm_gateway` | 数据库名 |
| `DB_USER` | `postgres` | 用户名 |
| `DB_PASSWORD` | `password` | 密码 |
| `DB_TIMEZONE` | `Asia/Shanghai` | 时区（用于按小时统计） |
| `DB_CONNECT_TIMEOUT` | `60` | 启动时等待数据库就绪的总秒数，每 2 秒重试一次；`0` = 不重试 |

> `DB_CONNECT_TIMEOUT` 是为冷启动准备的：backend 与 postgres 在不同 compose 文件里、
> 没有 `depends_on`，机器重启后 backend 常先起来。等不到就在预算耗尽后非 0 退出，
> 交给 `restart: always` 重启。

### OpenAI 官方渠道账务

超级管理员可在管理后台打开官方 OpenAI 渠道的「配额」面板，填写所属 OpenAI 组织的 Admin API Key 并保存。保存后可直接点「立即刷新」，查看 UTC 本月组织费用和组织支出上限。配置后输入框只显示保存状态，可在同一面板替换或清除密钥。

强制上限启用后，页面会根据已入账费用估算可继续支出的金额。配额面板的「API 额度余额」提供 OpenAI 账单页入口，可查看所选组织的余额与到期日。渠道的模型调用使用原有 API Key，Admin API Key 由后端持久化并用于两个只读账务接口。旧数据库升级时先执行 `gateway migrate` 应用增量迁移。

---

## 技术栈

| 层 | 技术 |
|----|------|
| 后端 | Go 1.x + Gin |
| 数据库 | PostgreSQL 15（pgx v5 / pgxpool） |
| HTTP 转发 | net/http + fasthttp |
| Token 估算 | tiktoken-go |
| 前端 | React 19 + TypeScript + Vite 8 |
| UI | Ant Design 6 + @ant-design/plots 2 |
| 代码编辑器 | @monaco-editor/react |
| 包管理 | pnpm |
| 容器化 | Docker + docker-compose |

---

## 许可证

[MIT](LICENSE)
