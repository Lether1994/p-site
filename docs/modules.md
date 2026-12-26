# 模块参考

## 统一导航、标题与打印按钮

- **导航栏由服务端统一生成**：所有公开 HTML 返回前，服务端把 `<nav class="side-nav">…</nav>` 整体替换为按 `modules` 配置渲染的导航（品牌、模块、当前高亮、「管理」入口），并注入 `/assets/nav.css` 与 `window.SITE_CONFIG`；各页面不再各自维护导航
- **页面标题由配置驱动**：首页 `<title>` = `title`；子页 = `模块名 · 称呼`（如 `作品集 · 张三`）
- **打印 / PDF 只在简历模块**：简历页右下角悬浮圆角按钮（`class="print-fab"`），其他模块没有；打印时按钮自动隐藏，打印文件名取 `printTitle`（经 `window.SITE_CONFIG` 传给页面脚本）

## 关于项目页（/about.html，发布版固定）

- **用途**：给任何访问者一个独立的项目信息页（`/about.html`），展示项目作者（开发者 / 开源署名）、项目标语与描述、源码仓库、许可证、版本、技术栈、镜像地址，方便别人了解、学习、部署与分享。
- **写死在发布版本里**：内容维护在仓库 `web/about.html`（P-site / Lether1994 / GitHub / MIT / 版本 / 技术栈），随每次发布更新；**不是站点使用人可编辑的配置**，`data/site.config.json` 没有对应字段，后台也不提供编辑入口。
- **入口与渲染**：公开页侧栏底部「管理」下方固定渲染「关于项目」（信息图标）；`/about.html` 始终使用内嵌页面（不可被 `data/content/` 覆盖），标题固定 `关于项目 · P-site`，响应带 `Cache-Control: no-store` 与全局 `X-Robots-Tag: noindex, nofollow`；外链均带 `target="_blank" rel="noopener noreferrer"`。
- **与站点主人信息区分**：站点主人信息（问候语、简介、联系方式、社交平台）在后台「模块管理 → 首页」维护；「关于项目」只描述 P-site 项目本身。

## 首页与主题模板（主题模板 / 模块管理 → 首页）

- 站点根路径 `/`（`index.html`）是**欢迎页**：头像/照片、姓名、一句欢迎语、社交联系方式；不再展示导航卡片；简历在 `/resume.html`（`data/content/home.html` 可整页覆盖首页）
- **首页内容（模块管理 → 首页）**：欢迎语、照片、默认信息栏与社交平台栏；`data/home.json` 保存 `{config:{template,welcome,photo,contacts,links[]}, templates[]}`；照片存 `data/uploads/home/home-*.{png,jpg,webp}`（≤8 MB，原图不压缩；每次上传生成新文件名，`/media/home/<name>` 公开并返回 `Cache-Control: public, max-age=31536000, immutable`，首次加载后浏览器不再重复请求），未上传时回落到站点头像或 `/assets/home-placeholder.svg`
  - **分块编辑**：欢迎内容 / 默认信息栏 / 社交平台栏三块统一为可直接编辑的表单（展示态即编辑态），每块右上角只有「保存」按钮，点保存提交该页配置并提示结果
  - **默认信息栏**：固定 5 个字段 `contacts:{email,phone,mobile,qq,wechat}`，后台直接表格填写，留空不展示；邮箱渲染 `mailto:` 链接，电话/手机渲染 `tel:` 链接，QQ/微信渲染为点击复制按钮（`/assets/home.js` 复制 + toast，显示 `标签 | 账号`，hover 显示「复制」）
  - **社交平台栏**：`links:[{name,username,url,icon,hidden}]` 最多 10 个；后台统一表单为每行 3 个输入格（平台名称 / 用户名 / 链接）+ 显示/隐藏切换 + 删除，「＋ 添加社交平台」直接新增一行编辑，无独立编辑弹窗/编辑按钮；保存前可切换显示/隐藏、删除、新增行，点该块「保存」生效；链接可留空（仅展示名称/用户名），非空需为 http(s)://、mailto:、tel: 或站内路径；图标缺省按平台名自动推断（B站/小红书/站酷/LOFTER/微博/GitHub/QQ/微信等），隐藏项前台不渲染
