# 短链服务设计

日期：2026-07-14  
状态：已批准

> 现状说明：本文记录最初的单域名第一版设计。当前实现已经扩展为多短域名和加密推广归因；下列“多域名推广扩展”优先于本文中关于单域名、`target_url UNIQUE` 和只包含 `url` 的创建请求等旧描述。

## 多域名推广扩展

- `PUBLIC_BASE_URLS` 配置一个或多个允许承载短链的完整根地址，并必须包含默认 `BASE_URL`；
- 创建请求支持 `domain` 和 `promotion_code`，幂等键改为“公开根地址 + 目标 URL + 推广码”；
- 每条链接绑定公开根地址，`GET /{code}` 同时校验请求 Host，复制到其他短域名返回 404；
- 推广码只存储在 SQLite 和管理员创建响应中，不出现在公开短链接；
- 跳转时使用 AES-256-GCM 生成不透明 `promotion_token`，令牌只携带短码和推广码，避免长目标 URL 导致响应头膨胀；
- 下游业务后端通过独立 Bearer Token 调用 `POST /api/v1/promotions/verify`，服务解密令牌并用数据库中的短码、目标 URL 和推广码完成绑定校验；
- 目标 URL 的原始查询字符串不做解码/重编码；服务拒绝已有保留参数 `promotion_token`，再在 fragment 前直接追加加密令牌，避免签名参数、重复键和分号参数被重排或丢失；
- 公开根地址统一小写主机名、去默认端口，并拒绝同 Host 的多 scheme 冲突；
- 旧 SQLite 表在启动时事务迁移，并在第一次升级启动时把空域名字段一次性固化为当时的默认 `BASE_URL`；
- 当前数据库唯一约束为 `UNIQUE(public_base_url, target_url, promotion_code)`。
- 推广令牌是可重复验证的长期归因凭据，不承担一次性兑换、防重放或活动到期职责；奖励和订单场景由下游按用户/订单执行幂等、期限、撤销和日志脱敏。

## 1. 目标

在当前空仓库中实现一套可长期自托管的短链服务：管理员提交一个 HTTP/HTTPS 长链接，服务生成短链接；任何访问者打开短链接时，服务快速、可靠地跳转到原地址。交付内容同时包括本地运行、Docker 部署、域名 HTTPS、健康检查、备份恢复和验收步骤。

## 2. 范围

第一版只包含：

- 单管理员创建短链；
- 一个简洁的管理网页；
- 带 Bearer Token 鉴权的创建 API；
- 随机短码生成；
- 同一长链接幂等返回已有短链；
- 公开的 302 跳转；
- SQLite 持久化；
- 存活、就绪检查；
- Docker Compose 与 Caddy HTTPS 部署；
- 一致性备份、恢复、升级和故障排查说明。

第一版不实现账户、多租户、点击统计、二维码、广告页、自定义短码、链接过期、Redis、PostgreSQL 或多机集群。这些能力不影响当前“一个长链接生成短链接并稳定访问”的目标。

## 3. 架构

公网请求先到 Caddy。Caddy 自动申请和续期 TLS 证书、把 HTTP 重定向到 HTTPS，再把请求反向代理到仅在 Docker 内部网络监听的 Go 服务。Go 服务承担管理页面、创建 API、短码查询、302 跳转和健康检查。映射数据保存在本机 Docker 持久卷中的 SQLite 数据库。

技术选择：

- Go 1.26.5 单体服务，避免前后端分离和额外运行时，并包含当前标准库安全修复；
- `modernc.org/sqlite` 纯 Go 驱动，避免 CGO/GCC；
- SQLite WAL、`synchronous=FULL`、`busy_timeout=5000`；
- Docker Compose 管理服务生命周期；
- Caddy 自动 HTTPS，证书状态使用持久卷保存。

SQLite 数据文件必须位于当前主机的本地持久磁盘，不能放在 NFS 等网络文件系统。第一版为单实例部署；如果未来要求无单点高可用，再迁移到 PostgreSQL 和多个无状态 Go 实例。

## 4. HTTP 接口

### 4.1 管理页面

`GET /admin` 返回静态管理页面，包含长链接、管理 Token、提交按钮、结果展示和复制按钮。Token 只进入请求头并保存在浏览器 `sessionStorage`，不会作为 URL 参数发送。

### 4.2 创建短链

`POST /api/v1/links`

请求头：

```http
Authorization: Bearer <ADMIN_TOKEN>
Content-Type: application/json
```

请求体：

```json
{"url":"https://example.com/a/long/path"}
```

成功响应状态码为 `201 Created`；如果长链接已经存在，则返回 `200 OK`。响应包含 `code`、`target_url`、`short_url` 和 `created_at`。

错误状态：

- `400 Bad Request`：JSON、URL 或请求格式无效；
- `401 Unauthorized`：管理 Token 缺失或错误；
- `405 Method Not Allowed`：接口方法错误；
- `413 Request Entity Too Large`：请求体超过限制；
- `500 Internal Server Error`：数据库或内部错误。

