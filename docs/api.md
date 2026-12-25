# API 参考

除 `/api/admin/login`、`/api/admin/logout` 外，`/api/admin/*` 接口需要合法管理员会话 Cookie；未登录返回 401。写操作校验 `Origin` 与 Host 一致。后台页面与接口响应（含 401/403）带 `Cache-Control: no-store`。全站所有响应统一带 `X-Robots-Tag: noindex, nofollow`。

**首次登录强制改密**：仅当 `data/admin.json` 不存在且初始密码显式来自 `ADMIN_PASSWORD` / `ADMIN_PASSWORD_HASH` 时，`POST /api/admin/login` 与 `GET /api/admin/session` 的响应包含 `"mustChangePassword":true`；改密前除 `/api/admin/session`、`/api/admin/password`、`/api/admin/logout` 外的管理 API 一律返回 `403 {"ok":false,"error":"请先修改初始管理密码","code":"password_change_required"}`。改密成功后 `mustChangePassword` 变为 `false` 并写入 `data/admin.json`。若初始密码是启动随机生成并打印到日志的（未配置 `ADMIN_PASSWORD`/`ADMIN_PASSWORD_HASH`；每次启动重新生成，直到在后台改密写入 `data/admin.json`），`mustChangePassword` 为 `false`，可直接进入后台。

## 页面路由

| 路径 | 说明 |
|---|---|
| `/`、`/index.html` | 首页欢迎页（`data/content/home.html` 可覆盖；否则按所选 `home-templates/*` 模板渲染） |
| `/resume.html` | 当前展示简历（全新部署预置示例简历；无展示简历时回落 `data/content/resume.html` / 旧 `data/content/index.html` / 内嵌简历模板） |
| `/portfolio.html`、`/certs.html`、`/guestbook.html` | 作品集 / 证书 / 留言板（可被 `data/content/` 覆盖） |
| `/kb.html` | 知识库（内置数据驱动页面，始终优先于 `data/content/kb.html`） |
| `/about.html` | 关于项目（开发者 / 开源署名；内容随版本写死在 `web/about.html`，不可被 `data/content/` 覆盖；侧栏底部固定入口） |
| `/admin/`、`/admin/login.html` | 管理后台 / 登录页（不可被 `content/` 覆盖） |
| `/admin/setup.html` | 首次登录强制改密页（显式配置了初始密码且无 `data/admin.json` 时，登录/进入后台会跳到这里） |
| `/assets/*`、`/media/avatars/{name}` | 静态资源、上传头像 |

## 公开 API

| 方法/路径 | 说明 |
|---|---|
| `GET /api/site` | 公开配置（含派生 `avatarUrl` / `badgeText`） |
| `GET /resume-file` | 取当前展示的简历文件 |
| `GET /api/cert/access` | 证书下载开关与管理人联系方式 |
| `GET /api/certs` | 证书公开数据（隐藏项不返回；只含带水印预览地址） |
| `GET /cert-preview/{id}` | 证书带水印缩小预览（仅未隐藏项，JPEG） |
| `GET /cert-file/{id}` | 证书原件下载（需下载开启且持有效 `dl_auth` 授权） |
| `GET /api/portfolio` | 作品集公开数据（`{intro, links, items}`，隐藏项不返回） |
| `GET /api/kb`、`GET /kb-files/{docId}/{name}` | 知识库公开快照（分类 + 未隐藏文档）与文件类文档原文件 |
| `GET /api/guestbook`、`GET /api/guestbook/challenge`、`POST /api/guestbook` | 留言板公开内容、一次性验证码、提交留言 |
| `GET /portfolio-files/{stored}` | 作品文件（仅未隐藏项；`?dl=1` 附件下载） |
| `GET /media/home/{name}` | 首页照片（文件名唯一，`Cache-Control: public, max-age=31536000, immutable`） |
| `POST /api/download/verify` | 校验下载口令，下发 `dl_auth` Cookie（同 IP 15 分钟 5 次失败限流） |
| `GET /api/download/status` | 当前是否已授权及口令名 |

## 管理 API

### 会话与设置

