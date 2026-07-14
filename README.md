# 短链接服务

一个依赖很少、可自托管的短链服务：管理员输入长链接，服务返回随机短链接；访问短链接时返回 `302 Found` 跳转。一个实例可同时承载多个短域名，并可把推广码加密绑定在短链服务端。服务使用 Go、SQLite WAL、Docker Compose 和 Caddy 自动 HTTPS。

## 已实现能力

- 7 位密码学随机 Base62 短码，数据库唯一约束和最多 10 次碰撞重试；
- 同一“短域名 + 长链接 + 推广码”重复提交时返回原短链；
- 多短域名隔离：链接只能在创建时指定的域名下访问，把路径复制到其他域名会返回 `404`；
- 推广码不出现在公开短链接中；跳转时生成 AES-256-GCM 加密的 `promotion_token`，篡改后无法通过验证；
- 只接受 `http://`、`https://`，拒绝无主机名、带用户名密码或超过 8192 字节的 URL；
- Bearer Token 保护创建接口；
- `/admin` 管理页面；
- `302` 跳转及 `Cache-Control: no-store`；
- SQLite WAL、完整同步和 5 秒锁等待；
- `/healthz`、`/readyz`、结构化 JSON 日志、HTTP 超时和优雅停机；
- SQLite `VACUUM INTO` 一致性备份；
- Docker 自动重启和 Caddy 自动申请、续期 HTTPS 证书。

## 一、最快的本地运行方式

要求 Go 1.26.5 或更高版本；1.26.5 包含本服务使用到的标准库安全修复。

```bash
git clone <你的仓库地址> shortlink
cd shortlink

export ADMIN_TOKEN="$(openssl rand -hex 32)"
export BASE_URL="http://127.0.0.1:8080"
export PUBLIC_BASE_URLS="$BASE_URL"
export LISTEN_ADDR="127.0.0.1:8080"
export DATABASE_PATH="./data/shortlink.db"
export PROMOTION_KEY="$(openssl rand -hex 32)"
export PROMOTION_VERIFY_TOKEN="$(openssl rand -hex 32)"

go run ./cmd/shortlink
```

打开管理页面：

```text
http://127.0.0.1:8080/admin
```

创建短链：

```bash
curl -i -X POST http://127.0.0.1:8080/api/v1/links \
  -H "Authorization: Bearer ${ADMIN_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://example.com/a/very/long/link?q=1","promotion_code":"channel-42"}'
```

第一次创建返回 `201 Created`，同一组域名、URL 和推广码再次创建返回 `200 OK` 和同一个短码：

```json
{
  "code": "aB7xK2q",
  "target_url": "https://example.com/a/very/long/link?q=1",
  "short_url": "http://127.0.0.1:8080/aB7xK2q",
  "promotion_code": "channel-42",
  "created_at": "2026-07-14T00:00:00Z"
}
```

运行端到端冒烟测试：

```bash
BASE_URL=http://127.0.0.1:8080 \
ADMIN_TOKEN="$ADMIN_TOKEN" \
TARGET_URL='https://example.com/a/very/long/link?q=1' \
./scripts/smoke.sh
```

## 二、公网稳定部署

### 1. 准备条件

- 一台带固定公网 IP 的 Linux VPS；
- 一个或多个短域名/子域名，例如 `s.example.com`、`go.example.com`；
- 每个域名的 `A` 记录都指向 VPS IPv4；
- 只有服务器确实配置并可公网访问 IPv6 时才添加 `AAAA`；
- TCP 80、TCP 443 和 UDP 443 对公网开放；
- Docker Engine 和 Docker Compose 插件；
- 服务器系统时间同步正常。

Caddy 需要从公网完成 ACME 校验。DNS 还没生效、80/443 被防火墙拦截或域名指错服务器时，HTTPS 证书无法签发。

### 2. 创建配置