- **主题模板（左侧一级菜单「主题模板」，与通用设置同级，无二级菜单，点击直达设置）**：只管理首页欢迎页模板；点选模板立即生效，支持导入 HTML（≤2 MB，最多 12 个，导入后自动选用，可删除）、预览、打开首页；模板只控制首页内容皮肤，不改导航/其他页/后台（全站主题改造暂缓）
- **模板文件**：内置 7 套 `web/home-templates/{welcome,minimal,split,aurora,editorial,neon,terminal}.html`（经典欢迎页 / 极简白 / 左右分栏 / 极光玻璃 / 杂志编辑风 / 暗黑霓虹 / 极客终端）；其中 editorial 改编自 nikkigriffz/free-website-template（MIT）、neon 改编自 madzadev/landing-page（MIT）、terminal 为 W1ndys/HomePage 风格重写，许可见 `web/home-templates/THIRD_PARTY_NOTICES.md`；可导入自定义 HTML 模板（≤2 MB，最多 12 个，存 `data/home-templates/<id>.html`，导入后自动选用，可删除）；后台模板卡片带「预览」入口（预览 iframe 带 `sandbox="allow-same-origin"`，预览接口响应 `Content-Security-Policy: sandbox allow-same-origin`，导入的模板脚本不会在后台执行）
- **模板占位符**：`{{owner}}`、`{{welcome}}`、`{{tagline}}`、`{{photo_url}}`、`{{social}}`；服务器在返回时替换，另外 `transformHTML` 在首页注入 `window.SITE_CONFIG` 与 `window.HOME_CONFIG`（含 `photoUrl`），自定义模板也可纯 JS 渲染
- **API**：`GET/PUT /api/admin/home`、`POST/DELETE /api/admin/home/photo`、`POST /api/admin/home-templates/upload`、`DELETE /api/admin/home-templates/{id}`、`GET /api/admin/home-templates/{id}/preview`（均需管理员登录）
- **暂缓事项（2026-12-24 记）**：全站主题系统（按模板风格改造全站/导航/后台换肤）暂缓；当前首页模板只控制首页欢迎页内容皮肤，不改导航、其他页面和后台统一经典深蓝风格，后续功能完善后再统一做主题
- 旧配置里的 `resume` 模块 `href: index.html` 会自动迁移为 `resume.html`，并自动补齐 `home` 模块（首页，`index.html`）到模块列表最前面；显示/隐藏与顺序在「通用设置 → 导航显示」里调整

## 作品集模块（通用：文档 / 视频 / PPT / 图片）

> 全新部署首次启动（`data/portfolio.json` 不存在）会自动写入 3 个示例作品文件：PDF 文档、图片、PPT 演示文稿（保存在 `data/portfolio-files/`，页面直接可预览）；删除这些示例或在后台替换即可。删除 `data/portfolio.json` 会重新生成示例。

