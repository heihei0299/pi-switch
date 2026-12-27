# pi-switch 基本功能测试手册

本手册覆盖供应商配置、Gateway 发布、请求统计、CLI/管理 API 与独立 Proxy。管理 API 的历史命令名是 `webui`；它不再提供浏览器界面，`GET /` 返回 HTTP 410。可选的桌面客户端是 `desktop/` 下的 MyGo Native 测试构建。

只使用隔离目录和可撤销的测试凭据或受控上游。不要把凭据写入文档、截图或 bug 报告。

## 0. 隔离环境

```bash
TEST_ROOT=$(mktemp -d /tmp/pi-switch-manual.XXXXXX) || exit 1
export HOME="$TEST_ROOT/home"
export XDG_CONFIG_HOME="$TEST_ROOT/xdg"
export PI_SWITCH_CONFIG_DIR="$TEST_ROOT/state"
export PI_SWITCH_CONFIG="$TEST_ROOT/config.json"
export PI_SWITCH_DB="$TEST_ROOT/requests.db"
export PI_SWITCH_MODELS="$TEST_ROOT/models.json"
export PI_AGENT_ROOT="$TEST_ROOT/agent"
mkdir -p "$HOME" "$XDG_CONFIG_HOME" "$PI_SWITCH_CONFIG_DIR" "$PI_AGENT_ROOT"
unset PI_SWITCH_WEBUI_PASSWORD PI_SWITCH_WEBUI_PASSWORD_FILE PI_AGENT_SETTINGS PI_CODING_AGENT_DIR
```

保留同一组变量用于 CLI、管理 API、Proxy 和桌面客户端；daemon 子进程会继承它们。

准备一个不属于 pi-switch 的 provider，用来检查 Gateway 不会覆盖无关条目：

```bash
cat >"$PI_SWITCH_MODELS" <<'JSON'
{"providers":{"manual-external":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"fixture","models":[{"id":"external"}]}}}
JSON
cp "$PI_SWITCH_MODELS" "$TEST_ROOT/models-before.json"
```

## 1. 管理 API 与基线

```bash
pi-switch webui start --daemon
pi-switch webui status
curl -fsS http://127.0.0.1:43110/healthz
curl -fsS http://127.0.0.1:43110/api/state
```

断言：

- `/healthz` 返回 `{"status":"ok"}`。
- `GET /api/state` 可访问，隔离配置中没有测试供应商。
- `GET /` 返回 HTTP 410；管理端点只在 `/api/*` 下。
- 记录基线的 `GET /api/stats` 与 `pi-switch gateway preview` 输出。

## 2. 供应商与模型

设置测试上游参数后创建供应商：

```bash
export UPSTREAM_URL='https://api.example.com/v1'
export UPSTREAM_KEY='replace-with-a-test-key'

pi-switch provider add manual-demo \
  --base-url "$UPSTREAM_URL" \
  --api openai-completions \
  --api-key "$UPSTREAM_KEY" \
  --models demo-model

pi-switch provider list
pi-switch provider show manual-demo
pi-switch provider test manual-demo
```

如上游提供 `/models`，可执行 `pi-switch provider fetch-models manual-demo --channel main`；该命令会补充并保存渠道模型目录。然后暴露一个模型：

```bash
pi-switch provider expose manual-demo demo-model --channel main
```

断言：

- provider 出现在 CLI 输出和管理 API 的 profile 列表中。
- 凭据不会以明文出现在 `pi-switch config show`、日志或截图中。
- `provider expose` 后该模型出现在 `/api/profiles/manual-demo` 与 Gateway 预览中。
- 在同一隔离目录下，`provider fetch-models` 只在显式传入 `--channel` 时写回配置。

## 3. Gateway 预览与发布

```bash
pi-switch gateway preview
cmp "$PI_SWITCH_MODELS" "$TEST_ROOT/models-before.json"
pi-switch gateway publish
grep -q 'manual-external' "$PI_SWITCH_MODELS"
grep -q 'pi-switch' "$PI_SWITCH_MODELS"
```

断言：

- 预览前后 `models.json` 字节不变。
- 只有显式 `gateway publish` 才写入 Pi provider 注册表。
- 生成的 `pi-switch-chat` 或 `pi-switch-res` 条目包含暴露模型，原有 `manual-external` 条目保留。
- 预览、取消或失败不会修改 `models.json`；同一模型 ID 在多个渠道暴露时发布被拒绝。

## 4. Proxy 与请求统计

```bash
pi-switch proxy start --daemon
curl -fsS http://127.0.0.1:43112/healthz

curl -sS http://127.0.0.1:43112/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"demo-model","messages":[{"role":"user","content":"ping"}],"max_tokens":16}'
```

再次调用 `GET /api/stats`，并在 TUI 或 Native 的 Usage & Sessions 页面查看请求。

断言：

- Proxy 健康检查通过，按已暴露模型 ID 能路由到测试上游。
- 请求记录成功写入隔离的 `requests.db`，`GET /api/stats` 的计数增加。
- 上游传来的 usage 被记录；未知 usage 或价格保持 unknown，不伪造为零。
- `GET /v1/models` 只列出已暴露模型。

## 5. 清理

```bash
pi-switch provider delete manual-demo
pi-switch gateway publish
grep -q 'manual-external' "$PI_SWITCH_MODELS"
! grep -q 'demo-model' "$PI_SWITCH_MODELS"

pi-switch proxy stop
pi-switch webui stop
rm -rf -- "${TEST_ROOT:?}"
```

仅停止本次隔离环境中身份可核验的进程；不要停止其他实例。删除临时目录前确认其中不含仍需保留的现场数据。

## 6. Native Desktop（可选）

若本轮需要检查 Native Client，请按 [desktop/README.md](../../desktop/README.md) 构建，并使用同一组隔离变量启动。窗口关闭或 Desktop 退出不会停止独立 Proxy；验证结束后显式执行 `pi-switch proxy stop`。

## 7. Bug 报告字段

```text
标题：[manual-test] 一句话现象
环境：版本 / 系统 / Native Desktop、CLI/API、Proxy 的 build-info
复现步骤：精确到页面、API 路径或命令与参数；凭据脱敏
预期：…
实际：…（HTTP 状态/错误原文/时间）
现场：隔离配置、Gateway preview 摘要、totalRequests 前后值、Proxy status
清理状态：已清理 / 未清理（说明残留）
```
