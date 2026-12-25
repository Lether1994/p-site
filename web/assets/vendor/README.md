# 前端 vendor 库

自托管、无需构建链；由 `web/embed.go` 打进二进制。更新后请重新生成 `SHA256SUMS`：

```bash
cd web/assets/vendor && { sha256sum pdf.min.js pdf.worker.min.js LICENSE-pdfjs.txt; find ooxml -type f | sort | xargs sha256sum; } > SHA256SUMS
```

| 库 | 版本 | 用途 | 许可 | 上游 |
|---|---|---|---|---|
| `pdf.min.js` + `pdf.worker.min.js` | pdf.js 3.11.174 | 简历 PDF 缩略图/预览 | Apache-2.0（`LICENSE-pdfjs.txt`） | mozilla/pdf.js |
| `ooxml/`（`@silurus/ooxml`） | 0.91.2 | 简历与作品的 docx / xlsx / pptx 预览（Rust/WASM 解析 + Canvas 只读渲染） | MIT（`ooxml/LICENSE.txt`，第三方声明见 `ooxml/THIRD_PARTY_NOTICES.md`） | yukiyokotani/office-open-xml-viewer |

说明：

- `ooxml/` 是从 npm 包 `@silurus/ooxml@0.91.2` 的 `dist/` 复制的按需子集：保留 `docx.mjs`、`xlsx.mjs`、`pptx.mjs` 三个入口及它们依赖的 `.js`/`.mjs`/`.wasm`，去掉了未接入的可选模块（`math.mjs` + `mathjax-stix2.js`、`three-d`、`region-map`、`chart-ex`、`tiff`、`node`、`index`、`*.d.ts`）。
- 公开页、管理端与首页 DOCX 简历都按需 `import()` 对应入口；作品模型按 `.docx` / `.xlsx`（含 `.xlsm`）/ `.pptx` 渲染，旧版 `.doc` / `.xls` / `.ppt` 仍提示下载。默认不联网，使用系统本地字体。
- 简历 DOCX 原先用 `docx-preview` + `jszip`，现已切换为 `ooxml`。
- 不含 Poppler / LibreOffice 等重依赖
- 校验：`sha256sum -c SHA256SUMS`
