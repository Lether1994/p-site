# 架构备忘

> 当前路线走**轻**：单容器 Go + 静态资源 embed + `data/` 卷。
> 本页只记「现在已定的不变量」和「以后再说的事」，给维护与二次开发参考；不是设计文档，别往长里写。

## 目录结构与职责

```
cmd/site/main.go        入口：读环境变量 → 装载配置/管理员哈希/文件系统 → 启动 HTTP、优雅退出；hash-password 子命令
internal/auth/          纯逻辑：PBKDF2-SHA256 密码哈希、HMAC 签名会话、登录限流
internal/server/        路由与配置：server.go（HTTP/静态/HTML 重写）+ config.go（SiteConfig 读写/校验、admin.json）
web/embed.go            go:embed all:*（web/ 模板页面、assets、admin 界面打进二进制，包 web.FS）
web/                    模板自带资源（无个人数据）：通用页面（含 about.html 关于项目）、assets/site.css+nav.css、admin/{login,setup,index}.html
data/                   运行时数据卷（gitignored）：site.config.json、content/、session.key、admin.json、各模块 JSON/上传文件/预览缓存
configs/site.config.example.json / .env.example   示例配置
Dockerfile                                        单镜像构建（compose.build.yaml 本地构建 / CI 发布使用）
compose.yaml                                      部署配置（拉取 GHCR 发布镜像）
compose.build.yaml                                本地源码构建配置
```

**一次请求怎么走**（打开 `/`）：

1. 静态 handler：`index.html` 是首页欢迎页（`data/content/home.html` 覆盖层优先，否则按 `home.json` 选中的 `web/home-templates/*` 模板渲染）；`resume.html` 优先返回当前展示简历（无展示简历时回落 `data/content/resume.html`、旧 `data/content/index.html`、内嵌简历模板 `web/index.html`）；`kb.html` 始终用内置数据驱动页面；其他页面先查 `data/content/` 再回落内嵌模板；
2. 若返回的是 HTML 且是公开页：用当前配置重写 `<title>` 与 `<nav class="side-nav">`，注入 `/assets/nav.css` 与 `window.SITE_CONFIG`；
3. 统一加安全头（`X-Content-Type-Options: nosniff`、`X-Frame-Options: SAMEORIGIN`、`Referrer-Policy`、`X-Robots-Tag: noindex, nofollow`）；公开 HTML 与后台页面/接口一律 `Cache-Control: no-store`；
4. 后台接口在 `requireAuth` 后面：没有合法会话 Cookie 一律 401，写操作还校验 `Origin` 与 Host 一致。

## 已定的不变量

1. **形态**：一个 Go 二进制 + 一个 Docker 镜像；`web/` 经 `go:embed` 打进二进制；运行时数据全部在 `data/`（配置、内容、上传文件、密钥与各模块 JSON 索引，无数据库）。换机器 = 换二进制 + 拷 `data/`。
2. **配置与内容分离**：`data/site.config.json` 管身份/导航/模块开关；`data/content/` 是页面覆盖层；仓库不含个人数据，模板可直接复用。
3. **安全边界**：管理密码只存 PBKDF2 哈希；HMAC 签名会话 Cookie（HttpOnly，HTTPS 自动 Secure，改密码递增 epoch 吊销旧会话）；后台与 `/api/admin/*` 一律 `no-store` + 未登录 401；登录限流；`/admin/` 不可被 `content/` 覆盖；写操作校验 Origin。
4. **首次部署示例内容**：`cmd/site` 开启 `SeedSamples`，当 `data/` 缺少对应文件时自动写入示例证书（2 张）、示例简历（经典单页）、示例作品（PDF/图片/PPT）与知识库示例文档；删除对应 JSON 可重新播种，测试默认关闭。
5. **仓库与发布**：`main` 保持可发布；功能在分支验证后合入；版本号用 tag `vX.Y`；仓库不含 `data/`、`.env` 与个人数据。
6. **依赖策略**：默认零/少第三方依赖；前端库 vendor 进 `web/assets/vendor/` 并带 LICENSE 与 `SHA256SUMS`；**重依赖（office 转换、LibreOffice 等）不进主二进制、不进主镜像**，走可选服务或独立构建目标。
7. **模块边界**：一个功能一个目录（`internal/<feature>/`），公共逻辑留在 `internal/` 复用；不提前抽接口、不提前拆仓库。
8. **对外 PR**：外部 PR 在 fork 的特性分支提交，经评审与本地测试后合入开发分支；不重写主分支历史。

## 以后再说（已想过，先不做）

- **轻量版 / 重装版**：优先同一仓库 + `Dockerfile` 多 target（BuildKit 只构所需 stage）或 build tags；长期分叉再独立仓库，不直接复制仓库。
- **重模块**：Office 转换、外部模型服务等做成独立容器/接口或 build tag；是否独立成仓等真用上再定。
- **多租户 / 插件机制 / 扩展点**：没有真实需求不做。

## 判定原则

改它要动**数据迁移、部署路径、对外承诺**的 → 现在就定；
其余 → 等真实需求出现再定（现在定多半是空想）。

## 起手式（同类项目参考）

1. 建仓，`main` 保持可发布
2. 功能在分支/`dev` 开发，通过格式、静态检查与测试后合并
3. 版本用 tag `vX.Y` 标记；发布前确认仓库不含个人数据与密钥
