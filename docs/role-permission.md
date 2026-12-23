# 角色权限设计

仿照 new-api 三级角色体系，角色值越小权限越高。

## 角色定义

| 角色 | 值 | 说明 |
|------|----|------|
| **超级管理员** (Root) | 1 | 最高权限，可管理系统设置和管理员 |
| **管理员** (Admin) | 2 | 可管理渠道、路由、模型、用户、日志 |
| **普通用户** (Common) | 3 | 注册后的默认角色，只读 + 调用 API |

### 角色约束

- 管理员只能删除本团队普通用户或解除其团队归属。跨团队调动、分配未入组用户和修改角色均需 Root 权限
- Root 只能在管理员与普通用户之间调整角色，不能修改自己或其他 Root 的角色
- Root 用户不能被删除或禁用
- 用户不能删除自己

---

## 权限矩阵

### 认证与个人信息

| 接口 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| `POST /api/auth/login` | ✅ | ✅ | ✅ |
| `POST /api/auth/register` | ✅ | ✅ | ✅ |
| `GET /api/auth/me` | ✅ | ✅ | ✅ |
| `PUT /api/auth/change_password` | ✅ | ✅ | ✅ |

### API Key 管理（自己的）

| 接口 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| `GET /api/auth/api_keys` | ✅ | ✅ | ✅ |
| `POST /api/auth/api_keys` | ✅ | ✅ | ✅ |
| `PUT /api/auth/api_keys/:id` | ✅ | ✅ | ✅ |
| `PUT /api/auth/api_keys/:id/toggle` | ✅ | ✅ | ✅ |
| `DELETE /api/auth/api_keys/:id` | ✅ | ✅ | ✅ |

个人 API Key 仅在创建时返回完整值。列表只展示前缀和元数据，最后使用时间按分钟更新。

### Provider（渠道）管理

渠道是全局资源。凭据仅供写入，接口仅返回配置状态。仅 Root 可设置或清除 OpenAI 账务密钥。

| 接口 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| `GET /api/provider` | ❌ | ✅ | ✅ |
| `GET /api/provider/presets` | ❌ | ✅ | ✅ |
| `GET /api/provider/:id` | ❌ | ✅ | ✅ |
| `POST /api/provider` | ❌ | ✅ | ✅ |
| `PUT /api/provider/:id` | ❌ | ✅ | ✅ |
| `DELETE /api/provider/:id` | ❌ | ✅ | ✅ |
| `POST /api/provider/test/connect` | ❌ | ✅ | ✅ |

### Quota 管理

| 接口 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| `GET /api/provider/quota` | ❌ | ✅ | ✅ |
| `GET /api/provider/:id/quota` | ❌ | ✅ | ✅ |
| `POST /api/provider/:id/quota/refresh` | ❌ | ✅ | ✅ |

### Model Route 管理

路由归属团队，**没有公共路由**。非 Root 的读写都被限制在自己团队内。

| 接口 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| `GET /api/route` | ❌ | ✅（本团队） | ✅（全部） |
| `GET /api/route/:id` | ❌ | ✅（本团队） | ✅（全部） |
| `POST /api/route` | ❌ | ✅（强制本团队） | ✅（须显式指定 `team_id`） |
| `PUT /api/route/:id` | ❌ | ✅（本团队，不能改归属） | ✅（可改 `team_id`） |
| `DELETE /api/route/:id` | ❌ | ✅（本团队） | ✅（全部） |

### Exposed Model 管理

| 接口 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| `GET /api/exposed_model` | ✅（本团队） | ✅（本团队） | ✅（全部，带 `team_name`） |
| `GET /api/exposed_model/:id` | ❌ | ✅（本团队） | ✅（全部） |
| `POST /api/exposed_model` | ❌ | ✅（强制本团队） | ✅（须显式指定 `team_id`） |
| `PUT /api/exposed_model/:id` | ❌ | ✅（本团队，不能改归属） | ✅（可改 `team_id`） |
| `DELETE /api/exposed_model/:id` | ❌ | ✅（本团队） | ✅（全部） |
| `PUT /api/exposed_model/:id/test_time` | ❌ | ✅（本团队） | ✅（全部） |

### 多租户（团队）维度

