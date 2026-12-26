# 开发指南

## 环境

- Go 1.27+（以 `go.mod` 声明为准）
- Docker（可选，用于构建/运行容器）
- 无需 Node 构建链：前端是静态资源，vendor 库直接放 `web/assets/vendor/`

## 本地开发

```bash
go test ./...
ADMIN_PASSWORD=dev-password SITE_DATA=./data go run ./cmd/site
# http://127.0.0.1:8080/
```

- 本地 `go run` 不读取 `.env`，通过环境变量配置（`SITE_DATA` 默认 `./data`）
- 开发热改模板：设 `SITE_WEB_DIR=./web`（不用 go:embed 里的副本）
- 管理员初始密码：优先 `ADMIN_PASSWORD_HASH`，其次 `ADMIN_PASSWORD`；两者都留空且没有 `data/admin.json` 时每次启动随机生成 16 位密码并打印到日志（在后台改密写入 `data/admin.json` 前每次重启都会换新密码；可直接登录，不强制改密；日志即凭据，登录后请尽快改密）。显式设置初始密码时首次登录强制改密（新密码不能与初始相同）
- 生成管理员密码哈希：`go run ./cmd/site hash-password`
- 全新 `data/` 首次启动会自动写入示例内容（证书 / 简历 / 作品集 / 知识库）；想重置示例删除对应 `data/*.json`（或清空 `data/`）；`internal/server` 测试默认 `SeedSamples=false`，需要时在 `Config` 显式开启
- 常用检查：`go vet ./...`、`go test ./...`；快捷命令见 `Makefile`（`make test` / `make run` / `make build` / `make docker-up`）

## 容器

### 使用发布镜像（部署）

```bash
cp .env.example .env
docker compose up -d
```

- 根目录 `compose.yaml` 使用 GHCR 发布镜像 `ghcr.io/lether1994/p-site:latest`（不写 `build:`），挂载 `./data:/data`，默认端口 `8080:8080`（容器内 `SITE_ADDR=:8080`）；本地定制可放 gitignored 的 `compose.override.yaml`
- 容器入口脚本以 root 启动时自动 `chown -R site:site` 处理挂载的数据目录，再降权到非 root 的 `site` 用户运行；Linux 上首次启动自动创建 `./data` 为 root 属主时无需手动改权限或加 `user:`
- 生产建议把镜像 tag 固定到版本（如 `:v0.11.0`）；首次推送后若拉取 401，把 GitHub Packages 中该容器包可见性设为 Public

### 本地从源码构建

```bash
cp .env.example .env
docker compose -f compose.build.yaml up -d --build
```

- `compose.build.yaml` 使用根目录 `Dockerfile`（`build: .`）构建本地镜像 `p-site:latest`
- 其他平台资产（K8s、Helm 等）以后可统一放 `deployments/`

### 镜像发布（GitHub Actions）

- `.github/workflows/docker.yaml`：推送 `v*` tag 时自动构建 `linux/amd64` + `linux/arm64` 并推送到 GHCR（tag：`vX.Y.Z`、`X.Y.Z`、`X.Y`、`latest`、`sha-xxxxxxx`）；推 `dev` 分支时构建开发镜像（tag：`dev`、`sha-xxxxxxx`，不更新 `latest`）；也可在 Actions 页面手动 `workflow_dispatch`
- 首次发布或 fork 后，到 GitHub 仓库/账号的 Packages 设置确认容器包可见性为 Public

## 分支与发布

- 主分支 `main` 保持可发布；功能在特性分支（或 `dev`）开发，验收后合入 `main`
- 版本号用 tag `vX.Y`
- 外部贡献：fork → 特性分支 → Pull Request
- 发布前确认 `gofmt -l .` 为空、`go vet ./...`、`go test ./...` 通过，且仓库不含个人数据或密钥

## 文档规则

- 实现细节文档放本仓库 `docs/`；策划/调研笔记不提交到仓库
- 改代码同 commit 更新文档；用户可见变化写进 `CHANGELOG.md`（Unreleased 段）
- 文件名小写 kebab；一个事实只写一处
- 新功能落地：代码 + 测试 + `docs/modules.md` / `docs/api.md` + `CHANGELOG.md`
