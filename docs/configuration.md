# 配置参考

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `SITE_ADDR` | `:8080` | 监听地址 |
| `SITE_DATA` | `./data`（容器内 `/data`） | 数据卷目录 |
| `SITE_WEB_DIR` | 空 | 设为磁盘目录时不用内嵌模板（开发热改） |
| `SITE_CONFIG` | `$SITE_DATA/site.config.json` | 站点配置文件 |
| `SITE_CONTENT_DIR` | `$SITE_DATA/content` | 用户内容覆盖目录 |
| `ADMIN_PASSWORD_HASH` / `ADMIN_PASSWORD` | 空 | 初始管理员密码（`data/admin.json` 存在时优先）；两者都留空时**每次启动随机生成 16 位初始密码并打印到日志**（在后台改密写入 `data/admin.json` 前每次重启都会换新密码；可直接登录，不强制改密；日志即凭据，登录后请尽快改密）。若显式设置了初始密码且还没有 `data/admin.json`，**首次登录强制先修改密码**（新密码不能与初始相同），改完写入 `data/admin.json` 后才解除限制 |
| `SESSION_SECRET` | 空 | ≥32 字符；空则自动生成并存 `session.key` |
| `SITE_TRUST_PROXY` | `false` | 是否信任 `CF-Connecting-IP` / `X-Forwarded-For` 作为客户端 IP（限流与留言 IP 哈希用）；**在 Nginx / Caddy / Cloudflare 等反向代理后面要设为 `true`**，直连部署保持 `false` 防止伪造请求头绕过限流 |
| `AI_ENABLED` / `AI_BASE_URL` / `AI_API_KEY` / `AI_MODEL` / `AI_MAX_TOKENS` | 空 | AI 设置首次默认值（`data/ai-config.json` 存在时以文件为准） |

## 站点配置（`data/site.config.json`，后台可改或手改）

```json
{
  "owner": "张三",
  "badge": "",
  "avatar": "",
  "title": "张三 · 个人主页",
  "tagline": "个人主页",
  "description": "",
  "printTitle": "张三-简历",
  "modules": [
    { "key": "home",      "label": "首页",   "href": "index.html",     "enabled": true },
    { "key": "resume",    "label": "简历",   "href": "resume.html",    "enabled": true },
    { "key": "portfolio", "label": "作品集", "href": "portfolio.html", "enabled": true },
    { "key": "certs",     "label": "证书",   "href": "certs.html",     "enabled": true },
    { "key": "kb",        "label": "知识库", "href": "kb.html",        "enabled": true },
    { "key": "guestbook", "label": "留言板", "href": "guestbook.html", "enabled": true }
  ],
  "dock": [
    { "id": "github", "label": "GitHub", "href": "https://github.com/Lether1994", "icon": "code", "enabled": true }
  ]
}
```

- 默认模块固定 6 个（首页/简历/作品集/证书/知识库/留言板），**名称与链接固定不可改**；后台「通用设置 → 导航显示」只控制显示/隐藏与顺序
- **Dock 接入**：外链模块排在内置模块之后，新窗口打开，最多 5 个；`href` 可为 http(s) 或站内路径；`icon` 取值 `globe/gamepad/book/link/code/music/video/image/cloud/mail/star/chat`（缺省 `globe`）；模板默认示例为 `GitHub` → `https://github.com/Lether1994`（code 图标），部署者可在后台修改或删除
- **头像**：`avatar` 空 → 文字徽标（`badge`，留空取称呼首字）；`preset:01`–`preset:10` → `/assets/avatars/avatarNN.svg`；`upload:<name>` → 后台上传图片（存 `data/uploads/avatars/`，经 `/media/avatars/<name>` 访问）
- **打印/PDF 文件名** `printTitle` 归简历模块，模块管理保存时一起提交
- 保存采用原子写（temp + rename），不重启生效

## 数据目录 `data/`（gitignored）

| 路径 | 内容 |
|---|---|
| `site.config.json` | 站点配置（身份/导航/模块开关） |
| `content/` | 页面覆盖层：放任意公开页面即可覆盖模板（如 `index.html`、`portfolio.html`）；**不能覆盖 `/admin/`** |
| `admin.json` | 管理密码哈希（0600，后台改密码后生成） |
| `session.key` | 自动生成的会话密钥（未设 `SESSION_SECRET` 时） |
| `ai-config.json` | AI 设置与 API Key（0600） |
| `home.json`、`uploads/home/`、`home-templates/` | 首页欢迎页配置、照片与自定义首页模板 |
| `portfolio.json` / `portfolio-files/` / `portfolio-preview/` | 作品集元数据、上传文件、Word/PPT 预览页缓存 |
| `kb.json`、`kb/docs/`、`kb/files/` | 知识库分类与文档元数据、Markdown 正文、上传文件 |
| `guestbook.json` | 留言板设置与留言（含审核/回复/置顶） |
| `certs.json` / `cert-files/` | 证书元数据（0600）与上传的证书扫描原件（按证书 id 命名） |
| `certs-preview/` | 服务端生成的证书带水印缩小预览/底图（可自动重建） |
| `certs-fonts/` | 自定义水印字体文件（TTF/OTF） |
| `download-access.json` | 证书下载口令的 PBKDF2 哈希与有效期 |
| `resumes/`、`resume-templates/`、`resume-preview/`、`uploads/` | 简历与版本、自定义简历模板、DOCX 预览页缓存、头像上传 |
| `stats/downloads.jsonl` | 下载统计（最多 2000 条，超出裁剪到 1500） |

