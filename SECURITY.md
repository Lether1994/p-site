# 安全策略

## 支持范围

只维护 `main`（及当前最新 tag）；`dev` 为开发分支，不保证安全修复。

## 报告漏洞

- **不要**在公开 issue 里贴漏洞细节、密钥或用户数据
- 优先用 GitHub 仓库的 **Private vulnerability reporting**（Security → Report a vulnerability）
- 或通过仓库主页公布的联系方式联系维护者，标题注明 `[security]`
- 请附：影响的版本/commit、复现步骤、期望与实际、可能的修复方向
- 收到后尽力在 7 天内确认；修复前请勿公开细节

## 范围外

- 需要物理接触设备、依赖社会工程学、或测试他人部署实例的报告
- 已公开的依赖漏洞（交给 Dependabot / 上游）；但欢迎提醒升级

## 部署方注意

- 全新部署未设 `ADMIN_PASSWORD` / `ADMIN_PASSWORD_HASH` 时，每次启动会随机生成初始密码并打印到日志（在后台改密写入 `data/admin.json` 前每次重启都会换新密码），可直接登录（不强制改密；日志即凭据，登录后请尽快修改密码）；若自行设初始 `ADMIN_PASSWORD`（或 `ADMIN_PASSWORD_HASH`），首次登录会被强制要求修改（且不能与初始密码相同）后才能进入后台；改密后写入 `data/admin.json`（权限 0600）；建议同时设置 ≥32 字符的 `SESSION_SECRET`
- 不要提交或公开 `data/` 目录（含 `session.key`、`admin.json`、`ai-config.json`、真实简历/证书与下载口令哈希）
- 通过 HTTPS 反向代理暴露，不要直接公网裸奔 8080 端口
- 忘记管理密码时按 [docs/configuration.md](docs/configuration.md#忘记管理密码怎么处理) 重置：移走 `data/admin.json`（先备份）、删除 `data/session.key` 或更换 `SESSION_SECRET` 后重启，再用 `.env` 的初始密码（或启动日志里的随机初始密码）登录，按需修改密码（随机密码每次重启会换新，需从 `docker compose logs site` 重新查看）
- 若部署在反向代理（Nginx / Caddy / Cloudflare 等）后面，请设 `SITE_TRUST_PROXY=true`（仅当反代会覆盖 `X-Forwarded-For` / `CF-Connecting-IP`）；直连部署保持默认 `false`
