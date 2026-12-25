# 贡献指南

## 开始

```bash
go test ./...
ADMIN_PASSWORD=dev-password SITE_DATA=./data go run ./cmd/site
# http://127.0.0.1:8080/；首次登录按提示修改初始密码
```

环境要求与完整开发步骤见 [docs/dev.md](docs/dev.md)。

## 分支与提交

- 外部贡献走 fork → 特性分支 → Pull Request；维护者日常在 `dev` 开发，验收后合入 `main`
- 提交信息建议 Conventional Commits：`feat(scope): ...` / `fix(scope): ...` / `docs: ...`
- 一个 PR 只做一件事；改代码**同一次提交**更新对应文档与 `CHANGELOG.md` 的 `Unreleased` 段

## 提交前检查

```bash
gofmt -l .          # 应为空
go vet ./...
go test ./...
```

- 前端在 `web/`，无构建链；vendor 库放 `web/assets/vendor/`，必须带许可文本并更新 `SHA256SUMS`
- 不提交 `data/`、`.env`、真实简历/证书；示例数据保持脱敏（如「张三」）

## 报告问题

- 普通 bug / 建议：开 issue（用模板）
- 安全漏洞：按 [SECURITY.md](SECURITY.md) 私下报告，不要开公开 issue
