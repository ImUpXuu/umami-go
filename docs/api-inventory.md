# Umami v3.5.0 API 全量清单（兼容性合同）

来源：`~/workspace/projects/umami`（v3.5.0, commit dbb8d60）逐一通读 `src/app/**/route.ts`，
并用 `public/openapi.json`（141 路径 / 186 操作）交叉核对 security 声明。
统计：**211 个「方法+路径」操作** = in-scope 194 + 保留桩 2 + out-of-scope 10 + MCP（可选）4 + 前端专用 1。

- 规划正文：`~/workspace/notes/umami-go-plan.md`
- 路径为**对外路径**：`src/app/(compat)/compat/api/**` 经 `next.config.ts:236-243` rewrite 以 `/api/reports/*` 暴露
- 鉴权列取自 OpenAPI `security`；`未进 OpenAPI` = 该路由不在生成文档内（OPTIONS / `/p` / `/q` / MCP / compat legacy）
- 范围：`in` 实现；`in（保留桩）` 只回固定响应；`**out**` 排除（会话重放 / 热图）；`可选`（MCP）；`前端专用`

#### 采集：数据摄入（2）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| POST | `/api/batch` | 公开 | in |  | `api/batch/route.ts` |
| POST | `/api/send` | 公开 | in |  | `api/send/route.ts` |

#### 采集：像素 / 短链跳转（2）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/p/{slug}` | 未进 OpenAPI | in |  | `(collect)/p/[slug]/route.ts` |
| GET | `/q/{slug}` | 未进 OpenAPI | in |  | `(collect)/q/[slug]/route.ts` |

#### 采集：录制（排除）（2）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| OPTIONS | `/api/record` | 未进 OpenAPI | **out** | CORS 预检 204 | `api/record/route.ts` |
| POST | `/api/record` | 公开 | **out** | rrweb / 热图写入，整体排除 | `api/record/route.ts` |

#### 系统：heartbeat / telemetry（2）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/heartbeat` | 公开 | in |  | `api/heartbeat/route.ts` |
| GET | `/api/scripts/telemetry` | 公开 | in |  | `api/scripts/telemetry/route.ts` |

#### 认证：登录 / SSO / 订阅（5）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| POST | `/api/auth/login` | 公开 | in |  | `api/auth/login/route.ts` |
| POST | `/api/auth/logout` | bearer | in |  | `api/auth/logout/route.ts` |
| POST | `/api/auth/sso` | bearer | in |  | `api/auth/sso/route.ts` |
| GET | `/api/auth/subscription` | bearer / share | in |  | `api/auth/subscription/route.ts` |
| POST | `/api/auth/verify` | bearer | in |  | `api/auth/verify/route.ts` |

#### 认证：2FA（6）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| POST | `/api/2fa/disable` | bearer | in |  | `api/2fa/disable/route.ts` |
| POST | `/api/2fa/setup/cancel` | bearer | in |  | `api/2fa/setup/cancel/route.ts` |
| POST | `/api/2fa/setup/confirm` | bearer | in |  | `api/2fa/setup/confirm/route.ts` |
| POST | `/api/2fa/setup/initiate` | bearer | in |  | `api/2fa/setup/initiate/route.ts` |
| GET | `/api/2fa/status` | bearer | in |  | `api/2fa/status/route.ts` |
| POST | `/api/2fa/verify` | 公开 | in |  | `api/2fa/verify/route.ts` |

#### 账户：me（7）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/me` | bearer | in |  | `api/me/route.ts` |
| GET | `/api/me/api-keys` | bearer | in |  | `api/me/api-keys/route.ts` |
| POST | `/api/me/api-keys` | bearer | in |  | `api/me/api-keys/route.ts` |
| DELETE | `/api/me/api-keys/{keyId}` | bearer | in |  | `api/me/api-keys/[keyId]/route.ts` |
| POST | `/api/me/password` | bearer | in |  | `api/me/password/route.ts` |
| GET | `/api/me/teams` | bearer | in |  | `api/me/teams/route.ts` |
| GET | `/api/me/websites` | bearer | in |  | `api/me/websites/route.ts` |

