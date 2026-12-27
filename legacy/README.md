# legacy/ — 已归档的 Node/TypeScript 实现

本目录保存 pi-switch 早期 Node/TypeScript 实现的源码，仅作历史参考。它不属于当前产品：`package.json` 的 `files` 只发布 `bin/` 与根目录 README，没有指向本目录的 Pi 扩展入口；`tool/build-go.sh` 与 `bin/pi-switch.js` 也不引用它。

- `legacy/extensions/index.ts`：旧 Pi 扩展入口，导入 `legacy/src/commands.js`。
- `legacy/src/`：旧的命令、配置、Proxy、统计与预设实现。
- `legacy/src/sync.js`：保留的参考实现。它对同一个 `~/.pi-switch/config.json` 提供 AES-256-CBC 加密导出/导入：导入前备份原配置，并把导入内容中的明文 `apiKey` 替换为环境变量占位符。

当前 Go 实现的管理 API 中，`POST /api/config/export`、`POST /api/config/import` 与 `POST /api/config/restore` 都返回 HTTP 501。将来实现配置导出、导入或恢复时，可先参考 `legacy/src/sync.js`，不要在没有阅读它的情况下重新设计一套格式。

不要把本目录重新加入 `package.json` 的 `files`、恢复旧的 `pi.extensions` 字段，或把它接入构建流程。若保留该目录仅因上述参考价值，也不要删除 `legacy/src/sync.js`。