- **用途**：展示个人交付物与作品——PDF、Word（doc/docx）、表格（xls/xlsx）、PPT（ppt/pptx）、视频（mp4/webm/mov/m4v）、图片（jpg/png/gif/webp）。
- **数据**：元数据存 `data/portfolio.json`（原子写 0600）`{intro, links[], items[]}`，每项 `id/title/desc/tags[]/hidden/file{stored,orig,size,kind}/cover{...}`；文件存 `data/portfolio-files/<id><ext>`，封面存 `<id>-cover<ext>`，Word/PPT 的预览页缓存存 `data/portfolio-preview/<id>/`（`page-N.jpg` + `meta.json`）。最多 20 个作品、5 个外部链接；文件大小上限指单个文件（图片 20 MB、视频 200 MB、PDF/Word 50 MB、PPT 100 MB、表格 30 MB）。
- **封面**：视频、演示文稿（PPT）、Word、表格可上传封面（jpg/png/gif/webp，≤10 MB），卡片显示封面，弹窗用封面作 poster / PPT 预览头图；选 `.pptx` 或 `.docx` 时管理端自动用 `@silurus/ooxml` 渲染第 1 页生成封面（编辑弹窗也可点「用第 1 页生成」重算），`.docx/.xlsx` 未设封面时服务端读取内部 `docProps/thumbnail.*` 作为封面；封面持久化为 `data/portfolio-files/<id>-cover.*`，卡片显示封面不用加载原文件。图片上传时服务端自动生成 16:9 800×450 JPEG 缩略图作封面（Go 标准库，jpg/png/gif；webp 由管理端 canvas 补齐），替换图片会自动重算；视频没有封面时管理端自动截首帧（隐藏 video + canvas）并上传为封面；管理端进入作品集会为可见但缺封面的图片/视频自动补齐，卡片与后台列表缩略图都优先用小封面，点击预览仍加载原文件。封面 URL 带 `?v=<封面内容 SHA-256 前16位>` 且响应 `Cache-Control: private, max-age=31536000, immutable`（相同封面内容重传 URL 不变；换封面自动换 URL；无指纹请求退化为 `private, no-cache` + ETag）。拿不到封面时文档类作品（PPT/Word/表格）显示按类型的默认封面卡，封面按 contain 完整显示不裁切。可在添加/编辑弹窗选择或移除，替换/删除作品时一并清理。
- **后台预览**：管理列表每行有「预览」按钮，同页弹窗查看（图片/视频/PDF iframe/文档在线预览/其他格式封面+下载），列表缩略图优先显示封面。
- **文档在线预览**：公开页与管理端作品弹窗里，`.docx` / `.xlsx`（含 `.xlsm`）/ `.pptx` 用自托管 `@silurus/ooxml`（`web/assets/vendor/ooxml/`，Rust/WASM + Canvas 只读渲染）在线查看，支持连续滚动/缩放/文本选择（表格带 sheet 标签页）；公开页 PDF 用自托管 PDF.js 按页渲染成白底 canvas 列表（不再用浏览器原生 `<iframe>` 深色工具条；管理端作品 PDF 仍为 iframe），旧版 `.doc` / `.xls` / `.ppt` 仍提示下载。加载失败自动回退为封面+下载提示；默认不联网、使用系统本地字体。**跨刷新预览缓存**：Word/PPT 由管理端在添加/替换文件后（进入作品集列表/切换显示状态时仅在缓存缺失或源文件内容变化时自动补齐；编辑弹窗「生成预览缓存」按钮保留用于强制重建）用浏览器渲染成 JPEG 页图（最多 30 页、宽 1600px、JPEG q≈0.82）上传存到 `data/portfolio-preview/<id>/`，`meta.json` 绑定源文件 stored+size+mtime 与内容 SHA-256（指纹取 SHA-256 前 16 位，version=2；mtime 变化时会比哈希，内容相同则沿用缓存与 URL）；有缓存时公开页/管理端预览直接加载页图（不再加载 WASM 渲染），页图 URL 含指纹并 `Cache-Control: public, max-age=31536000, immutable`；源文件被替换/删除时缓存自动失效并清理。`.xlsx` 仍实时渲染，暂不生成页图缓存。会话内还保留已解析文档引擎（LRU 3）作为无缓存回退的加速。
- **类型与上限**：图片 20 MB、视频 200 MB、PDF/Word 50 MB、PPT 100 MB、表格 30 MB。
- **更多作品链接**：`links[]`（最多 5 个，每项 `name/url/desc/enabled`；名称必填、URL 需 http/https、描述 ≤120 字）。后台「更多链接」按钮打开弹窗管理：添加/删除、填写 链接 / 名称 / 描述、启用/停用开关、保存。公开页只要有已启用链接就在网格下方显示「更多作品」入口卡片；点击弹窗列出已启用链接（名称 + 描述），点击条目新窗口跳转（B站 / 花瓣网 / 自己作品站等）。全新部署默认不预置外部链接（没有启用链接时展示页隐藏「更多作品」入口）；后台添加链接输入框占位示例用 `https://example.com/...`。
- **后台维护**（模块管理 → 作品集，单页 + 同页弹窗）：
  - 顶部按钮栏：「添加作品」「更多链接」（带数量徽标）「页面说明」「刷新」；页面说明在弹窗里编辑（≤600 字），「更多链接」弹窗里管理链接。
  - 添加/编辑弹窗：选择文件后**自动识别作品类型**（按扩展名，图片 / 视频 / PDF / Word / PPT / 表格），并显示该类型支持的格式与大小限制；选中不支持的文件会红字提示并请重新选择（文件框不限制扩展名，由前端识别）；名称、文件（新作品必选；编辑时不选保留原文件、选了即替换）、封面（视频/PPT/Word/表格显示）、描述、隐藏；不再设置自定义标签，展示页筛选固定按作品类型；底部按钮栏 取消 / 保存。
  - 列表：缩略图优先封面；状态列为显示/隐藏开关按钮；操作紧凑排成一行（预览 / 编辑 / ↑ / ↓ / 删除），不换行。