#### 用户：users（6）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| POST | `/api/users` | bearer | in |  | `api/users/route.ts` |
| DELETE | `/api/users/{userId}` | bearer | in |  | `api/users/[userId]/route.ts` |
| GET | `/api/users/{userId}` | bearer / share | in |  | `api/users/[userId]/route.ts` |
| POST | `/api/users/{userId}` | bearer | in |  | `api/users/[userId]/route.ts` |
| GET | `/api/users/{userId}/teams` | bearer | in |  | `api/users/[userId]/teams/route.ts` |
| GET | `/api/users/{userId}/websites` | bearer | in |  | `api/users/[userId]/websites/route.ts` |

#### 团队：teams（15）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/teams` | bearer | in |  | `api/teams/route.ts` |
| POST | `/api/teams` | bearer | in |  | `api/teams/route.ts` |
| POST | `/api/teams/join` | bearer | in |  | `api/teams/join/route.ts` |
| DELETE | `/api/teams/{teamId}` | bearer | in |  | `api/teams/[teamId]/route.ts` |
| GET | `/api/teams/{teamId}` | bearer / share | in |  | `api/teams/[teamId]/route.ts` |
| POST | `/api/teams/{teamId}` | bearer | in |  | `api/teams/[teamId]/route.ts` |
| GET | `/api/teams/{teamId}/boards` | bearer / share | in |  | `api/teams/[teamId]/boards/route.ts` |
| GET | `/api/teams/{teamId}/links` | bearer / share | in |  | `api/teams/[teamId]/links/route.ts` |
| GET | `/api/teams/{teamId}/pixels` | bearer / share | in |  | `api/teams/[teamId]/pixels/route.ts` |
| GET | `/api/teams/{teamId}/users` | bearer / share | in |  | `api/teams/[teamId]/users/route.ts` |
| POST | `/api/teams/{teamId}/users` | bearer | in |  | `api/teams/[teamId]/users/route.ts` |
| DELETE | `/api/teams/{teamId}/users/{userId}` | bearer | in |  | `api/teams/[teamId]/users/[userId]/route.ts` |
| GET | `/api/teams/{teamId}/users/{userId}` | bearer | in |  | `api/teams/[teamId]/users/[userId]/route.ts` |
| POST | `/api/teams/{teamId}/users/{userId}` | bearer | in |  | `api/teams/[teamId]/users/[userId]/route.ts` |
| GET | `/api/teams/{teamId}/websites` | bearer / share | in |  | `api/teams/[teamId]/websites/route.ts` |

#### 管理：admin（8）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| POST | `/api/admin/2fa/global` | bearer | in |  | `api/admin/2fa/global/route.ts` |
| GET | `/api/admin/teams` | bearer / share | in |  | `api/admin/teams/route.ts` |
| POST | `/api/admin/teams/{teamId}/2fa` | bearer | in |  | `api/admin/teams/[teamId]/2fa/route.ts` |
| GET | `/api/admin/users` | bearer / share | in |  | `api/admin/users/route.ts` |
| DELETE | `/api/admin/users/{userId}/2fa` | bearer | in |  | `api/admin/users/[userId]/2fa/route.ts` |
| GET | `/api/admin/users/{userId}/2fa` | bearer | in |  | `api/admin/users/[userId]/2fa/route.ts` |
| POST | `/api/admin/users/{userId}/2fa` | bearer | in |  | `api/admin/users/[userId]/2fa/route.ts` |
| GET | `/api/admin/websites` | bearer / share | in |  | `api/admin/websites/route.ts` |

#### 网站：列表 / 迷你图（3）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/websites` | bearer | in |  | `api/websites/route.ts` |
| POST | `/api/websites` | bearer | in |  | `api/websites/route.ts` |
| GET | `/api/websites/charts` | bearer / share | in |  | `api/websites/charts/route.ts` |