```bash
cp .env.example .env
TOKEN="$(openssl rand -hex 32)"
PROMOTION_KEY="$(openssl rand -hex 32)"
VERIFY_TOKEN="$(openssl rand -hex 32)"
```

编辑 `.env`：

```dotenv
BASE_URL=https://s.example.com
PUBLIC_BASE_URLS="https://s.example.com, https://go.example.com"
ADMIN_TOKEN=把上面生成的64位十六进制TOKEN放这里
PROMOTION_KEY=把上面生成的64位十六进制PROMOTION_KEY放这里
PROMOTION_VERIFY_TOKEN=把上面生成的64位十六进制VERIFY_TOKEN放这里
```

限制配置文件权限：

```bash
chmod 600 .env
```

`.env` 已被 Git 忽略。不要把真实 Token 提交到仓库、聊天记录或 URL 参数中，也不要把包含真实环境变量展开结果的 `docker compose config` 输出粘贴到日志或工单。Compose 环境变量仍可被有 Docker/宿主机管理权限的人通过容器检查读取；这套部署模型把此类主机管理员视为可信，Caddy 容器本身不会接收三个秘密值。

### 3. 启动

```bash
sudo install -d -m 0750 -o 10001 -g 10001 backups
docker compose up -d --build
docker compose ps
docker compose logs --tail=100 app caddy
```

如果 Docker Hub 在当前网络持续返回 `502 Bad Gateway`，可通过已预留的构建参数临时使用镜像缓存；正常情况下无需设置：

```bash
BASE_REGISTRY=mirror.gcr.io/library docker compose build app
docker compose up -d
```

验证：

```bash
curl -fsS "https://s.example.com/readyz"

BASE_URL="https://s.example.com" \
ADMIN_TOKEN="$TOKEN" \
TARGET_URL='https://example.com/a/very/long/link?q=1' \
./scripts/smoke.sh
```

浏览器管理页面：

```text
https://s.example.com/admin
```

Compose 只把 Caddy 的 80/443 暴露给主机，Go 服务的 8080 仅在 Docker 内部网络开放。

## 三、配置项

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `LISTEN_ADDR` | `:8080` | Go 服务监听地址 |
| `BASE_URL` | `http://localhost:8080` | 返回给用户的短链根地址；生产必须和 HTTPS 域名一致，不能带路径、查询或片段 |
| `PUBLIC_BASE_URLS` | `BASE_URL` | 允许承载短链的完整根地址，多个值使用英文逗号加空格分隔（`, `），并且必须包含 `BASE_URL` |
| `DATABASE_PATH` | `./data/shortlink.db` | SQLite 数据库路径 |
| `ADMIN_TOKEN` | 无 | 必填，至少 32 个字符 |
| `PROMOTION_KEY` | 无 | 推广码加密密钥；启用推广功能时必填，必须是 64 位十六进制（32 字节） |
| `PROMOTION_VERIFY_TOKEN` | 无 | 下游服务调用验证接口的 Bearer Token；启用推广功能时必填，至少 32 个字符 |
| `TRUST_PROXY_HEADERS` | `false` | 只有位于可信反向代理后时才设为 `true` |

所有公开根地址会规范化为小写主机名并移除默认的 `:80`/`:443`。同一个 Host 不能同时配置成 HTTP 和 HTTPS；服务按 Host 做域名绑定，遇到冲突会拒绝启动，而不是静默覆盖。

## 四、域名功能链接与隐藏推广码

创建指定域名的推广链接：

```bash
curl -i -X POST https://s.example.com/api/v1/links \
  -H "Authorization: Bearer ${ADMIN_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "url":"https://app.example.com/register",
    "domain":"go.example.com",
    "promotion_code":"channel-42"
  }'
```

返回的公开地址形如 `https://go.example.com/aB7xK2q`，里面没有 `channel-42`。访问时服务跳到：

```text
https://app.example.com/register?promotion_token=<加密令牌>
```