`exposed_model` 与 `model_route` 都必须归属某个团队（`team_id NOT NULL`），不存在「全局可见」的记录。

- **唯一性**：`(model_id, team_id)` 复合唯一 —— 不同团队可以各自登记同名模型；同团队内重复返回 409（错误信息带记录 ID / 团队 / 状态，便于定位）
- **Root 也是团队的一员**：管理接口里 Root 有全量视角（可以看/改所有团队），但**转发时按自己所属团队校验**，没有豁免
- **未分配团队的用户**：模型列表为空，管理接口只能建出 403，`/v1/*` 一律拒绝
- **删除团队**：名下还有模型或路由时返回 409 + 可读文案（外键 `ON DELETE RESTRICT`）
- **转发前授权闸门**：`/v1/chat/completions`、`/v1/messages`、`/v1/responses` 在匹配路由**之前**校验模型是否在调用者团队的 `exposed_model` 清单中且启用，否则 403（不是 404）。`GET /v1/models` 与闸门同一视角：列表里出现的就是你能调的
- **测试接口**仅允许 Root 指定其他团队。管理员可以测试本团队尚未开放的模型，普通用户还需通过与 `/v1/*` 相同的模型授权检查。
- **认证**在两类入口均校验当前用户和团队。改密、角色或团队变化后需重新登录。

### 日志与会话

团队按日志所属用户的**当前团队**判断。转组后，历史日志随用户进入新团队的可见范围。没有可关联用户的历史记录仅 Root 可见。

| 接口 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| `GET /api/logs` | ✅（仅自己） | ✅（本团队） | ✅（全部） |
| `GET /api/logs/:id` | ✅（仅自己） | ✅（本团队） | ✅（全部） |
| `DELETE /api/logs[/:id]` | ❌ | ✅（本团队） | ✅ |
| `GET /api/logs/today_stats` | ✅（仅自己） | ✅（本团队） | ✅（全部） |
| `GET /api/logs/status_codes` | ✅（仅自己） | ✅（本团队） | ✅（全部） |
| `GET /api/stats/daily_tokens` | ✅（仅自己） | ✅（本团队） | ✅（全部） |
| `GET /api/sessions` | ✅（仅自己） | ✅（本团队） | ✅（全部） |
| `GET /api/sessions/:id` | ✅（仅自己） | ✅（本团队） | ✅（全部） |
| `DELETE /api/sessions/:id` | ❌ | ✅（本团队） | ✅ |

### 用户管理

| 接口 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| `GET /api/auth/users` | ❌ | ✅（本团队） | ✅ |
| `DELETE /api/auth/users/:id` | ❌ | ✅（本团队普通用户） | ✅（管理员和普通用户） |
| `PUT /api/auth/users/:id/team` | ❌ | ✅（本团队普通用户，限本团队或解除归属） | ✅ |
| `PUT /api/auth/users/:id/role` | ❌ | ❌ | ✅（管理员和普通用户） |

### 模型连通性测试

| 接口 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| `POST /api/test/chat` | ✅ | ✅ | ✅ |
| `POST /api/test/messages` | ✅ | ✅ | ✅ |

### 系统设置（规划中）

| 功能 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| 全局系统配置 | ❌ | ❌ | ✅ |
| 自定义 OAuth / OIDC | ❌ | ❌ | ✅ |

---

## 前端路由可见性

| 页面 | 普通用户 | 管理员 | Root |
|------|:--:|:--:|:--:|
| 模型列表 | 本团队只读 | 本团队 | 全部 |
| Provider / 路由 / 团队管理 | ❌ | ✅ | ✅ |
| 日志 / 会话 | 仅自己 | 本团队 | 全部 |
| 统计面板 | 仅自己 | 本团队 | 全部 |
| API Key 管理 | 仅自己 | 仅自己 | 仅自己 |
| 用户管理 | ❌ | 本团队 | 全部 |

---

## 实现要点

1. `users` 表新增 `role` 字段（INT，默认 3）
2. 认证中间件解析角色并注入 context
3. 后端校验管理权限，并在用户、模型和路由的写操作中检查目标归属。
4. 空用户表初始化需要配置 `BOOTSTRAP_ROOT_PASSWORD`，创建 Root 后可移除此配置。
5. 前端侧边栏和路由根据角色动态渲染。