- **公开页渲染**：`/portfolio.html` 保存过数据后注入 `window.PORTFOLIO_DATA` 并渲染卡片：图片显示缩略图、视频优先显示封面（无封面时管理端自动截首帧补齐）、PDF/Word/PPT/表格显示类型块；展示页筛选按作品类型（全部 / 图片 / 视频 / PDF / Word / PPT / 表格，只列实际存在的类型），不再使用自定义标签。点击卡片或「预览」在**同页弹窗**中查看（图片大图 / 视频播放器 / PDF 内嵌 iframe / Word·表格·PPT 在线渲染；旧版 .doc/.xls/.ppt 或渲染失败时显示封面并提示下载），支持 Esc、遮罩、关闭按钮关闭；弹窗内提供「下载文件」。隐藏项在公开页与公开文件接口中都不出现。
- **文件访问**：`GET /portfolio-files/{stored}`（公开；仅未隐藏项；支持 Range，带 `?dl=1` 时以附件下载）；管理端 `GET /api/admin/portfolio/{id}/file`（可看隐藏项）。
- **覆盖层**：`data/content/portfolio.html` 仍优先于后台数据。
- API：`GET /api/portfolio`；`GET/PUT /api/admin/portfolio`；`POST /api/admin/portfolio/upload`；`POST /api/admin/portfolio/{id}/replace`；`DELETE /api/admin/portfolio/{id}`。

![作品集页面（上传文件渲染）](assets/screenshot-portfolio.png)

## 简历模块（简历管理 / 简历模板 / 简历编辑）

> 全新部署首次启动（`data/resumes/index.json` 不存在）会把内置「经典单页」模板复制为一份已设为展示的示例简历《示例简历 · 张三》（存 `data/resumes/versions/r-sample-resume-v1.html`），`/resume.html` 直接可见；可在后台编辑、替换或删除。删除 `data/resumes/index.json` 会重新生成示例。

