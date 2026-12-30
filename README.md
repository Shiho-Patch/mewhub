<div align="center">
  <img src="assets/images/icon.png" width="112" alt="MewHub icon" />
  <h1>MewHub</h1>
  <p>A warm, milk-white AI chat &amp; remote work client for Android, iOS, Windows, Linux, and macOS, built with Flutter.</p>
  <p>
    <a href="https://github.com/mizaawa/mewhub/actions/workflows/ci.yml"><img src="https://github.com/mizaawa/mewhub/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="https://github.com/mizaawa/mewhub/releases/latest"><img src="https://img.shields.io/github/v/release/mizaawa/mewhub?include_prereleases" alt="Release" /></a>
  </p>
  <p><a href="#中文">中文</a> · <a href="#english">English</a></p>
</div>

---

## 中文

MewHub 是一个多供应商 AI 聊天客户端与远端代理式编程工作区，功能参考 [RikkaHub](https://github.com/rikkahub/rikkahub)，用 Flutter 重写以同时支持 **Android、iOS、Windows、Linux 与 macOS**。界面是奶白色系，动画贯穿全程。

> **推广 · [Zako AI](https://zakoapi.ai)**：在「设置 → 供应商」中选择 Zako AI，填写 API Key 即可使用。内置 API 地址为 `https://api.zakoapi.ai`，无需添加 `/v1`。

### 功能

- **四种协议原生实现**：OpenAI Chat Completions、OpenAI Responses、Anthropic Messages、Google Gemini，全部流式输出
- **任意第三方 API**：自定义 Base URL / 路径 / 请求头 / 请求体，多 Key 轮询，余额查询；内置 DeepSeek、OpenRouter、硅基流动、月之暗面、百炼、火山、智谱、xAI、Ollama 等模板
- **导入配置**：扫码 / 剪贴板导入（Windows/Linux 提供文本粘贴与多帧 `MEWCFG1` / JSON 导入回退），兼容 RikkaHub 的 `ai-provider:v1:` 分享码与通用 JSON
- **深度思考**：思考强度滑动条六档（Auto / Low / Medium / High / XHigh / Max），模型不支持的档位自动降级，新对话沿用上次的模型与强度；输入框可一键展开全屏编辑；按厂商自动转换参数（Claude adaptive thinking、OpenAI reasoning effort、Gemini thinkingConfig、DeepSeek/Qwen/GLM/Kimi 开关），思考过程可折叠；签名与加密推理内容会正确回传，多轮工具调用不丢上下文
- **工具调用（Agent 循环）**：联网搜索（Bing 免 Key、Tavily、Exa、Brave、Serper、Jina、智谱、博查、Perplexity、SearXNG、LinkUp）、网页读取、长期记忆、计算器、时间、剪贴板、设备信息；运行前可要求确认
- **坐标系显示**：在助手设置的本地工具中一键开启二维平面与三维空间绘图；助手可以在聊天里绘制函数、圆与圆锥曲线、渐近线、线段、三维曲面和坐标点。三维图表使用设备本地投影与深度排序渲染，无需外部生图服务；预览与全屏均支持单指旋转、双指平移和捏合缩放，全屏可编辑曲面、三维点位和坐标范围
- **MCP**：远程 Streamable HTTP 与 SSE 服务器，按工具开关；聊天输入框「+」里的 MCP 抽屉显示实时连接状态并一键开关，会话过期自动重连；MCP 工具默认直接执行，不再逐次请求确认
- **模型内置能力**：OpenAI / Claude / Gemini 原生联网搜索、Gemini URL 上下文、生图模型
- **多模态**：图片、拍照、PDF / Word / PPT / Excel / EPUB / 代码等文档（本地提取文本）；拍照和相册图片会先进入裁剪器：图片居中留边，拖动边角裁剪、松手后选区自动放大回到中间，支持双指缩放、旋转和自由 / 原图 / 1:1 / 4:3 / 3:4 / 16:9 / 9:16 比例；Android 10 以下通过系统相册兼容入口选择图片
- **原地选字**：长按消息拖动选区。「复制」只复制选中的可见文字，「复制全部」保留整条原始 Markdown，「全选」选中当前消息。翻译、分叉、分享、删除等操作保留在消息下方的「…」。
- **阅读与导出**：悬浮顶栏显示对话标题及「助手 / 模型（供应商）」，点第二行切换模型。滚动后用右侧圆形按钮逐条跳转。在聊天正文左滑，整个聊天页向右移出，打开全屏对话地图。每次打开都定位到正在阅读的问答轮次。可搜索消息、点卡片跳转，右滑或按返回键回到聊天，输入草稿保留。屏幕最左缘右滑仍打开对话侧栏。通过顶栏「⋮ → 导出对话」勾选消息，预览、保存或分享 Markdown / PNG，思考过程默认不导出。
- **聊天界面**：消息一直延伸到输入框后面，追问建议浮在消息上，输入区只在底部渐隐；模型和思考强度收进输入框的操作行，阅读区域更大；助手参数里的 Temperature / Top P 附带用途说明
- **桌面端体验与快捷键（v2.2.0）**：Windows / Linux / macOS 采用 **PC 三栏可折叠布局**与居中可读列宽，配备桌面滚动条、右键上下文菜单与 IME 安全的 `Enter` 发送 / `Shift+Enter` 换行。常用快捷键：
  - `Ctrl/Cmd + Shift + W`：切换聊天模式与远端工作模式
  - `Ctrl/Cmd + N`：新建对话或工作任务
  - `Ctrl/Cmd + ,`：打开设置
- **对话与存储管理（v2.2.0）**：历史页支持置顶、侧滑删除与撤销、保留置顶并清理其余记录；消息搜索可按当前 / 所有助手筛选，按相关度或时间排序并高亮命中；另有分支、分叉、收藏、上下文压缩、本对话用量面板。全新存储管理套件支持本地聊天/工作会话批量删除、孤立附件清理、导出目录清理、工作事件缓存重置与 SQLite `VACUUM`
- **流式书写**：回复逐字落屏而不是整段跳出，落后的文字会自动追赶，结束时光标收束；中途停止会留下已经到达的内容并标记为「已停止生成」，可一键继续，下一轮对话仍把它当作上下文
- **后台会话**：发送后立即进入侧栏，可切换到新对话而不打断旧回复；生成中的标题旁显示进度，Android 后台持续流式生成并在完成时按通知设置提醒；相册多选图片会逐张进入裁剪器，Android 回收进程后可以恢复尚未发送的相册和拍照附件。iOS 后台运行时间由系统限制。
- **助手**：系统提示词变量、开场白、预设消息、消息模板、正则替换、世界书与模式注入、独立参数与背景图；导入 SillyTavern 角色卡（PNG / JSON，V1-V3）与世界书
- **扩展抽屉**：在聊天里直接插入快捷短语、开关模式与世界书、查看和删除记忆
- **扫码传输配置**：备份与恢复页把供应商、模型、助手、MCP、世界书等配置分成多张循环播放的二维码，另一台设备扫码即可导入，可选是否包含密钥；Windows / Linux 支持粘贴二维码文本或导入 JSON
- **远端工作模式（Work Mode · v2.9.1）**：内置代理式编程工作区，顶栏一键（或 `Ctrl/Cmd+Shift+W`）在聊天与工作模式间切换；支持 **Codex CLI**（`:8443`）、**Claude Code**（`:8445`）与 **OpenCode**（`:8447`）三种单智能体独立隔离实例同机并存，通过 **服务端部署中心**（`/work/deploy` 三智能体胶囊选择器 + SSH 自动写入节点与防火墙回退保存）一键部署 `MewHub-WorkPack`（`pack_version: 2.9.1`），并经端到端加密（X25519 + AES-256-GCM + Ed25519）同步供应商、MCP、技能与 GitHub Token 至零泄漏金库；内置多入站协议桥接、L0–L3 审批与 `full_bypass`、`Ultra` / `UltraCode` 多智能体协作、Shadow Git 一键回滚与端口反代预览，并包含：
  - **隐藏空白 Work 会话、三引擎通用 AI 标题与供应商「获取模型列表」界面优化（v2.9.1）**：隐藏侧栏「项目」与「对话」中未动过的空白会话（含旧版 `last_seq=1` 仅含 `session.state_changed` 的空行），新建工作 / `+` 优先复用当前空白草稿，放宽空会话工作区重绑，并在 `mewhubd` 启动与建会话时清理超时遗留空会话；跨 **Codex CLI**、**Claude Code** 与 **OpenCode** 接入通用 AI 标题生成（`has_history` / `title_source`、Vault Bridge 无污染 `_title_` 临时调用、原生 `OnTitleUpdated` 回调、首轮问候语在第 2 轮自动升级、手动重命名保护、启动与同步后遗留缺标题回填、本地化兜底标题与纯 OAuth 客户端回退）；重绘自定义供应商模型列表区域与选择弹窗（全宽 `SettingsGroup` 卡片、加载态按钮、Base URL 校验与尾部路径剥离、ID/名称双字段搜索、非空筛选全选修复、「已添加」胶囊标签及键盘内边距适配）
  - **可自定义思考强度、`Persistent` 档位、`UltraCode` 多智能体开关与云端模型同步（v2.9.0）**：重绘模型编辑器能力与内置工具开关（动画卡片与分段胶囊替代 M3 `FilterChip`/`SegmentedButton`）；支持逐模型自定义思考强度（`Low` / `Medium` / `High` / `XHigh` / `Max`，默认四档）以及 GPT 专属 **`Persistent`** 档位（动态显现、对话端自动过滤与钳制、OpenAI Responses `experimental.persistent` 与网关兼容回退）；云电脑端区分推理档位与协作模式——**Codex CLI** 在 `Max` 与 `✦ Ultra` 之间提供 `Persistent`（兼容 `0.180.0` `x-codex-turn-metadata` 与 `unsupported_tool_type` 回退至 `max`），**Claude Code** 与 **OpenCode** 移除推理列表中的 `Ultra`，改为与思考强度正交的独立 **`UltraCode`** 多智能体协作开关；支持将逐模型思考强度与能力指纹（`models_fingerprint` / `model_entries`）同步至云电脑，并在模型或配置变更后于 API Key 行、提示条、密钥弹窗与同步总览页提供 **「一键同步」**
  - **首次引导视觉精修、手势锁定与移动端软键盘修复（v2.8.1）**：重构第 1 页品牌视觉（透明徽章 `icon_fg.png` 置入连续超椭圆底座与星轨光环、编辑风品牌字标组合、1+2 Bento 三联卡片与清爽单行文案、柔和发光主按钮）；为 `PageView` 启用 `NeverScrollableScrollPhysics` 锁定仅通过按钮翻页，并接入 `PopScope` 系统返回键处理（优先收起键盘、逐页退回）；修复第 3 页移动端软键盘弹出时的页面压缩、布局跳变与输入法自动弹出/取消问题（`resizeToAvoidBottomInset: false` + `_KeyboardLiftStage` + 显式 `FocusNode` + 后缀按钮 `ExcludeFocus`）
  - **三页高质感首次引导、自定义端口连接重构与 WebDAV 选择性备份修复（v2.8.0）**：重写无滚动自适应三页初次启动引导（MewHub 品牌页 → 开源仓库与云端 Codex CLI / Claude Code / OpenCode 展示页 → ZaKoAPI `https://api.zakoapi.ai` 官方网关接入与激活页，`跳过` 仅在第 3 页右上角显示）；重构 `WorkNodeConnectPage` 为四层无嵌套线条极简布局并新增独立 `1–65535` 自定义端口输入框（双向同步与预设切换）；修复大体积 WebDAV 备份在「确认」阶段卡死及连接中断（禁用 `bufferOutput` 逐片 `flush()`、独立 `HttpClient`、瞬态自动重试、`PROPFIND` 校验及准确的失败阶段指示），并新增覆盖核心设置、对话/收藏/记忆、云电脑节点与远端工作（含密钥）、附件与用量的选择性备份弹窗（支持全量/轻量预设与大包 Isolate 压缩）
  - **交互打磨、节点级沙盒联网与会话级变更统计（v2.7.1）**：将沙盒联网开关上移为节点级配置（默认开启，`PUT/PATCH /api/v1/node/config` + 节点详情页 `允许沙盒联网与实时网页搜索`）；精简项目编辑弹窗与三处冗余编程引擎条；侧栏「新建工作」始终创建无项目（`_none`）会话，移除项目标题未标注橙色脏工作区圆点；统一前台会话未读自动清除、`_pendingRemoteReadSeqs` 断线重试与常驻「标为已读 / 此项目内已读」菜单；新增时间轴内联 **`WorkLiveStatusIndicator`** 实时状态指示（`思考中…` / 推理预览 / 执行工具 / 等待审批）；统一文案为 **「项目变更」**，新增会话基线 `DiffTreeToWorkingTree` 差异统计并在零变更或回滚时自动隐藏卡片与清空旧 diff
  - **三引擎稳定性、桥接与 Work Mode 修复（v2.7.0）**：修复 **OpenCode v2.6.7** `strings.Builder` 堆崩溃、`session/resume` 零重放、`patchText`/`multiedit` 差异解析与子智能体关联；隔离 **Claude Code 2.1.358** `/fork` 会话、修复策略拒绝对话收尾、`TodoWrite` 计划同步与风险上限；打通 **Codex CLI 0.180.0** `additional_tools`/`namespace` 扁平化、`elicitation` 表单、collab 单智能体归并与 `/undo` 检查点映射；强化内置 Web MCP（DuckDuckGo `202`→`lite` 回退、`socks5h`/SSRF 校验、`2025-11-25` 协商）、协议桥接与金库持久化/数字 HLC 排序；消除 `_node` 广播风暴、`pendingSteerHandoff` 死锁与孤儿运行态，修复 Flutter SSE/WS 鉴权、队列阻塞、审批表单、Diff/Git 状态与子智能体刷新
  - **UX 升级与交互打磨（v2.6.0）**：时间轴合并单卡项目变更汇总（运行态折叠条 + 完成态统计与前 5 文件折叠/展开，移除冗余「审阅 Diff」按钮）；Codex 风格两段式侧栏（「项目」支持置顶排序，「对话」扁平列表默认分页 15/30 条 + 搜索穿透）；输入框上方新增项目/分支选择器（智能隐藏无分支/非 Git 分支菜单、空会话原地重绑、远端追踪分支智能 checkout）；合成器 `LayerLink` 贴合弹出层消除键盘收起分离
  - **紧凑运行微胶囊与云端消息队列（v2.5.0）**：顶部 `MissionPlanPill` 精简为状态微胶囊（`运行中`/`等待审批`/`等待输入`/`排空中` + 一键停止）；输入框移除 `[⑂ 纠偏]` 并在全状态统一保留发送按钮，上方悬浮 `WorkCloudQueueBar` 提供图标化纠偏 / 编辑 / 删除与多条叠层 FIFO 弹窗；服务端 SQLite `session_queue` 支持重连同步与自动出队，并提供三引擎通用纠偏（原生 `SteerTurn` + Interrupt-and-Resume）
  - **内置 OpenCode 第三智能体（v2.5.0）**：默认 `:8447` / watchdog `:8448` / `/opt/mewhub-opencode` / `mewhubctl-opencode`；采用 `acp-v1` + `run-json-v2` 回退、会话级 `XDG_STATE_HOME` 隔离、`opencode.json` Vault Bridge、18 条斜杠命令（`/init` → `AGENTS.md`，`/ps` 保持 Codex 专属）与独立 `opencode_version` 上报
  - **节点系统监控与远端存储清理**：径向仪表盘 + `fl_chart` CPU/内存趋势折线图与核心规格；工作区项目缓存清理、`_none` 临时文件预览清理、Blobs/Staging/归档会话与 SQLite `VACUUM` 维护
  - **跨端性能优化（v2.5.0）**：SQLite WAL 模式、O(1) 增量事件归约、350ms 落盘防抖 + 16ms 刷新合并、`StreamingReveal` 稳定前缀与 ~42fps 节流、`MarkdownView`/`CodeBlock` 缓存、桌面端禁用 `BackdropFilter` 与时间轴懒加载 `SliverList.builder`
  - **按节点自适应斜杠命令与智能自动更新**：自动切换 Codex CLI / Claude Code / OpenCode 斜杠命令面板；CDN 静态清单 + `ETag` `304` 抗限流检查、`[6h–720h]` 自动更新与 `already_up_to_date` 防重复更新保护
  详见 [**远端工作模式部署与使用指南**](docs/work-mode.md)
- **其它**：翻译、绘图、朗读（Linux 自动禁用）、标题与追问建议自动生成、用量统计、WebDAV 备份中心与本地备份、浅色 / 深色 / 六种主题色、中英双语、平板双栏布局

### 安全与隐私

- API Key、WebDAV 密码、MCP 请求头存放在系统钥匙串 / Android Keystore，不写入普通文件
- 所有数据只在 App 沙盒内；没有统计和广告；只会请求你配置的地址
- 默认只允许 HTTPS，明文 HTTP 仅限本机回环地址（本地模型）；自签远端工作节点支持 SPKI 指纹校验与端到端加密同步
- 权限按需申请：相机、相册、通知都只在你使用对应功能时询问

### 安装

到 [Releases](https://github.com/mizaawa/mewhub/releases) 下载：

- **Android**：大多数手机选 `arm64-v8a.apk`，不确定就选 `universal.apk`
- **iOS**：`ios-unsigned.ipa` 未签名，用 AltStore / SideStore / Sideloadly / TrollStore 安装（会用你自己的 Apple ID 重新签名）
- **Windows x64**：`MewHub-2.8.1-windows-x64.zip` 便携版，解压后直接运行
- **Linux x64**：`MewHub-2.8.1-linux-x64.tar.gz`，内含 `bundle/`、`mewhub.desktop` 与应用图标 `icon.png`
- **macOS**：`MewHub-2.8.1-macos.zip` 为未签名 `MewHub.app`；首次打开请右键 → **打开（Open）**，或在终端执行 `xattr -cr MewHub.app`
- **远端工作模式服务端（Linux / macOS）**：推荐在 App 内使用 **SSH 一键自动部署**，或在服务器执行一键安装脚本（支持 `--agent codex|claude|opencode`），详见 [docs/work-mode.md](docs/work-mode.md)：

```bash
curl -fsSL https://github.com/mizaawa/mewhub/releases/latest/download/install-work.sh | bash -s -- --port 8443
```

### 开发

```bash
flutter pub get
flutter analyze
flutter test
flutter run
```

需要 Flutter 3.47+ / Dart 3.13+。Android 最低 7.0（API 24），iOS 最低 15.0；桌面端支持 Windows x64、Linux x64 与 macOS（Windows / Linux 本地数据库使用 `sqflite_common_ffi`）。

### 发布新版本

1. 修改 `pubspec.yaml` 的 `version`
2. 打标签并推送：`git tag v2.8.1 && git push origin v2.8.1`
3. `Release` 工作流等待 Android、iOS、Windows、Linux、macOS 与四架构 `MewHub-WorkPack`（Linux/macOS）全部构建通过后，将全部产物与合并后的 `SHA256SUMS.txt`（及各平台校验文件）上传到草稿并逐一核验服务端 Digest，通过后才公开版本。如需单独发布服务端拓展包热修，可推送 `work-v2.8.1.1` 标签（自动以 `--latest=false` 发布，不影响旧版 App 更新检查）。

若有一端失败，在 Actions 中重跑失败的任务即可；不要在 Releases 页面提前公开草稿。已公开版本的附件不会被工作流覆盖。

首次发布前，在仓库 Settings → Secrets and variables → Actions 中配置以下四个 Secrets（以及可选的拓展包签名密钥）。CI 主分支 APK 和 Release APK/AAB 都使用同一份 JKS；缺少任意一项时构建会失败，避免发布无法覆盖升级的临时签名包。

| Secret | 说明 |
|---|---|
| `ANDROID_KEYSTORE_BASE64` | JKS 文件的单行 Base64；PowerShell：`[Convert]::ToBase64String([IO.File]::ReadAllBytes((Resolve-Path .\release.jks)))` |
| `ANDROID_KEYSTORE_PASSWORD` | keystore 密码 |
| `ANDROID_KEY_ALIAS` | key 别名 |
| `ANDROID_KEY_PASSWORD` | key 密码 |
| `WORKPACK_ED25519_PRIVATE_KEY` | （可选）WorkPack 清单 Ed25519 签名私钥（Base64 或 Hex）；未配置时自动跳过 `.sig` 生成，仍保留严格 SHA-256 校验 |

请保管并备份原始 JKS 和密码，以后的版本继续使用同一密钥；如果已有正式签名密钥，应沿用原密钥。此前用临时 debug 签名安装的 APK 切换到固定签名时仍需卸载一次，此后同签名且 `versionCode` 不低于已安装版本即可覆盖升级。PR 只检查 debug 签名构建，不上传可安装的 APK。

如果还没有 JKS，可执行一次 `keytool -genkeypair -keystore release.jks -storetype JKS -alias mewhub -keyalg RSA -keysize 4096 -validity 10000` 创建，再将同一文件和密码保存为上面的 Secrets。CI 和 Release 使用各自的构建号；跨两种渠道安装时还需确认新 APK 的 `versionCode` 更高。

---

## English

MewHub is a multi-provider AI chat client and remote agentic coding workspace inspired by [RikkaHub](https://github.com/rikkahub/rikkahub), rebuilt in Flutter for **Android, iOS, Windows, Linux, and macOS**, with a milk-white theme and motion throughout.

> **Ad · [Zako AI](https://zakoapi.ai)**: Select Zako AI under Settings → Providers and enter your API key. The preset uses `https://api.zakoapi.ai` without a `/v1` suffix.

**Highlights:** native OpenAI Chat / OpenAI Responses / Anthropic / Gemini streaming; any compatible gateway with custom URLs, headers, bodies and key rotation; reasoning controls mapped per vendor; agent tool loop with web search, page reading, memory and MCP, with in-chat drawers to toggle MCP servers, modes, lorebooks and quick messages; opt-in local 2D/3D coordinate plotting; vision and document attachments with a RikkaHub-style cropper; parallel background chats with Android streaming and completion notifications; history pinning, swipe-to-delete/undo, scoped search, branches, forks, favorites, context compression, and usage stats; SillyTavern card/lorebook import; translation, image generation, TTS (guarded on Linux), WebDAV backup center, multi-code QR transfer (with Windows/Linux paste & JSON import fallback); light/dark themes with six accents, Chinese and English.

**Desktop Support & Shortcuts (v2.2.0):** Native **Windows x64** (`.zip`), **Linux x64** (`.tar.gz` with `bundle/`, `mewhub.desktop`, and `icon.png`), and **macOS** (unsigned `MewHub.app` `.zip`) builds featuring a collapsible 3-pane PC layout, centered readable columns, desktop scrollbars, right-click context menus, IME-safe `Enter` send / `Shift+Enter` newline, and `sqflite_common_ffi` on Windows/Linux. Shortcuts: `Ctrl/Cmd+Shift+W` (toggle Chat/Work), `Ctrl/Cmd+N` (new chat/task), `Ctrl/Cmd+,` (Settings).

**Remote Work Mode (v2.9.1):** Drive an AI coding workspace with **OpenAI Codex CLI** (`:8443`), **Anthropic Claude Code** (`:8445`), and **OpenCode** (`:8447`) running as isolated single-agent instances on your own Linux/macOS VPS, NAS, or Docker host. v2.9.1 hides untouched empty Work sessions in **Projects** and **Chats** (including legacy `last_seq=1` `session.state_changed`-only rows), reuses active empty drafts on New Work / `+`, relaxes empty-session workspace rebinding, and prunes stale abandoned empty sessions in `mewhubd`; adds universal AI conversation title generation across **Codex CLI**, **Claude Code**, and **OpenCode** (`has_history` / `title_source`, metrics-clean `_title_` Vault Bridge calls, native `OnTitleUpdated` hooks, 2-turn greeting upgrades, manual rename protection, startup/post-sync legacy backfill, localized fallback titles, and OAuth-only zero-timer client fallback); and polishes the custom provider Fetch Model List UI (full-width `SettingsGroup`-matched card, loading spinner on empty-state button, Base URL validation with trailing `/chat/completions` or `/responses` stripping, ID+name search, non-vacuous Select All/Clear, `Added` pill badge, empty filter state, and keyboard padding). Builds on v2.9.0's redesigned `ModelEditSheet` capability and built-in tool switches (bespoke animated cards and segmented pill selector replacing M3 `FilterChip`/`SegmentedButton`), customizable per-model thinking intensities (`Low` / `Medium` / `High` / `XHigh` / `Max`, default 4) plus GPT-exclusive **`Persistent`** (dynamic reveal, Chat UI filtering/clamping, and OpenAI Responses `experimental.persistent` with gateway compatibility fallback), orthogonal Cloud PC thinking effort vs multi-agent coordination (**Codex CLI** keeps `✦ Ultra` with `Persistent` between `Max` and `Ultra` plus `0.180.0` `x-codex-turn-metadata` / `unsupported_tool_type` fallback to `max`; **Claude Code** and **OpenCode** remove `Ultra` from the effort list and add an orthogonal **`UltraCode`** multi-agent coordination switch), and per-model capability/intensity sync (`models_fingerprint` / `model_entries`) with one-click **Sync to cloud** controls in API Key / Config Sync rows, callout banner, `_ProviderApiKeyDialog`, and `WorkSyncOverviewPage`; v2.8.1's `OnboardingPage` Page 1 redesign (transparent `icon_fg.png` medallion on a continuous squircle with orbital rings, editorial brand lockup, 1+2 Bento triptych with clean single-line copy, and a softly glowing CTA), locked button-only `PageView` navigation (`NeverScrollableScrollPhysics`) plus `PopScope` system Back handling, and Page 3 mobile soft-keyboard fix (`resizeToAvoidBottomInset: false`, `_KeyboardLiftStage`, explicit `FocusNode`, and `ExcludeFocus` on suffix buttons); v2.8.0's non-scrolling 3-page `OnboardingPage` (Brand → Repo & Cloud Agents → ZaKoAPI `https://api.zakoapi.ai` gateway activation with Page-3-only Skip), redesigned 4-tier hairline `WorkNodeConnectPage` with a dedicated `1–65535` custom port field (bidirectional sync), and root-cause fix for WebDAV upload stalls/aborts at `Finalize` (`bufferOutput = false`, per-chunk `flush()`, fresh `HttpClient`, transient retries, `PROPFIND` check, and `failedPhase` stepper accuracy) plus a selective backup modal covering settings, chats/bookmarks/memories, Work Mode nodes/sessions/events/secrets, attachments, and usage stats (with Full/Lite presets and `Isolate.run` ZIP encoding); v2.7.1's node-level sandbox network toggle, streamlined project edit sheet, unified unread sync, inline `WorkLiveStatusIndicator`, and session-scoped **Project changes** diff tracking; v2.7.0's live 3-agent hardening, built-in Web MCP (`2025-11-25`), E2EE vault sync (`X25519 + AES-256-GCM + Ed25519`), protocol bridge resilience, **Server Deployment Center** (`/work/deploy`), L0–L3 approvals plus `full_bypass`, `Ultra` multi-agent orchestration, Shadow Git checkpoints, compact **`MissionPlanPill`**, server-backed **Cloud Message Queue**, live **Node System Telemetry**, **Storage & Data Management Suite**, engine-aware slash commands, smart CDN/`ETag` auto-update (`pack_version: 2.9.1`), and cross-platform performance upgrades. See [**docs/work-mode.md**](docs/work-mode.md).

**Reading and export:** Long-press to copy selected visible text, copy the full Markdown source, or select the message. Tap the subtitle to switch models. Swipe left in chat for a full-screen, searchable map anchored to the current turn. Swipe right to return to your draft. Swipe right from the left edge of chat for conversation history. Use the top menu to export selected messages as Markdown or PNG. Reasoning is opt-in.

**Privacy:** keys live in the OS Keychain / Android Keystore (non-data-protection keychain on unsigned macOS builds); data stays in the app sandbox; no analytics; requests go only to endpoints you configure.

**Install:** download packages for Android (`.apk` / `.aab`), iOS (`ios-unsigned.ipa`), Windows (`windows-x64.zip`), Linux (`linux-x64.tar.gz`), and macOS (unsigned `macos.zip` — right-click → **Open** or `xattr -cr MewHub.app`) from [Releases](https://github.com/mizaawa/mewhub/releases), or deploy the Remote Work Mode server via SSH Auto-Deploy or `curl -fsSL https://github.com/mizaawa/mewhub/releases/latest/download/install-work.sh | bash -s -- --port 8443` (supports `--agent codex|claude|opencode`; see [docs/work-mode.md](docs/work-mode.md)).

**Build:** `flutter pub get && flutter test && flutter run` (Flutter 3.47+). Go server tests: `cd server && go test -race ./...`. Push a `vX.Y.Z` tag to release Android, iOS, Windows, Linux, macOS, and `MewHub-WorkPack` together (or `work-vX.Y.Z.N` for a standalone WorkPack hotfix with `--latest=false`).

## License

[AGPL-3.0](LICENSE). MewHub's feature set follows RikkaHub (AGPL-3.0); the code here is an independent Flutter implementation.