#### 网站：核心分析（27）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| DELETE | `/api/websites/{websiteId}` | bearer | in |  | `api/websites/[websiteId]/route.ts` |
| GET | `/api/websites/{websiteId}` | bearer / share | in |  | `api/websites/[websiteId]/route.ts` |
| POST | `/api/websites/{websiteId}` | bearer | in |  | `api/websites/[websiteId]/route.ts` |
| GET | `/api/websites/{websiteId}/active` | bearer / share | in |  | `api/websites/[websiteId]/active/route.ts` |
| GET | `/api/websites/{websiteId}/attribution` | bearer / share | in |  | `api/websites/[websiteId]/attribution/route.ts` |
| GET | `/api/websites/{websiteId}/breakdown` | bearer / share | in |  | `api/websites/[websiteId]/breakdown/route.ts` |
| GET | `/api/websites/{websiteId}/daterange` | bearer / share | in |  | `api/websites/[websiteId]/daterange/route.ts` |
| GET | `/api/websites/{websiteId}/events` | bearer / share | in |  | `api/websites/[websiteId]/events/route.ts` |
| GET | `/api/websites/{websiteId}/events/series` | bearer / share | in |  | `api/websites/[websiteId]/events/series/route.ts` |
| GET | `/api/websites/{websiteId}/events/stats` | bearer / share | in |  | `api/websites/[websiteId]/events/stats/route.ts` |
| GET | `/api/websites/{websiteId}/export` | bearer / share | in |  | `api/websites/[websiteId]/export/route.ts` |
| GET | `/api/websites/{websiteId}/journeys` | bearer / share | in |  | `api/websites/[websiteId]/journeys/route.ts` |
| GET | `/api/websites/{websiteId}/metrics` | bearer / share | in |  | `api/websites/[websiteId]/metrics/route.ts` |
| GET | `/api/websites/{websiteId}/metrics/expanded` | bearer / share | in |  | `api/websites/[websiteId]/metrics/expanded/route.ts` |
| GET | `/api/websites/{websiteId}/pageviews` | bearer / share | in |  | `api/websites/[websiteId]/pageviews/route.ts` |
| GET | `/api/websites/{websiteId}/performance/chart` | bearer / share | in |  | `api/websites/[websiteId]/performance/chart/route.ts` |
| GET | `/api/websites/{websiteId}/performance/metrics` | bearer / share | in |  | `api/websites/[websiteId]/performance/metrics/route.ts` |
| GET | `/api/websites/{websiteId}/performance/stats` | bearer / share | in |  | `api/websites/[websiteId]/performance/stats/route.ts` |
| POST | `/api/websites/{websiteId}/reset` | bearer | in |  | `api/websites/[websiteId]/reset/route.ts` |
| GET | `/api/websites/{websiteId}/retention` | bearer / share | in |  | `api/websites/[websiteId]/retention/route.ts` |
| GET | `/api/websites/{websiteId}/revenue/chart` | bearer / share | in |  | `api/websites/[websiteId]/revenue/chart/route.ts` |
| GET | `/api/websites/{websiteId}/revenue/metrics` | bearer / share | in |  | `api/websites/[websiteId]/revenue/metrics/route.ts` |
| GET | `/api/websites/{websiteId}/revenue/stats` | bearer / share | in |  | `api/websites/[websiteId]/revenue/stats/route.ts` |
| GET | `/api/websites/{websiteId}/stats` | bearer / share | in |  | `api/websites/[websiteId]/stats/route.ts` |
| POST | `/api/websites/{websiteId}/transfer` | bearer | in |  | `api/websites/[websiteId]/transfer/route.ts` |
| GET | `/api/websites/{websiteId}/utm/metrics` | bearer / share | in |  | `api/websites/[websiteId]/utm/metrics/route.ts` |
| GET | `/api/websites/{websiteId}/values` | bearer / share | in |  | `api/websites/[websiteId]/values/route.ts` |

#### 网站：realtime（1）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/realtime/{websiteId}` | bearer / share | in |  | `api/realtime/[websiteId]/route.ts` |

#### 网站：sessions（8）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/websites/{websiteId}/revenue/sessions` | bearer / share | in |  | `api/websites/[websiteId]/revenue/sessions/route.ts` |
| GET | `/api/websites/{websiteId}/sessions` | bearer / share | in |  | `api/websites/[websiteId]/sessions/route.ts` |
| GET | `/api/websites/{websiteId}/sessions/stats` | bearer / share | in |  | `api/websites/[websiteId]/sessions/stats/route.ts` |
| GET | `/api/websites/{websiteId}/sessions/weekly` | bearer / share | in |  | `api/websites/[websiteId]/sessions/weekly/route.ts` |
| DELETE | `/api/websites/{websiteId}/sessions/{sessionId}` | bearer | in |  | `api/websites/[websiteId]/sessions/[sessionId]/route.ts` |
| GET | `/api/websites/{websiteId}/sessions/{sessionId}` | bearer / share | in |  | `api/websites/[websiteId]/sessions/[sessionId]/route.ts` |
| GET | `/api/websites/{websiteId}/sessions/{sessionId}/activity` | bearer / share | in |  | `api/websites/[websiteId]/sessions/[sessionId]/activity/route.ts` |
| GET | `/api/websites/{websiteId}/sessions/{sessionId}/properties` | bearer / share | in |  | `api/websites/[websiteId]/sessions/[sessionId]/properties/route.ts` |