- **简历管理**：上传 HTML/PDF/DOC/DOCX（≤10MB）保存到 `data/resumes/`，卡片展示缩略图（PDF 用 PDF.js 渲染首页 canvas、DOCX 用 `@silurus/ooxml` 渲染首页 canvas、HTML 用同源 iframe 直接渲染 A4 缩略图、旧版 DOC 为图标块）；PDF/DOCX 缩略图渲染后按 `类型|id|版本|更新时间|大小` 缓存为 dataURL，列表重绘不再重解析；HTML 源码按同一键缓存在内存（最多 8 份，列表缩略图 / 预览弹窗 / 编辑器共用，保存新版本或版本/更新时间/大小变化后键变化自动失效）；DOCX 预览的解析结果也按会话缓存（LRU 2）。点击卡片预览，可重命名 / 更新文件 / 删除；**只有「设为展示」的那一份会出现在 `/resume.html`**（PDF 用自托管 PDF.js 按页渲染成白底 canvas 页面 + 打印按钮、「新窗口打开」仍走浏览器原生 PDF 查看器；DOCX 用 `@silurus/ooxml` 渲染全部页 canvas + 打印按钮、HTML 直接作为简历页；旧版 .doc 只能下载）。**简历页展示缓存**：DOCX 简历在设为展示/更新文件/恢复版本/管理端预览当前版本时，管理端自动渲染全部页为 JPEG（最多 30 页、宽 1600px）上传到 `data/resume-preview/<id>/`（`page-N.jpg` + `meta.json` 绑定当前版本文件信息与内容 SHA-256、version=2；同内容不同版本文件复用缓存与 URL）；管理端进入简历页会检查 `previewReady`，当前展示的 DOCX 缺少/过期缓存时自动补生成一次；有缓存时简历页直接输出缓存页图（不再加载 WASM 渲染，URL 带指纹 `Cache-Control: public, max-age=31536000, immutable`），版本变化/删除时缓存自动失效；`/resume-file`（PDF/DOCX 原件）改为 `ETag` + `Cache-Control: private, no-cache`，刷新走 304 不再重复下载。HTML 简历为纯文本页面无需渲染缓存。
- **文件型简历更新与版本**：PDF / DOC / DOCX 不提供在线编辑——下载原件 → 本地改 → 点「更新文件」上传新版，旧文件保留为历史版本（v1、v2…，最多保留最近 10 个，超出自动删最旧版本及文件）；预览/缩略图随当前版本实时重新生成。PDF 只能换 PDF，Word 可在 .doc / .docx 间更新。版本切换集中在预览弹窗顶部下拉（`?v=N` 非破坏性预览任意版本，可下载该版本；「设为当前版本」才切换指针）；卡片元信息统一显示 `v当前（共 N 版）`。预览缩放栏（适应宽度/整页/±）只在 HTML 简历显示，PDF / DOCX / DOC 预览自动隐藏
- **前端预览库（自托管，无需后端转换）**：`web/assets/vendor/` 下 `pdf.js`（Apache-2.0）、`ooxml/`（`@silurus/ooxml`，MIT，简历与作品的 Office 预览），许可证文本、版本与 `SHA256SUMS` 见 `web/assets/vendor/README.md`；不含 Poppler / LibreOffice（`docx-preview` + `jszip` 已移除，成品收录在 C-Tools 工具库）
- 打印/PDF 文件名自动取当前展示简历的名称（同步到 `printTitle`）
- **简历模板**：内置 3 套只读 HTML 模板（`web/resume-templates/classic|minimal|sidebar.html`），也可在后台上传自定义 HTML 模板（≤2MB，最多 12 个，存 `data/resume-templates/`）；均可预览；「用此模板编辑」只创建**副本**到 `data/resumes/versions/`，永远不改模板（有测试，内置模板可隐藏/恢复（删除只是隐藏，不删本体））
- **简历编辑**：A4 所见即所得编辑区 + 左侧格式工具（字体/字号/颜色/高亮/修饰/对齐/段落/行高/段距/查找替换）与视图控制（适应宽度 / 整页 / 缩放），工具栏浮在编辑卡片左侧空白区；窗口不够宽（或浏览器缩放、AI 抽屉打开压缩编辑区）时自动改为停靠在编辑区内左侧一列，不遮挡卡片标题与纸张；支持保存（新版本）、导出 HTML、打印/PDF、版本下拉与恢复。编辑器只在保存/恢复时刷新列表（管理页不可见时不重画缩略图 iframe）
- **版本管理**：每份 HTML 简历保存一次 = 新增一个版本文件 `versions/<id>-vN.html`（v1、v2…），记录 `currentVersion` 指针；恢复旧版本只移动指针、不删其它版本；最多保留最近 10 个版本（超出自动删最旧版本及文件）。

## 证书模块（模块管理 → 证书）