| 方法/路径 | 说明 |
|---|---|
| `POST /api/admin/login` | 登录；成功返回 `{ok:true, mustChangePassword:bool}`（随机生成的初始密码为 `false`；显式配置的初始密码首次登录为 `true`） |
| `POST /api/admin/logout` | 清当前浏览器 Cookie（无状态令牌无法吊销已复制的旧 Cookie） |
| `GET /api/admin/session` | 会话校验：`{authenticated:true, mustChangePassword:bool}` |
| `GET /api/admin/settings` | 读取完整配置 |
| `PUT /api/admin/settings/general` | 保存站点信息（称呼、标题、头像等） |
| `PUT /api/admin/settings/modules` | 保存默认模块 + Dock 接入 + 打印文件名 |
| `POST /api/admin/avatar` | 上传头像图片（≤2MB，PNG/JPEG/WebP） |
| `POST /api/admin/password` | 修改管理密码：`{current,new}`；新密码 8–128 位且不能与当前密码相同；成功后递增会话 epoch（所有旧 Cookie 立即 401）并清除 `mustChangePassword` |

### 简历与模板

| 方法/路径 | 说明 |
|---|---|
| `/api/admin/resumes*` | 简历上传 / 列表 / 预览 / 设为展示 / 重命名 / 更新 / 删除 / 版本恢复 |
| `/api/admin/resume-templates*` | 模板列表 / 上传 / 隐藏恢复 |

### 作品集

| 方法/路径 | 说明 |
|---|---|
| `GET /api/admin/portfolio` | 读取完整作品集（含隐藏项；`saved` 表示是否已保存过） |
| `PUT /api/admin/portfolio` | 保存页面说明、更多作品链接（`links[]`）+ 条目元数据（标题/描述/标签/隐藏/顺序；按 id 对齐） |
| `POST /api/admin/portfolio/upload` | multipart `file` 上传作品（可选 `title`）；自动创建条目 |
| `POST /api/admin/portfolio/{id}/replace` | multipart `file` 替换该作品文件 |
| `POST /api/admin/portfolio/{id}/cover` | multipart `file` 上传/替换封面（图片 ≤10 MB） |
| `DELETE /api/admin/portfolio/{id}/cover` | 移除封面 |
| `GET /api/admin/portfolio/{id}/cover` | 管理端读取封面（隐藏项也可） |
| `DELETE /api/admin/portfolio/{id}` | 删除作品及文件（含封面） |
| `GET /api/admin/portfolio/{id}/file` | 管理端读取文件（隐藏项也可） |

> 注：创建下载密码未传 `ttlHours` 时默认有效期 24 小时（`ttlHours: 0` 表示永不过期）；密码不可与已有口令重复（含已过期），避免下载统计归属歧义。下载统计对同一文件+口令 10 秒内的重复 download 请求合并为一条。

### 证书

| 方法/路径 | 说明 |
|---|---|
| `GET /api/admin/certs` | 读取全部证书（含隐藏项） |
| `PUT /api/admin/certs` | 保存证书元数据 / 显示隐藏 / 顺序（按 id 对齐；移除的条目连同原件与预览删除） |
| `POST /api/admin/certs/upload` | multipart `file` 上传证书图片（JPG/PNG/GIF）或 PDF（≤15 MB；可选 `title`/`type`（证书类型标签，≤20 字）/`issuer`/`date`/`desc`） |
| `POST /api/admin/certs/{id}/replace` | multipart `file` 替换证书图片或 PDF（图片自动重建预览；PDF 需再上传预览） |
| `POST /api/admin/certs/{id}/versions/{ver}/restore` | 把历史版本恢复为当前文件（当前文件转为新的历史版本，最多保留 10 个） |
| `GET /api/admin/cert-watermark` | 读取水印设置（`enabled` + `text` 模板） |
| `POST /api/admin/cert-watermark/font` | multipart `file` 上传水印字体（TTF / OTF 单文件 ≤30 MB，服务端解析校验通过后生效）并立即重建全部预览图；`certs.json` 记录 `watermark.font`/`fontName` |
| `POST /api/admin/cert-watermark/font/select` | 切换内置字体：body `{ "id": "sans" \| "serif" \| "kai" }`，立即重建全部预览图；若原先是上传的自定义字体会被移除 |
| `GET /api/admin/cert-watermark/font/file` | 读取字体二进制：`?id=sans\|serif\|kai` 指定内置字体，`?default=1` 取默认内置字体，不带参数取当前水印字体；供水印字体预览用浏览器 FontFace 渲染 |
| `DELETE /api/admin/cert-watermark/font` | 清除自定义字体，恢复内置 Noto Sans SC 子集字体并重建预览 |
| `PUT /api/admin/cert-watermark` | 保存水印设置（`text` ≤80 字，默认「仅供预览，他用无效」；支持 `{owner}` / `{site}` / `{date}` 变量；参数 `opacity` 5–80、`size` 8–48、`angle` -60–60、`gap` 60–400、`showStripes` 斜纹开关） |
| `POST /api/admin/certs/{id}/preview` | multipart `file` 上传预览图（JPEG/PNG；PDF 由管理端 PDF.js 渲染所选页后回传，服务端压成带水印预览）；可选 `page` 指定该图对应的 PDF 页码（1–999，写入 `certs.json` 的 `previewPage` 并在后台接口返回；不传保持原值；替换/恢复为新 PDF 后重置为首页） |
| `DELETE /api/admin/certs/{id}` | 删除证书记录、原件与预览 |
| `GET /api/admin/certs/{id}/file` | 管理端读取原件（`?dl=1` 附件下载） |
| `GET /api/admin/certs/{id}/preview` | 管理端读取带水印预览 |