#### 网站：事件/会话属性（22）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/websites/{websiteId}/event-data` | bearer / share | in |  | `api/websites/[websiteId]/event-data/route.ts` |
| GET | `/api/websites/{websiteId}/event-data-pivot` | bearer / share | in |  | `api/websites/[websiteId]/event-data-pivot/route.ts` |
| GET | `/api/websites/{websiteId}/event-data-pivot/array-series` | bearer / share | in |  | `api/websites/[websiteId]/event-data-pivot/array-series/route.ts` |
| GET | `/api/websites/{websiteId}/event-data-pivot/date-series` | bearer / share | in |  | `api/websites/[websiteId]/event-data-pivot/date-series/route.ts` |
| GET | `/api/websites/{websiteId}/event-data-pivot/numeric-series` | bearer / share | in |  | `api/websites/[websiteId]/event-data-pivot/numeric-series/route.ts` |
| GET | `/api/websites/{websiteId}/event-data-pivot/numeric-stats` | bearer / share | in |  | `api/websites/[websiteId]/event-data-pivot/numeric-stats/route.ts` |
| GET | `/api/websites/{websiteId}/event-data-pivot/property-series` | bearer / share | in |  | `api/websites/[websiteId]/event-data-pivot/property-series/route.ts` |
| GET | `/api/websites/{websiteId}/event-data/events` | bearer / share | in |  | `api/websites/[websiteId]/event-data/events/route.ts` |
| GET | `/api/websites/{websiteId}/event-data/fields` | bearer / share | in |  | `api/websites/[websiteId]/event-data/fields/route.ts` |
| GET | `/api/websites/{websiteId}/event-data/properties` | bearer / share | in |  | `api/websites/[websiteId]/event-data/properties/route.ts` |
| GET | `/api/websites/{websiteId}/event-data/stats` | bearer / share | in |  | `api/websites/[websiteId]/event-data/stats/route.ts` |
| GET | `/api/websites/{websiteId}/event-data/values` | bearer / share | in |  | `api/websites/[websiteId]/event-data/values/route.ts` |
| GET | `/api/websites/{websiteId}/event-data/{eventId}` | bearer / share | in |  | `api/websites/[websiteId]/event-data/[eventId]/route.ts` |
| GET | `/api/websites/{websiteId}/session-data-pivot` | bearer / share | in |  | `api/websites/[websiteId]/session-data-pivot/route.ts` |
| GET | `/api/websites/{websiteId}/session-data/array-series` | bearer / share | in |  | `api/websites/[websiteId]/session-data/array-series/route.ts` |
| GET | `/api/websites/{websiteId}/session-data/date-series` | bearer / share | in |  | `api/websites/[websiteId]/session-data/date-series/route.ts` |
| GET | `/api/websites/{websiteId}/session-data/numeric-series` | bearer / share | in |  | `api/websites/[websiteId]/session-data/numeric-series/route.ts` |
| GET | `/api/websites/{websiteId}/session-data/numeric-stats` | bearer / share | in |  | `api/websites/[websiteId]/session-data/numeric-stats/route.ts` |
| GET | `/api/websites/{websiteId}/session-data/properties` | bearer / share | in |  | `api/websites/[websiteId]/session-data/properties/route.ts` |
| GET | `/api/websites/{websiteId}/session-data/property-series` | bearer / share | in |  | `api/websites/[websiteId]/session-data/property-series/route.ts` |
| GET | `/api/websites/{websiteId}/session-data/stats` | bearer / share | in |  | `api/websites/[websiteId]/session-data/stats/route.ts` |
| GET | `/api/websites/{websiteId}/session-data/values` | bearer / share | in |  | `api/websites/[websiteId]/session-data/values/route.ts` |

