# P-site（个人站 Go 单容器）

![首页预览](docs/assets/screenshot-home.png)

一个 Go 单容器同时承载 **公开展示页** 与 **管理后台**：首页欢迎页、简历、作品集、证书、知识库、留言板全部在同一个二进制 / 容器里，数据落在 `data/` 卷。

设计目标是可脱敏、可复制：仓库里**不含任何个人信息**，站点身份、导航模块和页面内容都由使用者通过后台或 `data/` 卷配置，全新部署首次启动会自带示例内容方便直接试用。

## 功能概览

- **双模式**：展示模式 `/` 公开（`noindex`）；管理模式 `/admin/` 需密码登录（PBKDF2 哈希 + HMAC 会话 + 登录限流）
- **首页与主题模板**：首页是欢迎页（称呼、欢迎语、照片、默认联系方式、社交平台）；内置 7 套模板，可导入自定义 HTML；左侧导航与显示/隐藏在「通用设置 → 导航显示」统一管理（6 个默认模块 + Dock 外链）
- **简历**：上传 HTML/PDF/DOC/DOCX，可按内置 3 套模板或自定义模板新建；HTML 在线编辑 + 版本历史 + AI 助手；设为展示的简历在 `/resume.html` 展示；全新部署预置一份示例简历
- **作品集**：通用素材展示——图片 / 视频 / PDF / Word / Excel / PPT，自动封面与缩略图、在线预览（PDF.js / ooxml）、同页弹窗、下载、更多作品链接；全新部署预置示例文档、图片和演示文稿
- **证书**：服务端烧录水印预览（原件不公开）、多个命名下载口令（可设有效期；**全新部署默认关闭下载**）、下载统计与 CSV 导出
- **知识库**：左侧文件树 + 右侧预览；支持 Markdown 编辑、上传已有文档（PDF/Office/图片/文本）并在线预览；前后台共用文件树与预览组件；全新部署预置示例文档
- **留言板**：随机昵称、算术验证码 + 蜜罐 + 冷却防刷、先审后发、后台回复 / 置顶 / 分页 / 导出 CSV
- **关于项目**：侧栏底部「关于项目」独立页（`/about.html`）展示项目作者、源码仓库、许可证、版本、技术栈；项目信息随发布版本写死，任何访问者都能了解项目并找到源码，后台不提供编辑
- **AI 设置**：接入 OpenAI 兼容接口；简历编辑页自带 AI 助手（诊断 / 润色 / 精简 / 对话）

## 快速开始

### Docker 部署（推荐）

```bash
cp .env.example .env
docker compose up -d
# 打开 http://127.0.0.1:8080/
# 初始密码在启动日志中（未设置 ADMIN_PASSWORD 时随机生成；每次启动都会重新生成，直到在后台改密）：
docker compose logs site | grep "generated initial password"
```

默认使用 GHCR 发布镜像 `ghcr.io/lether1994/p-site:latest`，端口映射 `8080:8080`；数据保存在 `./data`（容器内 `/data`）。容器入口启动时会自动把挂载的 `./data` 权限交给非 root 的 `site` 用户，无需手动 `chown`（Docker Compose 在 Linux 上自动创建的目录默认属于 root，也能正常写入）。长期运行建议把 `compose.yaml` 的镜像 tag 固定到版本（如 `:v0.10.0`）。若拉取返回 401，请到 GitHub 仓库的 Packages 设置把该容器包可见性改为 Public。

<details>
<summary>本地从源码构建镜像</summary>

```bash
cp .env.example .env
docker compose -f compose.build.yaml up -d --build
```

</details>

### 本地运行（Go 1.27+）

```bash
go test ./...
ADMIN_PASSWORD=dev-password SITE_DATA=./data go run ./cmd/site
# 打开 http://127.0.0.1:8080/；首次登录按提示修改初始密码
```

- **初始密码**：`.env` 的 `ADMIN_PASSWORD` / `ADMIN_PASSWORD_HASH` 留空时，每次启动随机生成 16 位初始密码并打印在启动日志里（`docker compose logs site | grep "generated initial password"`；在后台改密写入 `data/admin.json` 前，容器每次重启都会换新密码），可直接登录使用（不强制改密；日志即凭据，登录后请尽快到「通用设置 → 密码设置」改成自己的密码）；如果自己设置了初始密码（`ADMIN_PASSWORD` 或 `ADMIN_PASSWORD_HASH`），全新部署首次登录会先跳到改密页修改（新密码不能与初始密码相同），改完写入 `data/admin.json` 后不再强制
- **忘记管理密码**：只能从宿主机数据卷重置（移走 `data/admin.json`、清理/更换会话密钥后重启），完整步骤见 [docs/configuration.md](docs/configuration.md#忘记管理密码怎么处理)
- 生成管理员密码哈希：`go run ./cmd/site hash-password`；也可用 Make：`make test` / `make run` / `make build` / `make docker-up`
- 首次启动自动写入示例内容（2 张示例证书、示例简历、作品集示例 PDF/图片/PPT、知识库示例文档）；全部可在后台删除或替换，删除对应 `data/*.json` 会重新生成
- 只有 `data/` 和 `.env` 是运行时数据，升级/重建容器不丢；仓库不提交任何个人数据

## 目录结构

```
cmd/site/        程序入口（含 hash-password 子命令）
internal/auth/   密码哈希、会话签名、登录限流
internal/server/ HTTP 路由、配置读写、各模块接口
web/             模板页面与静态资源（go:embed 进二进制）
configs/         配置示例（site.config.example.json）
Dockerfile       镜像构建（compose.build.yaml / CI 使用）
compose.yaml     部署配置（拉取 GHCR 发布镜像）
compose.build.yaml 本地源码构建配置
docs/            文档（见下方导航）
data/            运行时数据卷（不提交，启动后自动生成）
```

各目录职责与一次请求的处理流程见 [docs/architecture.md](docs/architecture.md)。

## 文档导航

| 文档 | 内容 |
|---|---|
| [docs/architecture.md](docs/architecture.md) | 架构不变量、目录职责、一次请求流程、以后再说的事 |
| [docs/dev.md](docs/dev.md) | 本地开发、测试、容器、分支与发布流程、文档规则 |
| [docs/configuration.md](docs/configuration.md) | 环境变量、`site.config.json`、`data/` 布局、后台安全设计 |
| [docs/modules.md](docs/modules.md) | 首页模板 / 简历 / 作品集 / 证书 / 知识库 / 留言板 / AI 模块细节 |
| [docs/api.md](docs/api.md) | 页面路由、公开 API、管理 API |
| [CHANGELOG.md](CHANGELOG.md) | 版本变更记录（Keep a Changelog + SemVer） |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 贡献流程、分支与提交、提交前检查 |
| [SECURITY.md](SECURITY.md) | 漏洞报告方式与部署方安全注意 |

## 作者

- **Lether1994** · [GitHub](https://github.com/Lether1994)

## 许可

[MIT](LICENSE)