所有 JSON 响应均设置明确的 `Content-Type`，错误正文不泄露数据库路径、SQL 或管理 Token。

### 4.3 短链跳转

`GET /{code}` 查询短码。命中时返回 `302 Found`，同时设置 `Location` 和 `Cache-Control: no-store`，避免客户端永久缓存目标；不存在时返回 `404 Not Found`。保留路径 `admin`、`api`、`healthz`、`readyz` 不参与短码匹配。

### 4.4 健康检查

- `GET /healthz`：进程存活时返回 200；
- `GET /readyz`：数据库可访问且查询成功时返回 200，否则返回 503。

健康接口不返回敏感配置。

## 5. URL 与短码规则

长链接在保存前去除首尾空白，只允许 `http` 和 `https`，必须含主机名，不允许 URL 用户名或密码，UTF-8 字节长度上限为 8192。服务不主动请求目标 URL，因此创建过程不会产生 SSRF。

短码使用 `crypto/rand` 和 Base62 字符集 `0-9a-zA-Z` 生成固定 7 位随机字符串。可用空间为 `62^7 = 3,521,614,606,208`。数据库唯一约束作为最终碰撞裁决；碰撞时最多重新生成 10 次，仍失败则返回内部错误。

不使用连续自增 ID 编码，避免短码易枚举；不使用截断哈希，避免碰撞处理和相同 URL 信息泄露问题。

## 6. 数据模型

```sql
CREATE TABLE IF NOT EXISTS links (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    code TEXT NOT NULL UNIQUE,
    target_url TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL
);
```

`code` 和 `target_url` 的唯一约束分别保证跳转查找和创建幂等性。第一版不在跳转请求中写点击计数，确保最重要的读取链路不被写锁和统计故障拖慢。

## 7. 配置与安全

运行配置来自环境变量：

- `LISTEN_ADDR`，默认 `:8080`；
- `BASE_URL`，本地默认 `http://localhost:8080`，生产必须为真实 HTTPS 域名，且不能带路径、查询参数或片段；
- `DATABASE_PATH`，默认 `./data/shortlink.db`；
- `ADMIN_TOKEN`，必填且至少 32 个字符；
- `TRUST_PROXY_HEADERS`，默认关闭，Docker/Caddy 部署时开启。

Token 使用恒定时间比较。生产配置通过 `.env` 注入，真实 `.env` 不进入 Git。应用限制请求体大小、设置 Header/读/写/空闲超时、记录结构化日志，并对 `SIGINT`/`SIGTERM` 执行有时限的优雅停机。日志不记录 Authorization 头或完整请求体。

## 8. 部署与稳定性

Docker Compose 包含 `app` 和 `caddy`：

- `app` 使用多阶段构建，数据库目录挂载到持久卷；
- `caddy` 只暴露 80/443，证书数据和配置持久化；
- 两个服务均设置 `restart: unless-stopped`；
- `app` 使用 `/readyz` 作为健康检查；
- Caddy 仅把流量转发到健康的应用容器。

公网部署要求域名 A/AAAA 记录正确指向服务器、80/443 可从公网访问、服务器时间准确、Caddy 数据目录可写且持久。没有可用 IPv6 时不发布错误的 AAAA 记录。

稳定性边界是单 VPS、单应用实例和本机 SQLite。进程崩溃由 Docker 自动拉起，TLS 由 Caddy 自动维护，数据通过持久卷和定期一致性备份保护。服务器或磁盘整体故障仍需依靠异机备份恢复，不宣称单机方案具备多节点高可用。

## 9. 备份与恢复

应用提供 `backup` 子命令，使用 SQLite `VACUUM INTO` 创建一致性数据库快照，避免直接复制 WAL 工作集导致数据缺失。备份文件应同步到另一台主机或对象存储。

恢复流程：停止应用、保留故障数据库副本、把已验证备份恢复到配置的数据路径、校验权限、启动服务，再分别检查 `/readyz`、创建接口和已有短链跳转。

## 10. 测试与验收

测试覆盖：

- URL 校验边界；
- 随机短码长度和字符集；
- 创建鉴权；
- 首次创建返回 201；
- 同一 URL 重复创建返回 200 和相同短码；
- 短码碰撞自动重试；
- 已有短码返回 302、正确 Location 和 no-store；
- 未知短码返回 404；
- 健康和就绪状态；
- 数据库重启后映射仍存在；
- 备份文件可打开且包含已有链接。

最终验收必须实际执行：格式化、静态检查、单元/集成测试、二进制构建、Docker 镜像构建、Compose 配置检查，以及真实的“创建短链 → 访问短链 → 收到 302 → Location 等于原长链接”端到端流程。公网 HTTPS 只能在提供真实域名和服务器后验证；本地交付必须验证相同的 HTTP 数据流和所有部署前置条件。