目标 URL 原有查询字符串会按原始字节顺序保留，服务只在片段 `#fragment` 前追加推广参数，不会用查询解析器重排签名参数、重复键、`;` 或 `%20`。为避免同名参数歧义，创建时如果目标 URL 已包含 `promotion_token`（包括编码或分号分隔形式），请求会被拒绝。

下游注册/下载/活动等对应功能的后端收到 `promotion_token` 后，调用验证接口；不要在浏览器前端保存 `PROMOTION_VERIFY_TOKEN`：

```bash
curl -sS -X POST https://s.example.com/api/v1/promotions/verify \
  -H "Authorization: Bearer ${PROMOTION_VERIFY_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "token":"<promotion_token>",
    "target_url":"https://app.example.com/register"
  }'
```

验证成功返回 `promotion_code`、`link_code` 和 `target_url`。令牌已与短码、推广码、目标 URL 绑定；用户修改令牌或拿到另一个功能中使用时，验证会失败。推广码只有管理员创建接口和持有验证 Token 的业务后端能读取。

推广令牌用于证明“这是服务签发的合法推广映射”，默认长期有效、允许重复验证，不证明请求新鲜度，也不是一次性兑换券。若推广业务涉及现金奖励、优惠券、首单奖励或防刷，下游必须按用户/订单做幂等，并自行增加活动期限、撤销和风控规则。令牌会出现在目标 URL，因此目标业务的访问日志、分析系统和错误上报必须对 `promotion_token` 脱敏。

## 五、健康、日志和运行状态

```bash
curl -i https://s.example.com/healthz
curl -i https://s.example.com/readyz
docker compose ps
docker compose logs -f --tail=200 app caddy
```

- `/healthz` 只证明进程可以响应；
- `/readyz` 同时检查 SQLite；
- App 和 Caddy 都设置 `restart: unless-stopped`；
- App 收到 SIGTERM 后最多用 10 秒完成请求排空；Compose 提供 15 秒停止宽限；
- 日志不会记录 Authorization 头和管理员 Token。

## 六、备份

不要在应用运行时直接复制单个 `shortlink.db` 文件，因为已提交事务可能仍在 WAL 文件中。使用内置 `VACUUM INTO` 命令创建一致性快照：

```bash
sudo install -d -m 0750 -o 10001 -g 10001 backups
BACKUP="/backups/shortlink-$(date +%Y%m%d-%H%M%S).db"
docker compose exec app shortlink backup \
  --database /data/shortlink.db \
  --output "$BACKUP"
ls -lh backups/
```

`./backups` 映射到容器 `/backups`。备份完成后，应把文件同步到另一台主机或对象存储；只留在同一块磁盘上不能防范整机或磁盘故障。

容器固定使用 UID/GID `10001:10001`。上面的 `install` 命令确保 Linux 宿主机上的绑定目录可由非 root 容器写入；如果目录已经存在但备份提示 `permission denied`，重新检查 `ls -ld backups` 并修正所有者。

本地二进制备份：

```bash
./bin/shortlink backup \
  --database ./data/shortlink.db \
  --output "./backups/shortlink-$(date +%Y%m%d-%H%M%S).db"
```

## 七、恢复

先保留当前故障数据的副本，再停止应用：

```bash
docker compose stop app
docker compose run --rm --entrypoint sh app -c '
  rm -f /data/shortlink.db /data/shortlink.db-wal /data/shortlink.db-shm
  cp /backups/shortlink-YYYYMMDD-HHMMSS.db /data/shortlink.db
  chmod 600 /data/shortlink.db
'
docker compose up -d app
docker compose ps
curl -fsS "${BASE_URL}/readyz"
```

然后访问一个备份前已存在的短码，确认返回正确的 `302` 和 `Location`。恢复前必须确保备份文件来源可信并且不是空数据库。

## 八、升级和回滚

升级前先创建异机备份，然后：

```bash
docker compose build --pull app
docker compose up -d
docker compose ps
docker compose logs --tail=100 app caddy
```