#### 网站：错误追踪（8）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/websites/{websiteId}/errors` | bearer | in |  | `api/websites/[websiteId]/errors/route.ts` |
| GET | `/api/websites/{websiteId}/errors/stats` | bearer | in |  | `api/websites/[websiteId]/errors/stats/route.ts` |
| GET | `/api/websites/{websiteId}/errors/values` | bearer | in |  | `api/websites/[websiteId]/errors/values/route.ts` |
| GET | `/api/websites/{websiteId}/errors/{issueId}` | bearer | in |  | `api/websites/[websiteId]/errors/[issueId]/route.ts` |
| PATCH | `/api/websites/{websiteId}/errors/{issueId}` | bearer | in |  | `api/websites/[websiteId]/errors/[issueId]/route.ts` |
| GET | `/api/websites/{websiteId}/errors/{issueId}/events` | bearer | in |  | `api/websites/[websiteId]/errors/[issueId]/events/route.ts` |
| GET | `/api/websites/{websiteId}/errors/{issueId}/events/{eventId}` | bearer | in |  | `api/websites/[websiteId]/errors/[issueId]/events/[eventId]/route.ts` |
| GET | `/api/websites/{websiteId}/errors/{issueId}/values` | bearer | in |  | `api/websites/[websiteId]/errors/[issueId]/values/route.ts` |

#### 网站：漏斗 / 目标（14）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/websites/{websiteId}/funnels` | bearer / share | in |  | `api/websites/[websiteId]/funnels/route.ts` |
| POST | `/api/websites/{websiteId}/funnels` | bearer | in |  | `api/websites/[websiteId]/funnels/route.ts` |
| GET | `/api/websites/{websiteId}/funnels/stats` | bearer / share | in |  | `api/websites/[websiteId]/funnels/stats/route.ts` |
| DELETE | `/api/websites/{websiteId}/funnels/{funnelId}` | bearer | in |  | `api/websites/[websiteId]/funnels/[funnelId]/route.ts` |
| GET | `/api/websites/{websiteId}/funnels/{funnelId}` | bearer / share | in |  | `api/websites/[websiteId]/funnels/[funnelId]/route.ts` |
| POST | `/api/websites/{websiteId}/funnels/{funnelId}` | bearer | in |  | `api/websites/[websiteId]/funnels/[funnelId]/route.ts` |
| GET | `/api/websites/{websiteId}/funnels/{funnelId}/stats` | bearer / share | in |  | `api/websites/[websiteId]/funnels/[funnelId]/stats/route.ts` |
| GET | `/api/websites/{websiteId}/goals` | bearer / share | in |  | `api/websites/[websiteId]/goals/route.ts` |
| POST | `/api/websites/{websiteId}/goals` | bearer | in |  | `api/websites/[websiteId]/goals/route.ts` |
| GET | `/api/websites/{websiteId}/goals/stats` | bearer / share | in |  | `api/websites/[websiteId]/goals/stats/route.ts` |
| DELETE | `/api/websites/{websiteId}/goals/{goalId}` | bearer | in |  | `api/websites/[websiteId]/goals/[goalId]/route.ts` |
| GET | `/api/websites/{websiteId}/goals/{goalId}` | bearer / share | in |  | `api/websites/[websiteId]/goals/[goalId]/route.ts` |
| POST | `/api/websites/{websiteId}/goals/{goalId}` | bearer | in |  | `api/websites/[websiteId]/goals/[goalId]/route.ts` |
| GET | `/api/websites/{websiteId}/goals/{goalId}/stats` | bearer / share | in |  | `api/websites/[websiteId]/goals/[goalId]/stats/route.ts` |

#### 网站：分群（5）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/websites/{websiteId}/segments` | bearer / share | in |  | `api/websites/[websiteId]/segments/route.ts` |
| POST | `/api/websites/{websiteId}/segments` | bearer | in |  | `api/websites/[websiteId]/segments/route.ts` |
| DELETE | `/api/websites/{websiteId}/segments/{segmentId}` | bearer | in |  | `api/websites/[websiteId]/segments/[segmentId]/route.ts` |
| GET | `/api/websites/{websiteId}/segments/{segmentId}` | bearer / share | in |  | `api/websites/[websiteId]/segments/[segmentId]/route.ts` |
| POST | `/api/websites/{websiteId}/segments/{segmentId}` | bearer | in |  | `api/websites/[websiteId]/segments/[segmentId]/route.ts` |

