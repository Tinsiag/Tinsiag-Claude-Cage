# Windows 桌宠（Cage Companion）

Cage 的 Windows 客户端可以在桌面上常驻一只桌宠，兼容 Codex 桌宠格式（`pet.json` + 8 列 9 行精灵图）。Claude 操控这台电脑时，桌宠会切换到对应动作，旁边的气泡实时显示进度，屏幕四周亮起柔和的氛围光；控制结束后，桌宠回到原位继续待机。

> 当前阶段：桌宠、气泡、输入面板和氛围条已完成，可通过独立开发程序用模拟事件完整测试。真实的 Claude 桌面控制事件、补充消息通道和暂停/接管拦截还没有接入 Cage 后端（见文末）。

## 开关

和 Codex 的桌宠开关一样，有两个入口，状态互相同步：

- 托盘菜单：「显示桌宠」（可勾选）。
- 设置 → 外观 → 桌宠：显示桌宠、当前桌宠、桌宠大小、屏幕四周氛围光、导入 Codex 桌宠…。

第一次打开开关时如果还没有桌宠，会先让你选择一个桌宠文件夹，例如 `~/.codex/pets/<id>`。导入时只复制 `pet.json` 和它声明的精灵图，原文件夹不会被修改。导入的桌宠存放在 `%USERPROFILE%\.claude-cage\companion\pets`，设置保存在同目录的 `settings.json`。

## 在终端中使用

不打开 Cage 窗口也能使用桌宠。开关处于打开状态时，在 Windows Terminal 等终端运行 `cage claude` 或 `cage <账号名>` 进入交互会话，桌宠会自动出现，气泡、输入面板、氛围条以及暂停和接管都可以使用。

- 多个终端共用一只桌宠。最后一个 `cage claude` 退出或终端关闭后，桌宠随之离开。
- 打开 Cage 窗口后，由窗口显示桌宠，终端的桌宠自动让位；Cage 退出而终端仍在时，桌宠会回来。
- 双击桌宠会打开 Cage 窗口。
- 在桌宠菜单中选择「关闭桌宠」会关掉同一个开关，之后运行 `cage claude` 也不再显示。首次导入桌宠、重新打开开关和调整设置仍需在 Cage 窗口中完成。
- `cage claude -p`、管道调用和 `cage claude mcp` 之类的子命令不会显示桌宠。

## 桌宠的交互

| 操作 | 效果 |
| --- | --- |
| 单击 | 展开或收起输入面板 |
| 双击 | 打开对应的 Cage 会话（预留） |
| 拖动 | 移动位置，下次按这个位置出现 |
| 右键 | 快捷菜单：输入框、暂停、继续、立即接管、回到右下角、关闭桌宠 |
| 输入面板 Enter / Shift+Enter / Esc | 发送 / 换行 / 收起；输入法正在组字时按 Enter 不会发送 |

桌宠和气泡不会抢占焦点，也不会出现在任务栏和 Alt+Tab 中。桌宠的透明像素可以点穿，气泡和氛围条完全点穿。

## 动作与状态

| Claude 状态 | 动画 | 氛围光 |
| --- | --- | --- |
| 开始控制 | waving | 浅蓝淡入 |
| 截图、查看显示器或窗口 | review | 浅蓝 |
| 等待下一步决策 | waiting | 淡紫呼吸 |
| 点击、移动、拖动、滚动 | running | 蓝紫流动 |
| 输入文字、按键 | running | 浅青 |
| wait（等待加载） | waiting | 暗淡蓝 |
| 等待用户确认 | waving，然后 waiting | 浅金 |
| 暂停 | idle | 灰蓝 |
| 接管 | idle | 立即淡出 |
| 成功 / 失败 | jumping / failed | 浅绿 / 珊瑚色，短暂显示 |
| 避让鼠标目标 | running-left / running-right | — |

同一动画不会重新从第一帧开始播放；两个循环动画之间的切换至少间隔 600 ms，并且只在帧边界上切换，所以连续的 screenshot、click 不会让桌宠闪烁。每帧时长默认按源 GIF 计算（GIF 总时长 ÷ 帧数），月薪喵的 review 是 87 ms，waving 是 390 ms。

