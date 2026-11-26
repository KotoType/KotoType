# KotoType

轻量级 Windows (x64) 原生语音听写工具。采用纯原生 Direct2D / DirectWrite Fluent 界面（支持 Windows 11 Mica 云母与亮/暗主题自适应）和 Windows TSF 输入法服务（不切换键盘输入法，精准写入任意输入框并自动跟随光标换行）。

主程序本身**不包含**任何第三方语音识别协议，而是通过统一的外部模块协议从 `providers/` 目录动态加载语音识别模块。

## 特性

- **原生轻量**：零第三方 UI 框架、零 CGO，主程序单文件约 3.4 MB，待机自动释放渲染目标与闲置内存；语音识别引擎以独立进程插件运行，崩溃隔离且语言无关。
- **TSF 语音输入法服务**：内嵌无 CRT 的约 10 KB TSF TIP 服务（支持简/繁中文、英、日、韩语布局与免重启热更新），在浏览器、微信、VS Code、记事本等任意应用中精准定位光标并写入文字。
- **可插拔识别模块**：按文件指纹缓存扫描程序同目录或配置目录下的 `providers/kototype-provider-*.exe`，动态渲染模块配置项（支持 `select` / `text` / `password` 与条件联动），支持一次性 `--recognize` 与零冷启动常驻 `--serve` 两种模式。
- **便携/系统配置切换**：支持在 `%AppData%\kototype\config.json` 与程序同目录 `config.json` 之间一键迁移。

## 外部识别模块协议

将任意语言编写的模块可执行文件命名为 `kototype-provider-<id>.exe` 并放入 `providers/` 目录即可自动加载。

### 1. 元数据声明：`--manifest`

主程序调用 `<plugin> --manifest`，模块向 `stdout` 输出单行 JSON 并退出码 0：

```json
{
  "id": "demo",
  "name": "示例语音引擎",
  "version": "1.0.0",
  "serve": true,
  "fields": [
    {
      "key": "language",
      "label": "语言",
      "type": "select",
      "choices": [
        {"value": "", "name": "默认"},
        {"value": "en", "name": "英语"}
      ]
    },
    {
      "key": "domain",
      "label": "领域优化",
      "type": "select",
      "choices": [{"value": "", "name": "通用"}],
      "when": {"key": "language", "value": ""}
    },
    {
      "key": "api_key",
      "label": "API Key",
      "type": "password",
      "placeholder": "填写密钥"
    }
  ]
}
```

- `"serve": true`（可选）：声明模块支持常驻 `--serve` 模式；未声明或为 `false` 时，主程序自动降级使用一次性 `--recognize` 模式。
- `fields[].type`：支持 `"select"`（默认）、`"text"`、`"password"`，输入框类型支持可选 `"placeholder"` 占位提示；带 `"when"` 条件的输入框仅在条件满足时展开显示。

### 2. 一次性流式识别：`--recognize`

主程序调用 `<plugin> --recognize`：

- **`stdin`（主程序 → 模块）**：
  1. 首行为 UTF-8 JSON 请求（以 `\n` 结尾）：`{"options":{"language":""},"end_pause_ms":0}`
  2. 随后持续写入原始 `16 kHz / 单声道 / 16-bit LE PCM` 音频流，用户结束说话时关闭 `stdin`（EOF）。
- **`stdout`（模块 → 主程序）**：
  - 每行输出一个 JSON 事件：
    - 增量/回改结果：`{"text":"当前完整文本","stable":12}`（`stable` 为已确认不再回改的字节偏移）
    - 静音超时：`{"silence":true}`
    - 报错结束：`{"error":"错误信息"}`

### 3. 常驻流式识别：`--serve`（可选，需在 manifest 中声明 `"serve": true`）

主程序在后台保持单个 `<plugin> --serve` 进程常驻，跨多次听写复用管道，消除冷启动延迟：

- **`stdin`（主程序 → 模块）**：
  - `start <json>\n`：开始一次听写，`<json>` 与 `--recognize` 首行请求格式相同。
  - `pcm <len>\n` 紧跟 `<len>` 字节原始 `16 kHz / 单声道 / 16-bit LE PCM` 音频数据。
  - `end\n`：用户停止说话，优雅收尾并等待尾句结果（不应阻塞 `stdin` 响应后续 `cancel`）。
  - `cancel\n`：立即中止当前听写会话。
  - `stdin` 关闭（EOF）：模块干净退出。
- **`stdout`（模块 → 主程序）**：
  - 每行输出一个 JSON 事件，除与 `--recognize` 相同的 `text`/`stable`/`silence`/`error` 字段外，每次会话结束时**必须**输出带 `"done":true` 的事件（例如 `{"done":true}` 或 `{"silence":true,"done":true}`）；若模块主动提前结束（如停顿超时或静音超时），主程序收到 `done:true` 后会立刻停止录音。

## 构建

当前仅支持 `windows/amd64` 平台。

```powershell
# 1. 如修改了 tip/kototype_tip.cpp，先编译 TSF 输入法服务 DLL（需要 MSVC）
cmd /c tip\build.cmd

# 2. 如修改了 assets/logo.svg，重新生成图标与 Windows 资源（rsrc_windows_amd64.syso）
go generate ./cmd/kototype

# 3. 编译主程序
$env:CGO_ENABLED="0"; $env:GOOS="windows"; $env:GOARCH="amd64"
go build -trimpath -ldflags "-s -w -X main.version=v0.1.0 -H windowsgui" -o dist/kototype.exe ./cmd/kototype
```

> 仓库内附带的 `internal/tip/kototype_tip_*.dll` 与 `cmd/kototype/rsrc_windows_amd64.syso` 均为可复现（`/Brepro`）的预生成构建产物，可随时通过上方第 1、2 步从源码重新生成。