#### 网站：标注（5）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/websites/{websiteId}/annotations` | bearer / share | in |  | `api/websites/[websiteId]/annotations/route.ts` |
| POST | `/api/websites/{websiteId}/annotations` | bearer | in |  | `api/websites/[websiteId]/annotations/route.ts` |
| DELETE | `/api/websites/{websiteId}/annotations/{annotationId}` | bearer | in |  | `api/websites/[websiteId]/annotations/[annotationId]/route.ts` |
| GET | `/api/websites/{websiteId}/annotations/{annotationId}` | bearer / share | in |  | `api/websites/[websiteId]/annotations/[annotationId]/route.ts` |
| POST | `/api/websites/{websiteId}/annotations/{annotationId}` | bearer | in |  | `api/websites/[websiteId]/annotations/[annotationId]/route.ts` |

#### 网站：分享列表（2）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/websites/{websiteId}/shares` | bearer / share | in |  | `api/websites/[websiteId]/shares/route.ts` |
| POST | `/api/websites/{websiteId}/shares` | bearer | in |  | `api/websites/[websiteId]/shares/route.ts` |

#### 分享：share（5）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| POST | `/api/share` | bearer | in |  | `api/share/route.ts` |
| DELETE | `/api/share/id/{shareId}` | bearer | in |  | `api/share/id/[shareId]/route.ts` |
| GET | `/api/share/id/{shareId}` | bearer / share | in |  | `api/share/id/[shareId]/route.ts` |
| POST | `/api/share/id/{shareId}` | bearer | in |  | `api/share/id/[shareId]/route.ts` |
| GET | `/api/share/{slug}` | 公开 | in |  | `api/share/[slug]/route.ts` |

#### 短链：links（8）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/links` | bearer | in |  | `api/links/route.ts` |
| POST | `/api/links` | bearer | in |  | `api/links/route.ts` |
| GET | `/api/links/charts` | bearer / share | in |  | `api/links/charts/route.ts` |
| DELETE | `/api/links/{linkId}` | bearer | in |  | `api/links/[linkId]/route.ts` |
| GET | `/api/links/{linkId}` | bearer / share | in |  | `api/links/[linkId]/route.ts` |
| POST | `/api/links/{linkId}` | bearer | in |  | `api/links/[linkId]/route.ts` |
| GET | `/api/links/{linkId}/shares` | bearer / share | in |  | `api/links/[linkId]/shares/route.ts` |
| POST | `/api/links/{linkId}/shares` | bearer | in |  | `api/links/[linkId]/shares/route.ts` |

#### 像素：pixels（8）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/pixels` | bearer | in |  | `api/pixels/route.ts` |
| POST | `/api/pixels` | bearer | in |  | `api/pixels/route.ts` |
| GET | `/api/pixels/charts` | bearer / share | in |  | `api/pixels/charts/route.ts` |
| DELETE | `/api/pixels/{pixelId}` | bearer | in |  | `api/pixels/[pixelId]/route.ts` |
| GET | `/api/pixels/{pixelId}` | bearer / share | in |  | `api/pixels/[pixelId]/route.ts` |
| POST | `/api/pixels/{pixelId}` | bearer | in |  | `api/pixels/[pixelId]/route.ts` |
| GET | `/api/pixels/{pixelId}/shares` | bearer / share | in |  | `api/pixels/[pixelId]/shares/route.ts` |
| POST | `/api/pixels/{pixelId}/shares` | bearer | in |  | `api/pixels/[pixelId]/shares/route.ts` |

#### 看板：boards（8）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/boards` | bearer | in |  | `api/boards/route.ts` |
| POST | `/api/boards` | bearer / share | in |  | `api/boards/route.ts` |
| DELETE | `/api/boards/{boardId}` | bearer | in |  | `api/boards/[boardId]/route.ts` |
| GET | `/api/boards/{boardId}` | bearer / share | in |  | `api/boards/[boardId]/route.ts` |
| POST | `/api/boards/{boardId}` | bearer / share | in |  | `api/boards/[boardId]/route.ts` |
| POST | `/api/boards/{boardId}/clone` | bearer / share | in |  | `api/boards/[boardId]/clone/route.ts` |
| GET | `/api/boards/{boardId}/shares` | bearer / share | in |  | `api/boards/[boardId]/shares/route.ts` |
| POST | `/api/boards/{boardId}/shares` | bearer | in |  | `api/boards/[boardId]/shares/route.ts` |