## 截图排除

正式模式下，桌宠、气泡、输入面板和氛围条都设置了 `WDA_EXCLUDEFROMCAPTURE`。用 desktop-control 插件同样的截图方式 `Graphics.CopyFromScreen` 实测过：开启后截图里看不到这些窗口，Claude 不会看到自己的桌宠。开发调试程序的「系统」页可以重新验证，并把对比截图保存下来。

## 独立开发调试程序

调试程序不需要 Claude 账号、虚拟机或 Cage 后端，也不会影响正在运行的 Cage。它只产生模拟事件，不会操作其他软件，也不会输入任何文字。

```powershell
.\scripts\run-companion-dev.ps1               # 构建并启动，自动导入桌宠
.\scripts\run-companion-dev.ps1 -Workflow     # 启动后播放完整工作流程
.\scripts\run-companion-dev.ps1 -CaptureVisible   # 让截图能看到桌宠，便于视觉检查
.\scripts\run-companion-dev.ps1 -SelfTest -ExitAfter 5   # 导出帧检查图、验证截图排除、记录资源占用
dotnet run --project .\desktop\windows.companion.dev\Cage.Companion.Dev.csproj
```

脚本按以下顺序查找桌宠：`-PetDir`、`$env:CAGE_COMPANION_PET_DIR`、与本仓库同级的 `YueXinMiaoPet\hatch-coding-cat-gif\final`、`~\.codex\pets\coding-cat-gif`。它会把桌宠复制到 `%LOCALAPPDATA%\Cage\companion-dev`。内部 id 为 `coding-cat-gif` 的桌宠显示名为「月薪喵」。桌宠素材不会提交到仓库。

自动化测试（精灵图解析、pet.json 校验、动画防抖、状态机、消息队列、氛围光接缝、脱敏）：

```powershell
$env:CAGE_COMPANION_TEST_PET = 'D:\path\to\pet-folder'   # 可选：同时校验一套真实素材
dotnet run --project .\desktop\windows.companion.tests\Cage.Companion.Tests.csproj
```

## 代码结构

- `desktop/windows.companion/`：桌宠库（Cage.Windows 引用）。包括 `CompanionController`、`CompanionStateMachine`、`PetAnimator`、`CompanionWindow`（桌宠）、`CompanionBubble`、`CompanionInput`、`AmbientBorder`/`AmbientRenderer`、`DisplayManager`，以及 `Pets/`（Codex 格式加载、WIC 解码 WebP）。
- `desktop/windows/CompanionHost.cs`：开关、导入和设置页的 `companion` 原生消息。
- `desktop/windows/TerminalCompanion.cs`：`Cage.exe --companion`，终端使用的无窗口桌宠。由 `internal/workbench/host_cli_pet_windows.go` 启动，通过 `cage.exe companion-bridge`（`internal/workbench/companion_bridge.go`）收发事件和请求，代替工作台页面。
- `desktop/windows.companion.dev/`：调试面板与模拟事件源 `MockEventSource`。
- `ui/src/desktop-pet-settings.jsx`：设置页的「桌宠」一节。

事件来源和会话通道都是接口：`ICompanionEventSource` 和 `ICompanionChannel`。模拟源和将来的真实来源驱动的是同一套控制器。

## 尚未接入

- 真实事件：需要在 hostbridge 的 `Approve` 包装处产生工具开始、完成和失败事件，并在 `cli_channel.py` 的 PreToolUse 钩子里记录 `tool_name` 和 `session_id`，再把 `MessageDisplay` 文本推送给桌面客户端。
- 补充消息和暂停/接管：在 PostToolUse 钩子里用 `additionalContext` 送达补充消息；暂停和接管由 hostbridge 的审批包装拒绝新的桌面操作来实现。在这些接好之前，输入面板会显示「未绑定会话」，Cage 中的暂停和接管不会真正停止任何操作。