本版本启动时会把旧 `links` 表自动迁移为多域名/推广码结构，并把旧记录一次性绑定到升级当时的 `BASE_URL`；后续修改默认域名不会让旧链接静默漂移。升级前仍必须先备份，并确保第一次升级启动仍使用旧服务当前对外的默认域名。若新镜像异常，可切回之前的 Git 提交或镜像标签并恢复升级前数据库，再执行 `docker compose up -d`。不要在未备份时删除 `shortlink_data`、`caddy_data` 或 `caddy_config` 卷。

## 九、常见故障

### Caddy 无法申请证书

检查：

```bash
dig +short A s.example.com
dig +short AAAA s.example.com
sudo ss -lntup | grep -E ':80|:443'
docker compose logs caddy
```

确保 A/AAAA 指向当前服务器、云安全组和本机防火墙都允许 80/443。错误的 AAAA 会导致部分 IPv6 用户无法访问。

### `/readyz` 返回 503

```bash
docker compose logs app
docker compose exec app ls -la /data
```

确认持久卷可写、磁盘空间充足。SQLite WAL 必须放在本机文件系统，不要把 `/data` 换成 NFS、SMB 等网络共享目录。

### 创建接口返回 401

确认请求头是：

```http
Authorization: Bearer <与 .env 完全一致的 ADMIN_TOKEN>
```

修改 `.env` 后执行 `docker compose up -d` 重新创建容器。

### 短链能创建但返回的域名错误

检查 `.env` 中的 `BASE_URL` 与 `PUBLIC_BASE_URLS`：默认地址必须包含在多域名列表中，且各地址不能带路径。修改后重新运行：

```bash
docker compose up -d
```

已有旧短码会继续在 `BASE_URL` 默认域名下解析；新短链只在创建时绑定的域名下解析。

## 十、安全与容量边界

- 创建 API 只依靠一个管理员 Token，适合个人或单团队，不是多租户权限系统；
- 目标 URL 不会被服务主动访问，因此创建链路不触发 SSRF；
- 本服务仍可能被管理员创建为恶意跳转，管理员需要自行控制目标内容；
- SQLite 方案适合低写入、读多写少的个人和中小规模短链；
- 当前是单 VPS、单应用、单磁盘架构，不具备多节点无单点高可用；
- Docker 自动重启、Caddy 自动 TLS 和异机备份能覆盖常见进程、证书和数据恢复问题，但不能消除整台服务器故障时的恢复时间；
- 如果未来需要两台以上应用实例、自动故障切换或跨地区服务，应迁移到 PostgreSQL/托管数据库，再把 Go 服务作为无状态副本部署。

## 十一、中国大陆访问说明

域名指向中国大陆服务器并公开提供网站服务时，通常需要完成 ICP 备案，并遵守云厂商接入要求。未备案时可选择中国香港、新加坡、日本等地区，但中国大陆跨境访问的延迟和丢包会受线路影响。若主要用户在中国大陆，应优先选择已备案的大陆云服务器或具有明确大陆优化线路的境外 VPS，并从目标运营商网络实际测试，而不是只看服务器所在地。

## 十二、开发验证

```bash
gofmt -w cmd internal
go test -race ./...
go vet ./...
go build -trimpath -o ./bin/shortlink ./cmd/shortlink
docker build -t shortlink:local .
BASE_URL=https://s.example.com \
PUBLIC_BASE_URLS='https://s.example.com, https://go.example.com' \
ADMIN_TOKEN="$(openssl rand -hex 32)" \
PROMOTION_KEY="$(openssl rand -hex 32)" \
PROMOTION_VERIFY_TOKEN="$(openssl rand -hex 32)" \
docker compose config
```

设计文档和实施计划位于：

- `docs/superpowers/specs/2026-07-14-short-link-service-design.md`
- `docs/superpowers/plans/2026-07-14-short-link-service.md`