### 证书下载控制

| 方法/路径 | 说明 |
|---|---|
| `GET /api/admin/cert-access`、`PUT /api/admin/cert-access` | 下载开关与联系方式（全新部署默认 `downloadEnabled:false`） |
| `POST /api/admin/cert-access/keys` | 新建下载口令（未传 `ttlHours` 默认 24 小时；与已有口令重复会被拒绝） |
| `PUT /api/admin/cert-access/keys/{id}`、`DELETE /api/admin/cert-access/keys/{id}` | 更新 / 删除口令（后台界面只提供删除后重新生成） |
| `GET /api/admin/download-stats`、`GET /api/admin/download-stats/export`、`DELETE /api/admin/download-stats` | 查看（`?limit=10/20/30`）/ 导出全部 CSV / 清空下载统计 |

### 首页与主题模板

| 方法/路径 | 说明 |
|---|---|
| `GET /api/admin/home`、`PUT /api/admin/home` | 读取 / 保存首页欢迎页配置（模板、欢迎语、照片、联系方式、社交平台） |
| `POST /api/admin/home/photo`、`DELETE /api/admin/home/photo` | 上传 / 移除首页照片 |
| `POST /api/admin/home-templates/upload`、`DELETE /api/admin/home-templates/{id}`、`GET /api/admin/home-templates/{id}/preview` | 上传 / 删除 / 预览自定义首页模板 |

### AI 设置

| 方法/路径 | 说明 |
|---|---|
| `GET /api/admin/ai-config`、`PUT /api/admin/ai-config` | 读取 / 保存 AI 设置 |
| `POST /api/admin/ai-test` | 测试连接（返回模型/延迟/回复/usage） |
| `POST /api/admin/ai-chat` | 简历编辑器 AI 对话（诊断/润色/精简/自由对话） |

## 安全约束（实现不变量）

- 管理密码只存 PBKDF2 哈希；会话为 HMAC-SHA256 签名 Cookie（HttpOnly、SameSite=Lax、HTTPS 自动 Secure），默认 12h
- 会话令牌格式 `v2.<epoch>.<exp>.<nonce>.<sig>`；`epoch` 随 `data/admin.json` 持久化，改密码时递增，旧令牌立即失效（重启后仍然失效）；登出只清本地 Cookie，无法吊销已复制的无状态令牌
- 全站响应头 `X-Robots-Tag: noindex, nofollow`（`ServeHTTP` 统一设置）
- 登录失败限流：同 IP 15 分钟 5 次 → 锁 15 分钟（429）；客户端 IP 默认只认 `RemoteAddr`，反代后面需设 `SITE_TRUST_PROXY=true`（默认 `false`，避免伪造 `CF-Connecting-IP` / `X-Forwarded-For` 绕过限流）
- 首次部署未配置 `ADMIN_PASSWORD` / `ADMIN_PASSWORD_HASH` 时，每次启动随机生成初始密码并打印到日志（在后台改密写入 `data/admin.json` 前每次启动都会换新密码），可直接登录不强制改密；显式配置初始密码时首次登录强制改密，且任何改密都拒绝新密码等于当前密码（服务端校验）
- 证书下载端点必须先在服务端调用 `downloadAuthorized(r)`；口令只存哈希
- 下载统计不记录原始 IP；CSV 导出对公式注入字符做前置 `'` 转义