- **默认示例**：首次启动（无 `data/certs.json`）时自动从内置样图生成两条可管理的示例证书（`ct-sample-image` 图片版、`ct-sample-pdf` PDF 版，类型「示例类型」），前台与后台共用同一份数据；后台可编辑/替换/隐藏/删除，删空后不会自动重建（删除 `data/certs.json` 才会重新播种）。
- **证书管理**：参考作品集的工具栏 + 列表布局（「上传证书」弹窗 + 列表：预览/名称+类型标签/颁发机构/获证时间/状态/操作）；上传证书图片（JPG / PNG / GIF）或 PDF（单文件 ≤15 MB，最多 60 条），每条可设 `type` 证书类型标签（≤20 字，自由填写，前台卡片左上角显示为标签；全新部署会自动播种 2 条示例证书），元数据存 `data/certs.json`，原件存 `data/cert-files/<id><ext>`；后台单页列表支持编辑名称 / 颁发机构 / 获证时间 / 说明、显示/隐藏、上移/下移、替换图片、删除，变更即时保存。
- **标签筛选**：展示页按 `type` 生成筛选标签（全部 / 各类型 + 数量），点击即筛选；未设置类型的证书只出现在「全部」中。
- **版本管理**：替换证书文件时旧原件自动归档为历史版本（`data/cert-files/<id>-v<N><ext>`，最多 10 个）；后台列表「版本」可查看当前/历史版本并恢复（恢复时当前版本转入历史）。删除证书会一并清理其历史版本文件。
- **水印字体**：内置三款 SIL OFL 开源字体子集（ASCII + GB2312）：`sans` 思源黑体 Noto Sans SC、`serif` 思源宋体 Noto Serif SC、`kai` 霞鹜文楷 LXGW WenKai，可在「水印管理 → 水印字体」下拉切换并立即重建预览图；也可上传自定义 TTF / OTF（≤30 MB，存 `data/certs-fonts/`，上传后出现在下拉中，切回内置字体时删除自定义文件）。字体缺字会显示方块。
- **水印管理**：后台「水印管理」标签页设置水印开关、文字模板（默认「仅供预览，他用无效」，支持 `{owner}` / `{site}` / `{date}` 变量）与参数（不透明度 30、字号 20、角度 -20、平铺间距 70 为默认值，可切换字体、恢复默认文字/参数，带内联 SVG 实时预览，字体切换同步生效），水印文字与斜纹由服务端烧录进 `data/certs-preview/<id>.jpg`（干净底图存 `data/certs-preview/<id>.base.jpg`：图片取自原图缩放、PDF 取自浏览器渲染的所选预览页（默认第一页）；保存水印设置会重建全部预览图）；公开页只下发烧录后的预览图，页面不再叠加 CSS 水印，原图/PDF 原件只能通过下载口令获取，存于 `certs.json` 的 `watermark` 字段；公开页 `/api/certs` 返回解析后的文字。
- **水印预览**：图片上传时服务端用 Go 标准库生成缩小带水印的预览 JPEG（`data/certs-preview/<id>.jpg`，最长边 1400px、斜向水印条纹）；PDF 上传后由管理端浏览器用 PDF.js 渲染第一页并 `POST /api/admin/certs/{id}/preview` 回传，服务端同样压成带水印 JPEG；多页扫描的 PDF 可在后台「预览」弹窗里翻页（上一页/下一页/输入页码）并点「设为预览页」指定哪一页作为预览图，所选页码以 `previewPage` 存入 `certs.json`（替换 PDF 后回到第一页）。前台和后台缩略图都只加载这份预览，原件不在公开接口中暴露；PDF 未生成预览时展示页显示 PDF 占位卡。
- **展示页**：`/certs.html` 由服务端注入 `window.CERTS_DATA`（隐藏项不注入）渲染卡片（服务端烧录水印后的缩小预览图 + 名称/机构/时间/说明），点击在同页弹窗看大图；全新部署首次启动已播种示例证书，全部隐藏/删除时显示空状态。
- **原件下载**：图片与 PDF 均走 `GET /cert-file/{id}` 只在下载开启且持有有效 `dl_auth` 授权（命名下载口令校验成功）时以附件返回原件，并记录下载统计（文件列取证书名称、口令名）；下载关闭时返回 403 及管理人联系方式；前台只显示「下载已关闭」提示（填了联系方式才显示联系信息），开启后才出现下载口令输入框。

## 证书下载控制（模块管理 → 证书）

- **下载开关 + 管理人联系方式**：`downloadEnabled` 控制是否允许下载证书文件；**全新部署默认关闭**（访客只能查看带水印预览，开启后才出现下载口令入口），公开接口返回管理人邮箱/电话，提示「下载已关闭，如需下载请联系管理人」。`contactEmail` / `contactPhone` 在后台「模块管理 → 证书 → 下载设置」标签页维护
- **多个命名下载密码**：每个公司/对象一个独立口令（最多 30 个），名称必填（≤30 字）；创建时必须选择有效期（默认 24 小时，可选 24 小时 / 7 天 / 30 天 / 永不过期）；口令不可编辑，需要更换名称或密码时删除后重新生成；新口令不能与已有口令重复（含已过期）；删除会立即让该口令旧授权失效。只保存 PBKDF2 哈希到 `data/download-access.json`
- **校验与授权**：`POST /api/download/verify`（同 IP 15 分钟 5 次失败限流）匹配所有未过期口令，成功后下发与口令绑定的 2 小时 `dl_auth` HttpOnly Cookie（不超过该口令有效期）；`GET /api/download/status` 返回是否已授权及口令名；`GET /api/cert/access` 公开下载开关与联系方式。后续证书下载端点须在服务端调用 `downloadAuthorized(r)`
- **下载统计**：可选开关；记录口令校验成功/失败、下载关闭被拒与受保护文件下载，带**下载密码/公司名称**（不记录原始 IP），备注列记录失败/被拒原因（成功为空）；同一文件 + 同一口令 10 秒内的重复下载合并为一条（读取与导出同样去重）；JSONL 存 `data/stats/downloads.jsonl`（最多 2000 条，超出裁剪到 1500 条）；后台查看汇总与最近 10 / 20 / 30 条切换，支持导出全部 CSV（UTF-8 BOM：时间/事件/下载密码或公司/文件/备注）与清空