**仓库里永不提交 `data/` 和 `.env`**（`.gitignore` 已覆盖）。

## 忘记管理密码怎么处理

本项目是单管理员、无邮箱找回，忘记密码时只能从**宿主机数据卷**重置，需要能访问部署目录 / 数据卷。

### Docker 部署（推荐）

```bash
cd <部署目录>                 # 含 compose.yaml 与 data/ 的目录

# 1. 先停容器，避免内存里还保留旧密码
docker compose stop

# 2. 备份并移走密码文件（保留备份，便于核对）
mv data/admin.json data/admin.json.bak

# 3. 让所有旧会话立即失效：
#    - 未设置 SESSION_SECRET 时：删掉自动生成的 session.key，重启后会重新生成
#    - 若设置了 SESSION_SECRET 环境变量：删 session.key 无效，请更换 .env 里的 SESSION_SECRET（≥32 字符）
rm -f data/session.key

# 4. 重新启动
docker compose start
```

重启后 `data/admin.json` 不存在，服务回落到 `.env` 的 `ADMIN_PASSWORD`；若 `.env` 也留空，则每次启动会**随机生成一个新的初始密码并打印到启动日志**（`docker compose logs site | grep "generated initial password"` 查；在后台改密写入 `data/admin.json` 前每次重启都会换新密码），可直接用它登录（不强制改密，登录后请尽快改密）。如果 `.env` 显式设置了 `ADMIN_PASSWORD`，登录后会先跳到 `/admin/setup.html` 强制改密（新密码不能与初始密码相同），改完写回新的 `data/admin.json`。

### 本地直接运行（`go run` / 二进制）

```bash
# 停掉正在运行的进程，然后：
mv data/admin.json data/admin.json.bak
rm -f data/session.key
ADMIN_PASSWORD=自定义初始密码 go run ./cmd/site    # 或直接执行二进制
```

重新打开后台，用 `ADMIN_PASSWORD` 登录并按提示改密即可。

### 其他情况与注意

- **还有另一个浏览器/设备保持登录**：可以在那个会话里到「通用设置 → 密码设置」直接改密码；改密后所有旧会话立即失效（会话 epoch 递增）。
- **不要只改 `.env` 的 `ADMIN_PASSWORD`**：`data/admin.json` 存在时优先级最高，改 `.env` 不生效，必须移走 `data/admin.json` 再重启。
- **为什么删 `admin.json` 后还要处理会话密钥**：新会话在 `admin.json` 不存在时 epoch 为 0，若沿用旧 `session.key`，重置前签发的旧 Cookie 可能在过期前仍能通过校验；删除 `session.key`（或更换 `SESSION_SECRET`）可立即吊销。
- **重置后记得确认新密码可用**：显式初始密码流程需在首次登录时改密；随机初始密码流程可直接登录后到「通用设置 → 密码设置」改成自己的密码（写回新的 `data/admin.json`）；备份的 `admin.json.bak` 里是旧哈希，不需要可删除，不要把它覆盖回来。
- 其他内容（站点配置、证书/作品/知识库/留言板数据、上传文件）都在 `data/` 的其他文件里，不受影响；重置的只是管理员密码。

## 管理后台安全设计

- 密码哈希来源优先级：`data/admin.json`（后台改密码后生成）→ `ADMIN_PASSWORD_HASH` → `ADMIN_PASSWORD`（启动时哈希）
- 会话：HMAC-SHA256 签名 Cookie `site_admin`（HttpOnly、SameSite=Lax；HTTPS 下自动 Secure），默认 12h；令牌为 `v2.<epoch>.<exp>.<nonce>.<sig>`，密钥来自 `SESSION_SECRET` 或自动生成到 `data/session.key`。**修改密码时会递增会话 epoch（与密码哈希一起持久化在 `data/admin.json`）**，所有旧 Cookie 立即失效（重启后依然失效）；登出只清当前浏览器 Cookie，无法吊销已被复制的无状态令牌（靠短 TTL + 改密码轮换缓解）
- 限流：同 IP 15 分钟内失败 5 次 → 锁 15 分钟（429）；默认只认 `RemoteAddr`，反代后面需设 `SITE_TRUST_PROXY=true`（否则所有访客共用反代 IP 的桶）
- 首次登录强制改密：`Config.AdminHashPath`（`data/admin.json`）不存在、且初始密码来自 `ADMIN_PASSWORD` / `ADMIN_PASSWORD_HASH`（不是启动随机生成）时生效；登录响应 `mustChangePassword:true`，除 `/api/admin/session`、`/api/admin/password`、`/api/admin/logout` 外的管理 API 一律返回 403 `code:"password_change_required"`；修改密码成功写入 `data/admin.json` 后解除。启动随机生成并打印的初始密码（未配置 ADMIN_PASSWORD/HASH；每次启动重新生成直到在后台改密）`mustChangePassword:false`，直接进入后台
- 修改密码：`POST /api/admin/password`，需当前密码 + 新密码 ≥8 位，写入 `data/admin.json`（0600）并立即生效（同时递增会话 epoch 吊销旧会话）
- 写操作校验 `Origin` 与 Host 一致；后台页面/接口 `Cache-Control: no-store`