## 知识库 API

| 接口 | 说明 |
| --- | --- |
| `GET /api/kb` | 公开快照：`{ok,saved,categories,docs[]}`，仅未隐藏文档；Markdown 文档 `docs[].html` 为服务端渲染结果；文件文档带 `kind:"file"`、`file:{stored,orig,size,ext}` 与 `fileUrl`（`html` 为空）；`plain` 供前端搜索；按置顶/更新时间排序 |
| `GET /kb-files/{docId}/{name}` | 公开附件（仅未隐藏文档；图片/PDF/文本 inline，其余 attachment） |
| `GET /api/admin/kb` | 后台列表：分类 + 文档元数据（含隐藏项） |
| `PUT /api/admin/kb/categories` | 保存分类顺序与名称：`{categories:[{id?,name}]}`；删除的分类下文档自动置为未分类 |
| `GET /api/admin/kb/docs/{id}` | 读取文档元数据 + Markdown 正文 |
| `GET /api/admin/kb/docs/{id}/file` | 后台读取文件类文档的原文件（含隐藏文档；默认 inline 预览，`?dl=1` 附件下载；需登录） |
| `POST /api/admin/kb/docs` | 新建：`{title,categoryId,summary,tags[],hidden,pinned,markdown}` |
| `PUT /api/admin/kb/docs/{id}` | 部分更新（仅传需要改的字段；标题/分类/摘要/标签/正文变更时刷新 `updatedAt`） |
| `DELETE /api/admin/kb/docs/{id}` | 删除文档并清理正文与附件目录 |
| `POST /api/admin/kb/preview` | Markdown 渲染预览：`{markdown}` → `{html}` |
| `POST /api/admin/kb/upload` | 上传附件（multipart：`docId` + `file`，≤20 MB）→ `{url,name}`；需文档已存在 |
| `POST /api/admin/kb/upload-docs` | 批量上传已有文档（multipart：`categoryId` + 多个 `files`，单文件 ≤20 MB，最多 20 个）：`.md` 生成 Markdown 文档；`.txt/.csv/.json/.pdf/.docx/.xlsx/.xlsm/.pptx/图片` 生成文件文档；返回 `{ok,created,errors[],categories,docs}` |

后台接口均需管理员登录（未登录 401）。

## 留言板 API

| 接口 | 说明 |
| --- | --- |
| `GET /api/guestbook` | 公开内容：`{ok,settings:{enabled,intro},items:[{id,nick,content,createdAt,reply,repliedAt,pinned}]}`，仅返回已通过留言（无 IP 哈希/状态） |
| `GET /api/guestbook/challenge` | 获取一次性算术验证码 `{ok,id,a,b}`（10 分钟过期，答后作废，`Cache-Control: no-store`） |
| `POST /api/guestbook` | 提交留言：`{nick,content,ts,website,captchaId,captchaAnswer}`；`ts` 为页面加载毫秒时间戳，`website` 为蜜罐字段（必须为空）；根据 `requireApproval` 返回 `pending:true` 或直接公开；30 秒冷却/每小时上限返回 429 |
| `GET /api/admin/guestbook` | 后台列表：`{ok,saved,settings,items[],counts:{total,pending,approved,hidden}}` |
| `PUT /api/admin/guestbook/settings` | 保存设置（部分字段）：`{enabled?,requireApproval?,intro?}` |
| `PUT /api/admin/guestbook/{id}` | 更新单条：`{status?:"approved"|"pending"|"hidden", reply?, pinned?}` |
| `DELETE /api/admin/guestbook/{id}` | 删除留言 |
| `POST /api/admin/guestbook/approve-pending` | 全部待审核留言设为已通过 |
| `GET /api/admin/guestbook/export` | 导出 CSV（UTF-8 BOM：时间/昵称/状态/置顶/内容/回复/回复时间/IP哈希） |

后台接口需管理员登录；公开提交会校验同源 Origin（存在时）。成功提交后同 IP 30 秒内再次提交返回 429。