## AI 设置（左侧「AI 设置」，与通用设置/模块管理平级）

- 接入任意 OpenAI 兼容聊天接口（DeepSeek、通义、Moonshot 或自建 Agent 网关等），后端转发，不需要额外容器；API Key 只保存在数据卷 `data/ai-config.json`（0600），界面只回显 `••••末4位`，可用 `AI_ENABLED / AI_BASE_URL / AI_API_KEY / AI_MODEL / AI_MAX_TOKENS` 作首次默认值（配置文件存在时以文件为准）
- 后台可配置：启用开关、接口地址（含 `/v1` 或直接到 `/chat/completions`）、模型、API Key（留空保留/可清除）、最大输出 tokens、系统提示词；提供「测试连接」显示模型/延迟/回复/usage
- 简历编辑页的「AI 助手」：右下角悬浮按钮打开**右侧悬浮对话框**，含诊断简历、润色选中、精简选中与自由对话；只把当前 HTML 简历纯文本 + 选中文字 + 消息发给配置的接口，只返回建议、不自动修改简历。AI 助手只在简历编辑页展示，切到其他后台页面会自动关闭抽屉并隐藏入口。
- 简历预览与编辑的 A4 纸张按可用宽高整体等比缩放，整页完整可见（无需滚动）；超页显示橙色 A4 分页线

## 知识库模块（Markdown 文档）

> 全新部署首次启动（`data/kb.json` 不存在）会自动写入示例分类「使用指南」、示例 Markdown 文档「快速开始」以及示例 PDF 文件文档「示例文档 · 项目复盘」（直接可预览）；删除 `data/kb.json` 会重新生成示例。

- **定位**：站内轻量知识库，纯文件存储（无数据库），与现有后台/静态页统一。公开页 `/kb.html`：**左侧文件树**（分类作为文件夹、可折叠展开，文档带类型图标；顶部搜索过滤）+ **右侧预览区**（Markdown 文档排版渲染；上传的文件文档按类型在线预览，右上角提供下载原文件）；支持 `?doc=<id>` 直达、置顶排序、隐藏文档不展示。
- **前后台复用组件**：文件树样式（文件类型图标、文件夹/文档树）、Markdown 文章样式、文件预览器抽成公共资源 `web/assets/kb.css` + `web/assets/kb-viewer.js`（`window.KBViewer`：类型图标/大小格式化/`renderFilePreview` 支持图片、文本、PDF.js、ooxml WASM），展示页 `kb.html` 与后台知识库模块共同引用，后台文件预览能力与展示页一致（含隐藏文档通过 `/api/admin/kb/docs/{id}/file` 预览）；后续其他模块需要文件树/文档预览也可直接复用。
- **文件文档（上传已有文档）**：后台「上传文档」支持一次选择多个文件上传：`.md` 会自动转成可编辑 Markdown 文档；`.txt/.csv/.json` 文本预览；`.pdf` 用 PDF.js **分页按需预览**（工具栏「上一页 / 页码输入 / 下一页」，只渲染当前页并缓存最近 3 页，多页大文档不再一次性渲染全部页；默认整页完整显示，可切「页宽显示」放大阅读、整页展开随页面滚动）；`.docx/.xlsx/.xlsm/.pptx` 用自托管 `@silurus/ooxml` WASM 在线预览；图片直接显示。文件存 `data/kb/files/<docId>/<原文件名>`，元数据记 `{kind:"file", file:{stored,orig,size,ext}}`；单文件 ≤20 MB，一次最多 20 个。文件类文档编辑弹窗只改标题/分类/摘要/标签/置顶/隐藏，替换文件需删除后重传。`POST /api/admin/kb/upload-docs`（multipart：`categoryId` + 多个 `files`）。
- **数据**：`data/kb.json` 存分类与文档元数据 `{categories:[{id,name,order}], docs:[{id,categoryId,title,summary,tags[],hidden,pinned,createdAt,updatedAt}]}`；正文存 `data/kb/docs/<id>.md`；附件存 `data/kb/files/<docId>/<name>`（公开访问 `GET /kb-files/{docId}/{name}`，仅未隐藏文档可访问）。分类最多 30 个，文档最多 200 篇，单篇 Markdown ≤512 KB，附件 ≤20 MB。
- **Markdown 渲染**：Go `goldmark` + GFM（表格、任务列表、删除线、自动链接）；默认不渲染原始 HTML，`javascript:`/`vbscript:`/`data:` 链接会被清洗；代码块深色样式；图片自适应。
- **后台（模块管理 → 知识库）**：与展示页同构的「**左侧文件树 + 右侧内联编辑/详情**」布局：左侧可搜索、折叠分类文件夹、文档带类型图标/置顶/隐藏标记；右侧选中文档后直接编辑元数据（标题/分类/摘要/标签/置顶/隐藏），顶部操作「前台查看 / 置顶 / 隐藏 / 删除」。Markdown 文档右侧为 Markdown 编辑区 + 预览切换 + 上传图片/附件（光标处插链接）；文件类文档右侧显示文件信息、下载原文件与内嵌预览（PDF/Office/图片/文本，与展示页共用 `KBViewer` 预览器）；新建文档不再用弹窗，直接在右侧新建表单保存；分类管理弹窗保留（增删改名、↑↓ 排序）。
- **附件类型**：PNG/JPG/JPEG/GIF/WebP、PDF、TXT/MD、ZIP、DOC/DOCX/XLS/XLSX/PPT/PPTX；拒绝 SVG/HTML 等可执行内容，图片/PDF 做内容嗅探。隐藏文档的附件返回 404。
- **内置页面优先**：`kb.html` 由内置数据驱动页面提供（旧版 `data/content/kb.html` 模板占位不再覆盖）；其余页面仍遵循 `data/content/<page>` 覆盖规则。
- **暂未做（后续版本）**：文档版本历史、导入/导出 Markdown 目录、Git 同步、RSS。