#### 仪表盘：dashboard（2）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/dashboard` | bearer | in |  | `api/dashboard/route.ts` |
| POST | `/api/dashboard` | bearer | in |  | `api/dashboard/route.ts` |

#### 网站：重放 / 热图（排除）（9）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/websites/{websiteId}/heatmaps` | bearer | **out** | 热图聚合，排除 | `api/websites/[websiteId]/heatmaps/route.ts` |
| GET | `/api/websites/{websiteId}/recorder` | 公开 | in（保留桩） | 必须返回 `{enabled:false}`：recorder.js 与上游测试依赖 | `api/websites/[websiteId]/recorder/route.ts` |
| OPTIONS | `/api/websites/{websiteId}/recorder` | 未进 OpenAPI | in（保留桩） | CORS 预检 204 | `api/websites/[websiteId]/recorder/route.ts` |
| GET | `/api/websites/{websiteId}/replays` | bearer / share | **out** |  | `api/websites/[websiteId]/replays/route.ts` |
| GET | `/api/websites/{websiteId}/replays/saved` | bearer / share | **out** |  | `api/websites/[websiteId]/replays/saved/route.ts` |
| GET | `/api/websites/{websiteId}/replays/saved/{replayId}` | bearer / share | **out** |  | `api/websites/[websiteId]/replays/saved/[replayId]/route.ts` |
| POST | `/api/websites/{websiteId}/replays/saved/{replayId}` | bearer | **out** |  | `api/websites/[websiteId]/replays/saved/[replayId]/route.ts` |
| GET | `/api/websites/{websiteId}/replays/{replayId}` | bearer / share | **out** |  | `api/websites/[websiteId]/replays/[replayId]/route.ts` |
| GET | `/api/websites/{websiteId}/sessions/{sessionId}/replays` | bearer / share | **out** | 会话详情“重放”标签用 | `api/websites/[websiteId]/sessions/[sessionId]/replays/route.ts` |

#### compat：旧版报表（legacy）（16）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/api/reports` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/route.ts` |
| POST | `/api/reports` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/route.ts` |
| POST | `/api/reports/attribution` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/attribution/route.ts` |
| POST | `/api/reports/breakdown` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/breakdown/route.ts` |
| POST | `/api/reports/funnel` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/funnel/route.ts` |
| POST | `/api/reports/goal` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/goal/route.ts` |
| POST | `/api/reports/heatmap` | 未进 OpenAPI | **out** | 热图 legacy 包装，排除；经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/heatmap/route.ts` |
| POST | `/api/reports/journey` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/journey/route.ts` |
| POST | `/api/reports/performance` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/performance/route.ts` |
| POST | `/api/reports/retention` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/retention/route.ts` |
| POST | `/api/reports/revenue` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/revenue/route.ts` |
| POST | `/api/reports/utm` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/utm/route.ts` |
| DELETE | `/api/reports/{reportId}` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/[reportId]/route.ts` |
| GET | `/api/reports/{reportId}` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/[reportId]/route.ts` |
| POST | `/api/reports/{reportId}` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/reports/[reportId]/route.ts` |
| GET | `/api/websites/{websiteId}/reports` | 未进 OpenAPI | in | 经 next.config rewrite 由 /api/reports/* 暴露 | `(compat)/compat/api/websites/[websiteId]/reports/route.ts` |

#### MCP（可选）（4）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| DELETE | `/mcp` | 未进 OpenAPI | 可选 |  | `mcp/route.ts` |
| GET | `/mcp` | 未进 OpenAPI | 可选 |  | `mcp/route.ts` |
| OPTIONS | `/mcp` | 未进 OpenAPI | 可选 |  | `mcp/route.ts` |
| POST | `/mcp` | 未进 OpenAPI | 可选 |  | `mcp/route.ts` |

#### 前端专用（1）

| 方法 | 路径（对外） | 鉴权 | 范围 | 备注 | 源文件（src/app/…） |
|---|---|---|---|---|---|
| GET | `/.well-known/vercel/flags` | 未进 OpenAPI | 前端专用 |  | `.well-known/vercel/flags/route.ts` |