## 留言板模块（轻量自建，无额外服务）

- **定位**：站内独立留言板，数据与代码都在现有 `p-site` 单二进制/容器里，无需数据库或新容器。公开页 `/guestbook.html`：介绍卡、留言表单（昵称可点「🎲 随机」生成，进入页面会预填一个随机昵称；内容 + 算术验证码）、已通过留言列表（管理员回复、置顶排序）。
- **数据**：`data/guestbook.json` 存 `{settings:{enabled,requireApproval,intro}, items:[{id,nick,content,createdAt,ipHash,status,reply,repliedAt,pinned}]}`；最多保留 2000 条（超出时优先淘汰最早的未置顶留言）；不保存明文 IP，只存带密钥的 SHA-256 前 12 位哈希。
- **防刷**：一次性算术验证码（服务端内存签发、10 分钟过期、答后即失效）+ 蜜罐字段（`website` 必须为空）+ 最短填写时间（页面打开 ≥1.5 秒、2 小时内有效）+ 同 IP 30 秒冷却 + 每小时 10 条上限 + 留言最多 3 个链接；留言内容清理控制字符并限制 500 字、昵称 20 字、回复 500 字。
- **审核与后台（模块管理 → 留言板）**：开关「启用留言板」「新留言需审核后展示」、编辑顶部介绍；留言表格固定列宽且**行高统一固定 80px**：内容固定两行截断显示省略号、回复固定一行截断（无回复留空占位），同一行右侧显示「查看全文 →」（仅内容溢出时出现），点击内容或链接弹窗显示完整留言/回复/元信息；时间/昵称不换行挤压；支持通过/隐藏/显示、回复（弹窗）、置顶、删除、全部通过待审核、导出 CSV（UTF-8 BOM：时间/昵称/状态/置顶/内容/回复/回复时间/IP哈希）；列表支持每页 10/20/30 条分页；默认先审后发，公开接口只返回已通过留言且不含 IP 哈希与状态字段。
- **导航**：作为内置模块 `guestbook` 自动补入站点配置模块列表（老配置升级后自动追加，可在「通用设置 → 导航显示」开关与排序）；`web/guestbook.html` 为内置页面。
- **暂未做**：多级回复、表情、邮件通知、图形验证码/第三方反垃圾（需要时可换 Artalk / Waline 等独立服务）。
