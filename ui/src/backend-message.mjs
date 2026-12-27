import { translate } from "./message-catalog.mjs";

const JOB_NAMES = new Set([
  "修改主机名",
  "重建本机虚拟机",
  "启动环境",
  "停止环境",
  "准备环境",
  "应用设置",
  "连接项目目录",
  "迁移环境目录",
  "恢复配置",
  "应用资源配置",
  "检查联网条件",
  "恢复联网",
  "应用代理节点",
  "恢复代理连接",
  "更新环境组件",
  "更新环境工具",
  "安装 Claude Desktop",
  "更新 Claude Desktop",
  "打开 Claude Desktop",
  "关闭 Claude Desktop",
  "安装应用",
  "更新应用",
  "卸载应用",
  "打开应用",
  "关闭应用",
  "迁移设备",
  "重置环境与换机",
  "恢复旧环境",
  "导出环境",
  "导入环境",
  "本次操作",
]);

// The controller sends this placeholder when replaying a sign-in terminal.
export const signInHistoryHint = "邮箱验证码请填回原登录网页。只有 Claude Code 授权码才填入终端。";
export const terminalLimitMessage = "最多同时运行 {0} 个终端，请先关闭或归档不用的会话";

const componentUpdateStates = [
  "正在更新环境组件，外网暂时关闭",
  "组件清单缺失或更新中断，正在恢复环境组件，外网保持关闭",
];

const progressTemplates = [
  [/^正在下载并安装 (.+)，可在操作详情查看进度…$/, "正在下载并安装 {0}，可在操作详情查看进度…"],
  [/^正在把 (.+) 更新到官方最新版本，可在操作详情查看进度…$/, "正在把 {0} 更新到官方最新版本，可在操作详情查看进度…"],
  [/^正在打开 (.+)…$/, "正在打开 {0}…"],
  [/^正在关闭 (.+)…$/, "正在关闭 {0}…"],
  [/^正在卸载 (.+)…$/, "正在卸载 {0}…"],
  [/^正在把旧 Ubuntu 环境原样移到 (.+) …$/, "正在把旧 Ubuntu 环境原样移到 {0} …"],
  [/^正在准备 (.+) 安装材料$/, "正在准备 {0} 安装材料"],
  [/^正在准备 (.+) 官方系统镜像…$/, "正在准备 {0} 官方系统镜像…"],
  [/^正在准备 (.+) 镜像$/, "正在准备 {0} 镜像"],
  [/^正在迁移环境数据 · ([\d.]+) \/ ([\d.]+) GiB$/, "正在迁移环境数据 · {0} / {1} GiB"],
];

const deviceValueMessages = [
  ["实际值：", "实际值：{0}"],
  ["检测到软件渲染：", "检测到软件渲染：{0}"],
  ["虚拟 GPU 驱动：", "虚拟 GPU 驱动：{0}"],
];

const memorySnapshot = "本次瞬时采样：可用物理内存 {0}，系统提交余量（提交上限减已提交量）{1}";

// Messages of an environment export or import that name a value.
const packageMessages = [
  [/^导出包约 ([\d.]+) GiB，所选磁盘只有 (\d+) GiB 可用空间$/, "导出包约 {0} GiB，所选磁盘只有 {1} GiB 可用空间"],
  [/^导入需要约 (\d+) GiB 可用空间，环境存储所在磁盘只有 (\d+) GiB$/, "导入需要约 {0} GiB 可用空间，环境存储所在磁盘只有 {1} GiB"],
  [/^导出包由 Cage (\S+) 创建，本机是 (\S+)，请先更新本机的 Cage$/, "导出包由 Cage {0} 创建，本机是 {1}，请先更新本机的 Cage"],
  [/^导出包来自 (\S+) 处理器的电脑，不能在本机的 (\S+) 处理器上使用$/, "导出包来自 {0} 处理器的电脑，不能在本机的 {1} 处理器上使用"],
];

// Codes of the browser's SSH connection failures (internal/workbench/
// browser_ssh.go). Each is translated once as a whole message, whatever
// operation failed; see the coded failure rule in localizeBackendMessage.
export const browserSSHFailureCodes = [
  "browser.ssh.forward",
  "browser.ssh.host_key",
  "browser.ssh.auth",
  "browser.ssh.refused",
  "browser.ssh.timeout",
  "browser.ssh.unreachable",
  "browser.ssh.handshake",
  "browser.ssh.interrupted",
  "browser.ssh.config",
  "browser.ssh.failed",
];

// Browser control failures while a tab is opening (internal/workbench/browser_client.go
// and safety.go). Translated once per code, like the SSH failures above.
export const browserControlFailureCodes = [
  "browser.control.timeout",
  "browser.control.busy",
  "browser.control.starting",
  "browser.control.unavailable",
  "browser.control.gateway_timeout",
  "browser.control.tab_open",
];

export const backendMessageKeys = [
  ...browserSSHFailureCodes,
  ...browserControlFailureCodes,
  "app.version.certificate",
  "app.version.forbidden",
  "app.version.timeout",
  "app.version.interrupted",
  "app.version.invalid",
  "app.version.failed",
  "app.download.forbidden",
  "下载桌面应用安装包",
  // A running VM whose base share unmounted. Restart is not implied.
  "基础共享已脱挂：客机看不到宿主刚写入的共享探针，期间写入会落在环境自己的磁盘上",
  "可在线恢复基础共享并重新检测，现有终端会保留",
  "基础共享路径已变化，请核对原目录后重试",
  "基础共享连接仍在运行，请检查挂载状态后重试",
  "无法确认客机共享目录为空且未被占用，请先检查并导出目录中的文件，再重试",
  "无法建立基础共享连接，请检查环境控制通道",
  "基础共享连接已结束，请检查目录和挂载状态",
  "share.unmounted",
  "容器文件共享连接失败",
  "请重试启动。若仍失败，请管理员检查服务器的 FUSE 挂载和 AppArmor 拒绝记录。",

  "客机磁盘空间不足，无法保存浏览器主页。请在设置的“环境与恢复”中查看客机磁盘用量并清理 APT 安装包缓存，再重新检测。",
  "无法读取客机磁盘用量",
  "安装包缓存未能清理，请确认 APT 空闲后重新盘点",
  "清理预览已失效，请重新盘点并选择缓存",
  "正在执行自动完整重检，通过后恢复联网",
  "自动重检正在等待当前操作完成",
  "自动重检正在等待环境就绪",
  "自动重检正在等待内置代理就绪",
  "自动重检正在等待内存压力缓解",
  "自动重检正在等待客机内存压力缓解，缓解后会继续检查",
  "自动重检正在等待主机内存压力缓解，缓解后会继续检查",
  "自动重检正在等待客机和主机内存压力缓解，缓解后会继续检查",
  "等待绑定的静态 IP 恢复",
  "检测出口已偏离绑定的静态 IP",
  "暂时无法检测出口 IP，外网保持关闭",
  "检测出口与绑定的静态 IP 一致",
  "等待客机内存缓解",
  "等待主机内存缓解",
  "等待客机和主机内存缓解",
  "等待内存缓解",
  "浏览器检查未通过",
  "自动重检正在等待后台调度",
  "账号出口不可用，请检查节点或确认切换出口。",
  "浏览器未能打开，请检查 Firefox 和环境网络。",
  "浏览器未能打开页面，请确认配置已打开。",
  "请先关闭浏览器和 Desktop。",
  "账号状态已变化，请重试",
  "此账号已绑定其他卡片，请在原卡片重新授权。",
  "登录身份与浏览器不匹配，请使用对应账号重新授权。",
  "启动 Linux 基础环境",
  "准备 Linux 环境",
  "准备 Debian 12 镜像",
  "准备 Debian 13 镜像",
  "虚拟机内存分配失败",
  "请关闭占用内存的应用，或在“计算资源”中调低内存上限后重试。",
  "Windows 可用物理内存不足 3 GiB",
  "请关闭占用内存的应用，释放内存后重试。",
  "自动模式为 Windows 和虚拟机进程预留 1 GiB。请先关闭占用内存的应用。也可在“计算资源”中手动重新输入内存上限 2 GiB 并保存，但电脑可能会卡顿。",
  "Windows 系统提交余量不足 3 GiB",
  memorySnapshot,
  "提交余量是系统提交上限减已提交量的瞬时采样，与可用物理内存分开计算，本次数值见操作详情。请关闭占用内存的应用以释放提交额度，或使用系统管理大小的页面文件后重试。",
  "可用物理内存和 Windows 系统提交余量都可能不足，且随时变化。请关闭占用内存的应用以释放内存和提交额度，或在“计算资源”中调低内存上限；提交余量持续偏低时，可改用系统管理大小的页面文件。",
  "环境存储目录已不存在，请选择一个还在的本地文件夹后再启动",
  "该账号命令名已被使用，请选择其他名称",
  "账号命令名须以字母或数字开头，最多 64 个字符，可含 -、_ 和 .。不能使用纯数字、内部 ID 或保留命令。",
  "Claude 账号登录",
  signInHistoryHint,
  // Terminal creation, Git worktrees and sign-in links.
  terminalLimitMessage,
  "后台正在退出，请重新打开 Cage。",
  "环境正在执行其他操作",
  "环境尚未就绪或正在重启",
  "无法创建终端连接",
  "独立工作树名称只能包含字母、数字、- 和 _，以字母或数字开头，最多 64 个字符，且不能全为数字",
  "只有新建的 Claude Code 终端可以使用独立工作树",
  "独立工作树需要使用官方 claude 启动命令",
  "独立工作树需要在 Git 仓库根目录打开的项目中使用，当前项目不是 Git 仓库根目录",
  "未记录这段会话的独立工作树位置，已停止打开以免在主工作区继续。请刷新会话列表后重试",
  "此项目已有同名工作树终端，请为新终端选择另一个名称",
  "请选择 Claude 官方授权链接",
  "登录终端已关闭，请重新发起登录",
  "请先启动工作环境",
  "授权回调未通过，请从原窗口重新授权。",
  "Claude Code 已退出，原终端仍在运行。请在电脑上检查登录状态，关闭该终端后再连接。",
  "请先在电脑上为此账号授权 Claude Code，再打开会话。",
  "Claude Code 换取凭据失败，请重新授权。",
  "无法连接 Claude 授权服务，请检查账号网络。",
  "Claude 拒绝了本次授权。",
  "本次登录未完成。",
  "未能确认 Claude 登录状态，请重新检查账号",
  // Environment updates and the shared app updater (internal/appupdate).
  "环境组件需要更新，请先保存浏览器和编辑器中的修改。工作台终端与磁盘保留，编辑器内终端可能结束。",
  "环境组件清单缺失或上次更新中断，请重新启动环境以重建组件清单；恢复期间外网保持关闭。",
  "环境版本暂时无法读取，请恢复连接后重试。",
  "工作台正在退出，请稍后重试工具更新。",
  ...componentUpdateStates,
  "{0}；失败时可以重试。",
  "更新源返回了无效的信息",
  "源码更新源未返回有效提交",
  "源码更新源未返回有效的提交关系",
  "更新源返回了无效的版本信息",
  "连接应用更新源",
  "请检查主机网络与系统代理；主机连接失败时还会尝试 Cage 所选代理。恢复网络后可重新检测更新。",
  "更新源返回 HTTP {0}，请稍后重试",
  "更新源请求受限，请稍后重试",
  "更新源拒绝访问（HTTP 403），请检查所选代理或稍后重试",
  "更新源找不到请求的版本或安装包（HTTP 404）。请稍后检查更新；需要手动安装时，请核对 Cage 发布页面中的对应平台文件。",
  "主机网络无法连接更新源，Cage 代理也不可用：{0}",
  "Cage 所选代理尚未配置",
  "Cage 所选代理尚未应用",
  "Cage 所选代理未运行",
  "更新代理配置无效",
  "发行包下载中断或实际大小不匹配",
  "更新下载长时间没有收到数据，已保留已下载的部分，可稍后继续",
  "发行包 SHA-256 校验失败，请重新下载",
  "更新下载已取消",
  // Manual update notices returned by the desktop launcher.
  "Linux 版本使用系统安装包更新。请保存工作、停止环境并退出 Cage，再安装新版 .deb；用户数据会保留。",
  "轻量客户端使用独立安装包更新。退出客户端后更换程序；连接配置会保留，云端任务继续运行。",
  // Windows app update stopped by a PowerShell language-mode policy.
  "系统的 WDAC 或 AppLocker 策略把 Windows PowerShell 限制为受限语言模式（ConstrainedLanguage），无法安装更新，原应用已保留。请联系设备管理员调整策略后重试。",
  // Isolation report check titles.
  "环境外出站约束",
  "终端检测通道",
  "DNS 与解析约束",
  "系统时区与语言",
  "浏览器时区与语言",
  "共享文件与宿主私有目录",
  "宿主管理接口",
  "代理故障关闭",
  "UDP 出站约束",
  "IPv6 出站约束",
  "出口符合已保存规则",
  "检测出口超出允许的国家或地区",
  "同一出口 IP 的定位结果不同（设置检测 {0}，联网检查 {1}）",
  "第三方 IP 信誉",
  "地区语言建议",
  // Proxy diagnostics summary.
  "客机公网 UDP、IPv6、ICMP：阻断",
  "业务 DNS：经选定节点转发",
  "代理基础设施 DNS：{0}（主机网络，并行查询）",
  "内置核心运行中；已读回当前节点选择",
  "中转自动切换：已启用（最终出口保持固定）",
  "内置核心未就绪；不会直连回退",
  // Device diagnostics.
  ...deviceValueMessages.map(([, key]) => key),
  // Environment export and import
  "导出环境",
  "导入环境",
  "正在写入导出包",
  "正在校验导出包",
  "正在解包并校验",
  "正在切换环境…",
  "新环境未能启动，正在换回原来的环境…",
  "新环境未能启动，已换回原来的环境：{0}",
  "这不是 Cage 导出包，请选择 .cagepkg 文件",
  "这个导出包由更新版本的 Cage 创建，请先更新本机的 Cage",
  "导出包密码不正确，或文件已损坏",
  "导出包已损坏或不完整，请重新复制文件，或在原电脑重新导出",
  "请填写导出包的完整路径",
  "找不到这个导出包，请检查文件位置",
  "该文件已存在，请换一个文件名",
  "保存位置不存在，请先选择一个已有的文件夹",
  "请把导出包保存到 Cage 数据目录以外的位置",
  "所选磁盘是 FAT32 格式，存不下超过 4 GB 的文件，请换一个磁盘",
  "这台电脑上还没有可以导出的 Linux 环境",
  "请先在本机的「设置 → 账户」设置密码，再导出或导入环境",
  "Cage 账户密码不正确",
  "密码不正确。旧环境使用导入前的 Cage 账户密码",
  ...packageMessages.map(([, key]) => key),
  "浏览器观测",
  "浏览器 UA 与 Client Hints",
  "WebGL 渲染正确性",
  "实际图形后端",
  "Canvas 渲染与读取",
  "浏览器音频设备",
  "客机主机名",
  "工作账户",
  "工作主目录",
  "系统音频设备",
  "Claude Desktop 应用",
  "Claude Desktop 内部渲染器",
  // Issue #749: local proxy node validation & migration
  "本机代理端口不能用作节点。请导入原客户端的具体节点，在 Cage 中按中转到最终出口的顺序重新配置并应用",
  "原代理链包含本机代理端口。请导入各跳的具体节点后重建代理链",
  "节点 {0} 需要迁移：{1}",
  "节点 {0}：{1}",
  // Proxy state labels
  "尚未配置",
  "尚未应用",
  "代理已停止",
  "待启动环境",
  "外网未放行",
  "正在检查",
  "已联网",
  "需要迁移代理节点",
  // Proxy import, validation & skipped-node reasons
  "配置为空或超过 8 MiB",
  "无法读取订阅内容：需要 Clash/Mihomo YAML、分享链接列表或其 Base64 编码",
  "暂不支持直接导入含 outbounds 的原生 JSON。粘贴 v2rayN 导出的节点分享链接（每行一个），或导入 Clash/Mihomo YAML。",
  "配置需要包含 1–3000 个 proxies 节点；仅含远程 provider 的配置请改为导入节点订阅链接",
  "节点名称为空或过长",
  "节点名称重复，无法确定代理链引用",
  "节点协议暂不支持",
  "MASQUE 节点暂不支持：Cage 目前不能导入 masque 协议节点，请向服务商获取同一出口的其他协议节点后重新导入",
  "Clash Verge Ninja 专用的 ninja 协议，Cage 随附的标准 Mihomo 核心无法解析，请向服务商获取同一出口的标准 Mihomo 节点后重新导入",
  "Clash Neo 专用的 nexo 协议，Cage 随附的标准 Mihomo 核心无法解析，请向服务商获取同一出口的标准 Mihomo 节点后重新导入",
  "节点服务器缺失或过长",
  "SSH 节点的 private-key 必须直接填写私钥内容，不能引用本机文件",
  "节点不能引用本机文件、网络接口或额外路由",
  "代理链必须引用同一来源中成功导入的具体节点，不能引用 DIRECT 或选择分组",
  "代理链存在循环",
  "代理链依赖的中转节点不可用或存在循环",
  "没有可导入的节点，已跳过 {0} 个；{1}",
  "第 {0} 个节点 {1}：{2}",
  "第 {0} 个节点：{1}",
  "inline provider 设置了 override 或过滤规则，暂不支持；请展开为顶层 proxies 后再导入",
  "节点字段 {0} 存在重复写法，请仅保留一种",
  "新设备已配对。",
  "最多可同时配对 8 台设备，请先移除不需要的设备",
  "未找到已配对的设备",
  "Hysteria2 字段 {0} 无效，未忽略该字段",
  "Hysteria2 字段 {0} 与 {1} 冲突",
  "旧 WebSocket 字段仅适用于 VMess、VLESS 或 Trojan 节点",
  "旧 WebSocket 字段需要显式设置 network: ws，请核对节点传输方式",
  "WebSocket 字段 ws-opts 无效，未忽略旧字段",
  "WebSocket 字段 ws-path 无效，未忽略该字段",
  "WebSocket 字段 ws-path 与 ws-opts.path 冲突",
  "WebSocket 字段 ws-headers 与 ws-opts.headers 冲突",
  "WebSocket 请求头必须为字符串映射，未忽略该字段",
  "WebSocket 请求头无效，未忽略该字段",
  "WebSocket 请求头存在大小写不同的冲突写法",
  // Share-link errors
  "分享链接的协议暂不支持；请改用 Clash/Mihomo YAML",
  "MASQUE 分享链接暂不支持：随附 Mihomo 核心的 masque 节点需要 ECDSA 客户端私钥和服务器公钥，这类链接只提供用户认证和 HTTP/3 传输参数，无法转换。Cage 目前也不能导入 MASQUE 节点，请向服务商获取其他协议的节点",
  "分享链接格式无效，缺少服务器、端口或凭据",
  "分享链接的伪装头类型暂不支持；请改用 Clash/Mihomo YAML",
  "分享链接的传输方式暂不支持；请改用 Clash/Mihomo YAML",
  "Trojan 分享链接的安全层暂不支持；请改用 Clash/Mihomo YAML",
  "VLESS 分享链接的 encryption 暂不支持；请改用 Clash/Mihomo YAML",
  "VLESS Reality 分享链接缺少公钥",
  "VLESS 分享链接的安全层暂不支持；请改用 Clash/Mihomo YAML",
  "VMess 分享链接不是 v2rayN 格式；请改用 Clash/Mihomo YAML",
  "VMess 分享链接的安全层暂不支持；请改用 Clash/Mihomo YAML",
  "Quantumult X 节点参数无效或暂不支持，请改用 Clash/Mihomo YAML",
  "Shadowrocket 分享链接含有暂不支持的参数；请改用 Clash/Mihomo YAML",
  "Shadowsocks 分享链接的 obfs 模式无效",
  "Shadowsocks 分享链接的插件暂不支持；请改用 Clash/Mihomo YAML",
  "Hysteria2 分享链接的混淆方式暂不支持",
  "TUIC 分享链接需要 uuid:password；TUIC v4 token 链接暂不支持",
  // Source DNS errors
  "订阅的节点 DNS 需要填写 HTTPS DoH 地址列表",
  "订阅的节点 DNS 最多支持 4 个 HTTPS DoH 地址",
  "订阅的第 {0} 个节点 DNS 需要远程 HTTPS DoH 地址，不支持用户名、密码或 # 路由参数",
  "订阅的第 {0} 个节点 DNS 端口无效",
  "节点 DNS 最多支持 4 个 HTTPS DoH 地址",
  "第 {0} 行节点 DNS 需要远程 HTTPS DoH 地址，不支持用户名、密码或除 #DIRECT 外的 # 参数",
  "第 {0} 行节点 DNS 不能使用本机或内网地址",
  "第 {0} 行节点 DNS 端口无效",
  "当前来源没有可保留的节点 DNS 地址，请改用手动指定",
  "请填写至少 1 个远程 HTTPS DoH 地址",
  "仅 proxy.edit 支持设置来源的节点 DNS",
  "设置 node_dns 时需要将 node_dns_mode 设为 custom",
  "node_dns_mode 为 source 或 keep_current 时不能同时提供 node_dns",
  "node_dns_mode 只能选择 source、custom 或 keep_current",
  "多个来源对同一节点域名指定了不同 DNS，无法隔离解析；请统一这些来源的节点 DNS 或移除冲突来源，原配置已保留",
  "使用订阅节点 DNS 时，节点服务器必须是具体域名或 IP，不能包含通配符或匹配规则",
  // Proxy fetch, store, core, delay & workbench errors
  "尚未选择代理节点，请在网络与代理中添加来源并选择节点",
  "还没有已应用的 Cage 代理，无法经代理下载订阅；首次导入请勾选“通过主机网络下载这份订阅”（Agent 接口传 host_download: true），或粘贴订阅内容导入",
  "代理节点尚未应用或配置不一致，请重新应用节点；外网保持关闭",
  "订阅重定向被拒绝",
  "订阅服务器必须使用公网地址",
  "代理基础设施域名无效",
  "代理基础设施 DNS 均不可用或未返回公网 IPv4；请检查主机网络后重试，未使用系统 DNS 回退",
  "代理基础设施域名解析失败",
  "代理基础设施 DNS 响应无效",
  "代理基础设施域名没有可用公网 IPv4",
  "订阅需要完整的 HTTPS 网址，不支持地址内用户名和密码",
  "订阅网址无效",
  "订阅下载失败，请检查下载路径和服务地址",
  "订阅服务器返回 HTTP {0}",
  "订阅下载中断或超过 8 MiB",
  "Cage 代理配置无效，请恢复私有配置备份",
  "代理来源配置总大小超过 32 MiB，请减少来源或节点；原配置已保留",
  "请填写 1–100 字节的来源名称",
  "更新间隔应为 0–168 小时，0 表示手动更新",
  "节点未包含在更新中",
  "订阅更新移除或跳过了当前出口或中转节点 {0}：{1}；原配置已保留，请先应用其他节点再更新",
  "请先选择有效的最终出口",
  "代理链与最终出口不一致，请重新配置代理",
  "代理链中的节点已被移除，请重新选择；原配置已保留",
  "代理链不能重复使用同一个节点",
  "导入的代理链存在循环或缺失节点，请检查来源配置",
  "账号绑定的代理节点已移除，请重新选择",
  "请至少选择一个最终出口",
  "所选节点已不存在，请刷新列表",
  "代理端口应为 1024–65535",
  "订阅来源不存在",
  "该来源包含当前代理链中的节点，请先选择并应用其他来源的节点",
  "该来源正用于当前代理链或自动切换中转组，请先选择并应用其他路由",
  "代理链配置无效，请重新配置代理",
  "最终出口必须为单个固定节点，不能使用自动切换组",
  "自动切换中转策略无效，请选择故障转移或最低延迟",
  "自动切换中转组需要指定来源或自选节点列表",
  "多跳代理链不能重复使用同一个中转来源",
  "自动切换中转组引用的来源已被移除，请重新选择；原配置已保留",
  "多跳代理链的中转节点池存在重叠，请调整各跳范围",
  "自动切换中转组最多包含 {0} 个候选节点；请改用自选节点缩小范围",
  "自动切换中转组至少需要 2 个可用中转节点",
  "自动切换中转组没有可用的中转节点，请重新选择；原配置已保留",
  "自动切换中转组包含无效节点",
  "自动切换中转组不能包含重复节点",
  "自动切换中转组中的节点已被移除，请重新选择；原配置已保留",
  "自动切换中转组不能包含最终出口或其他固定跳节点",
  "订阅更新移除了当前自动切换中转组中的全部可用节点；原配置已保留，请先调整代理链再更新",
  "订阅更新后当前自动切换中转组无可用节点；原配置已保留，请先调整代理链再更新",
  "已导入 {0} 个节点，跳过 {1} 个",
  "已更新订阅，并从中转组自动移除 {0} 个已下线候选节点",
  "node_ids 与 hops 只能填写一个",
  "订阅节点会在更新订阅时被覆盖，请在服务商处修改；只能编辑本地导入的节点",
  "服务器地址无效，请填写 IP 地址或域名",
  "节点端口应为 1–65535",
  "节点不存在",
  "名称或更新间隔无效",
  "订阅需要完整的 HTTPS 网址",
  "本地来源需要提供新的配置内容才能更新",
  "订阅来源从订阅链接更新，不能用粘贴的内容替换",
  "正在下载节点订阅…",
  "正在验证节点配置…",
  "正在应用内置代理节点…",
  "节点已应用，正在重新检查环境出口…",
  "节点已应用；启动 Cage 环境后完成联网检查",
  "代理节点已保存，外网尚未恢复；请重新检查联网条件：{0}",
  "设置已保存，外网尚未恢复；请重新检查联网条件：{0}",
  "随附的 Mihomo 核心未通过配置校验，请核对节点协议和参数；可在设置的“日志与诊断”中导出诊断包查看校验记录；原配置已保留",
  "代理核心未能完成配置校验，请重试或查看“日志与诊断”。",
  "Cage 代理端口已被占用，请更换独立端口",
  "无法启动 Cage 自带代理核心",
  "代理核心启动失败，请查看私有代理日志",
  "代理核心启动超时，请查看私有代理日志",
  "节点未载入核心；请先应用节点以载入当前列表",
  "测速超时：节点已载入核心，但 5 秒内没有收到测速地址的响应；请检查节点或上游代理",
  "测速失败：节点已载入核心，但连接节点或上游代理时出错；请检查节点或上游代理",
  "测速失败：代理核心返回 HTTP {0}",
  "测速失败：{0}",
  "代理核心未运行或无法连接；请先应用节点。{0}",
  "一次最多测速 {0} 个节点",
  "测速列表包含重复节点",
  "测速已取消",
  "Cage 代理核心操作失败（{0}）",
  "未找到可用的物理 IPv4 网卡；Cage 外网保持关闭，请连接网络后重试",
  "未找到带 IPv4 默认路由的物理或云主机网卡；Cage 外网保持关闭，请连接网络后重试",
  "未找到可用的物理 IPv4 网卡。请连接以太网或 Wi-Fi；仅有虚拟网卡的 Windows 虚拟机和云主机暂不可用。Cage 外网保持关闭",
  "所选出口网卡（{0}）不存在，外网保持关闭。请在设置中重新选择或改回自动；Cage 不会改用其他网卡",
  "所选出口网卡（{0}）未启用，外网保持关闭。请启用该网卡，或在设置中重新选择或改回自动；Cage 不会改用其他网卡",
  "所选出口网卡（{0}）没有可用的 IPv4 地址，外网保持关闭。请为该网卡配置 IPv4，或在设置中重新选择或改回自动；Cage 不会改用其他网卡",
  "所选出口网卡（{0}）不能作为出口，外网保持关闭。请在设置中重新选择或改回自动；Cage 不会改用其他网卡",
  "出口网卡名称无效。请从列表中选择，或改回自动",
  "无法读取出口网卡设置，外网保持关闭",
  "出口网卡设置无效，外网保持关闭",
  "无法读取主机网卡，外网保持关闭",
  "设置已保存，但代理核心未能按所选出口网卡重新绑定，外网保持关闭：{0}",
  "内置代理未就绪；外网保持关闭",
  "正在识别物理网卡并重新绑定代理…",
  "这份配置已经更新或不在原位置，请点击“重新检测”后再导入",
  "请在这台电脑的 Cage 窗口中导入本机代理配置；其他连接可手动上传配置文件",
  // Local proxy discovery & Surge
  "当前生效配置",
  "已保存的配置",
  "加密配置",
  "私有格式配置",
  "本机配置",
  "配置文件使用 age 加密，Cage 不会解密私有配置，无法直接导入。请从原客户端或服务商导出明文 Clash/Mihomo YAML 后通过“添加来源”导入，或手动添加节点",
  "FlClash for oixCloud 的配置以私有加密格式保存，Cage 不会解密，无法直接导入。请从服务商用户中心或客户端的导出入口取得兼容的 Clash/Mihomo 订阅或 YAML 后通过“添加来源”导入，或手动添加节点",
  "SakuraCat 的配置使用私有格式保存，Cage 不会读取或解密，也不能把它的本机代理端口当作节点。请通过 SakuraCat 支持的导出入口或服务商用户中心取得个人 Clash/Mihomo 订阅、YAML 或节点分享链接，再通过“添加来源”导入",
  "无法读取当前用户的配置目录，请重新检测或手动导入文件",
  "无法读取这份配置，请检查文件权限或改为手动导入",
  "这份配置没有可导入的节点，或格式暂不支持；请从原软件导出 Clash/Mihomo 配置",
  "这份配置没有可导入的节点；请从原软件导出含节点的 Clash/Mihomo 配置",
  "{0}。请在原软件中把节点 DNS（dns.proxy-server-nameserver）改为远程 HTTPS DoH 地址后重新导出，或在 Cage 中手动添加节点",
  "有 {0} 份节点列表未能从本机缓存读取，这些节点不会导入。可先在原软件中更新配置，再重新检测。",
  "这份 Surge 配置没有可导入的节点",
  "WireGuard 暂不支持",
  "缺少服务器或端口",
  "端口无效",
  "ShadowTLS 只支持与 Shadowsocks 搭配",
  "同时使用 obfs 与 ShadowTLS，暂不支持",
  "ShadowTLS v{0} 暂不支持（支持 v1～v3）",
  "Snell v{0} 暂不支持（支持 v1～v3）",
  "SSH 使用 Surge 钥匙串中的私钥，无法读取；请在 Cage 中手动添加 SSH 节点",
  "协议 {0} 暂不支持",
  "有 {0} 处引用了远程配置，未下载；这些节点不会导入。可在 Surge 中导出完整配置后再导入",
  "以下节点未导入：{0}",
  "{0}（{1} 个）",
  // SSH config import
  "SSH 配置已变化，请重新打开导入预览",
  "请选择 1 至 100 个 SSH 主机",
  "SSH 主机选择无效，请重新打开导入预览",
  "SSH 配置参数数量无效",
  "依赖代理、跳板机或主机名规范化，请手动配置",
  "Cage 无法保留此连接设置：{0}",
  "PreferredAuthentications 未包含 publickey，请手动选择认证方式",
  "包含暂不支持的连接选项：{0}",
  "IdentitiesOnly 无法通过导入保留，请手动选择认证方式",
  "主机名包含不支持的变量",
  "SSH 端口无效",
  "IdentityAgent 不能为空，请手动选择认证方式",
  "IdentityAgent 不支持变量展开，请填写完整的本机路径",
  "IdentityAgent 需要使用本机 Windows 命名管道",
  "IdentityAgent 需要使用符合系统长度限制的 Unix 套接字绝对路径",
  "主机名、用户名或端口不符合 Cage 连接要求",
  "最多保存 100 台远程主机，现有配置未修改",
  // Jobs & usererror
  "另一个操作仍在进行，请稍候",
  "后台正在更新，请重新打开 Cage。",
  "另一个操作仍在进行，请稍候：当前正在{0}。请等待完成，或先停止当前操作。",
  "正在准备…",
  "已取消",
  "设置已保存，后续操作已取消",
  "{0}失败",
  "环境已启动，联网检查未通过",
  "设置已保存，等待环境恢复",
  "已保存待验证的静态 IP，外网保持关闭",
  "设置已保存，环境已启动，联网检查未通过",
  "已取消：已被{0}替换",
  "设置已保存，后续操作已被{0}取消",
  "设置已保存，{0}",
  ...JOB_NAMES,
  "{0}失败：{1}。{2}",
  "{0}失败：{1}。",
  "请检查宿主机到镜像站的网络连接，或稍后继续安装。",
  "请检查宿主机到镜像站的网络连接，或稍后继续安装；已下载的部分会保留，继续安装时从断点续传。",
  "启动前的代理出口检查未通过",
  "代理出口预检未通过，首跳状态未确定，请检查宿主机经物理网卡到首跳节点端口的连接",
  "未能取得可识别的错误原因",
  "等待响应超时",
  "无法解析服务器域名",
  "服务器证书验证未通过",
  "服务器没有返回有效的加密连接响应",
  "服务器在加密连接上返回了明文 HTTP 响应，协议或端口可能不匹配",
  "系统拒绝访问所需文件或目录",
  "所需文件或程序不存在",
  "磁盘剩余空间不足",
  "目标磁盘为只读，无法写入",
  "目标服务拒绝了连接",
  "连接在返回完整结果前中断",
  "当前网络无法到达目标服务",
  "程序提前结束（退出码 {0}），未返回可识别的原因",
  "打开“操作详情”查看失败记录；仍无法处理时，请在设置中导出诊断包。",
  "请重新检测；仍失败时导出诊断包。",
  "连接恢复后会自动重试，也可手动重新检测。",
  "自动重试已停止，请手动重新检测或切换节点。",
  // Common workbench HTTP & native errors
  "本地账户尚未初始化",
  "请先解锁 Cage",
  "请先启动 Cage 环境",
  "请先启动环境",
  "环境尚未就绪",
  "环境正在执行其他操作，请稍后重试",
  "上传窗口已关闭，请重新点击网页上传按钮",
  "每个文件不能超过 2 GB",
  "文件已移动、删除或暂时无法读取",
  "文件尚未下载完成或已不可用",
  "所选本机扩展已不可用，请刷新清单",
  "Claude Desktop 尚未启动",
  "Claude Code 正在安装或更新，请等待完成后重试",
  "未找到官方 Claude Code CLI，请先在环境中安装后重试",
  "未找到官方 Claude Code CLI，可能是后台自动更新中断。请在“版本与组件”中点击“更新环境工具”重新安装；会话历史已保留",
  "至少保留一个 Desktop 实例，不能删除最后一个",
  "默认 Desktop 已删除，请从实例列表打开其他 Desktop",
  // Job progress and SSH connection messages.
  "正在安全关闭 Firefox",
  "正在重启 Cage 环境",
  "正在恢复原主机名配置",
  "正在启动并检查环境…",
  "正在测试加密 DNS…",
  "正在检查代理出口和环境隔离…",
  "需要支持虚拟化的 macOS 14 或更高版本，请使用普通账户连接。",
  "请检查远程 Mac 上的 Cage 程序、配置文件路径和访问权限。",
  "远程 Mac 的应用程序目录需要至少 2 GiB 可用空间。",
  "安装位置已变化或正在安装，请重新连接。",
  "Mac 安装包校验失败，请重新下载官方版本。",
  "Cage 已安装，但后台启动失败。请检查远程 Mac 的配置和程序版本。",
  "无法准备远程 Mac 工作台，请检查 SSH 连接和安装权限。",
  "无法获取 Mac 正式版，请检查本机到 GitHub 的连接。",
  "无法下载或校验 Mac 安装包，请检查本机网络和磁盘空间。",
  "正在停止旧 Ubuntu 环境…",
  "正在更新本机设备配置…",
  "正在重启并核对设备信息…",
  "正在读取当前环境身份并生成新硬件与系统指纹…",
  "正在客机内停止客户端、轮换系统标识并清理所选数据…",
  "正在停止环境以应用新硬件身份…",
  "正在以全新身份重新启动环境…",
  "正在准备新机配置与安全归档…",
  "正在停止当前环境…",
  "正在脱离失效的环境存储并准备重建…",
  "新机构建未完成，正在自动回滚原环境…",
  "正在从本地缓存镜像重建全新客机，可能需要数分钟…",
  "新机已验证就绪，正在彻底清理旧环境归档…",
  "新容器重建未完成，正在自动回滚原容器…",
  "正在基于固定基础镜像创建全新容器环境…",
  "正在停止当前环境以回滚旧环境归档…",
  "正在启动恢复后的容器环境…",
  "正在启动恢复后的旧环境…",
  "正在重启浏览器与编辑器组件，工作台终端保持运行…",
  "正在恢复环境组件并重建清单，工作台终端保持运行…",
  "正在更新 Firefox、编辑器和开发工具，工作台终端与磁盘保持运行…",
  "正在重新检查环境与出口，通过后自动恢复联网…",
  "正在重启环境以加载 VM 外网络门槛…",
  "正在验证代理出口…",
  "正在应用出口所在地的时区与语言建议…",
  "代理出口无法通过检查，正在启动离线环境…",
  "首次准备 Linux 环境与开发工具，可能需要数分钟…",
  "正在启动本机环境",
  "正在启动本机环境与共享文件…",
  "正在停止 Cage 环境…",
  "正在验证新出口，现有环境保持运行…",
  "正在连接项目文件夹…",
  "正在重新连接客机…",
  "出口检测暂时超时，正在重试一次；外网保持关闭…",
  "正在首次绑定此出口节点的 IP 或地区…",
  "正在验证离线约束、共享文件与系统配置…",
  "正在通过固定检测通道检查代理与 DNS…",
  "正在读取隔离浏览器的实际配置…",
  "正在演练代理失败；现有代理进程保持运行…",
  "正在核对静态 IP 或动态地区范围…",
  "正在下载 Debian 13 镜像",
  "正在启动 Linux 基础环境",
  "正在校验 Debian 镜像",
  "正在安装 Linux 基础软件包",
  "正在安装 Python",
  "正在安装 Firefox 浏览器",
  "正在安装 Node.js 24",
  "正在安装 GitHub CLI",
  "正在安装 mise",
  "正在安装 Claude Code",
  "正在安装网页编辑器 code-server",
  "正在配置桌面服务",
  "正在恢复环境存储并检查数据位置…",
  "环境存储已恢复，可以启动环境",
  "正在检查环境存储…",
  "正在安装 Tailscale，已有终端和浏览器保持运行…",
  "指定的 SSH agent 套接字不存在或无法访问，请确认对应程序正在运行",
  "指定的 SSH agent 路径不是 Unix 套接字",
  "指定的 SSH agent 套接字不属于当前用户",
  "指定的 SSH agent 套接字允许其他用户写入，请将权限改为仅自己可读写",
  "云端 Cage 协议与客户端不兼容，请更新到兼容版本",
  "云端 Cage 身份响应无效",
  "云端服务必须使用明确的本机回环地址",
  "云端服务端口无效",
  "云端 Cage 连接票据无效",
  "云端 Windows 视图凭据无效",
  "云端能力声明无效",
  "无法连接指定的 SSH agent 套接字，请确认对应程序正在运行",
  "无法连接本机 SSH agent，请启动 agent 或选择密钥文件",
  "SSH agent 通信失败，无法读取密钥列表",
  "SSH agent 中没有可用密钥。请在 agent 中添加密钥，或在主机设置中指定密码管理器的 agent 套接字",
  "指定的 SSH agent 中没有可用密钥",
  "SSH 密钥不存在或文件权限不安全",
  "无法读取 SSH 密钥文件",
  "SSH 密钥文件无效或过大",
  "此 SSH 密钥需要口令",
  "SSH 密钥或口令无效",
  "无法连接 SSH 主机，请检查地址、端口和网络",
  "请核对并确认 SSH 主机密钥指纹后重新连接",
  "SSH 主机密钥已变化，请核对主机身份后更新指纹",
  "SSH 认证未完成，请检查用户名和密钥",
  "SSH 认证超时",
  "云端 Cage 未返回有效连接信息",
  "云端 Cage 返回了多余连接信息",
  "云端系统与保存的主机类型不一致，请检查远程主机设置",
  "拒绝访问云端声明之外的服务",
  "云端服务重定向已拒绝",
  "无法建立云端 Cage 会话",
  "云端 Cage 未接受连接票据",
  "远程连接已取消",
  "远程连接已断开",
  "远程请求中断，请检查连接；已提交的操作不会自动重发",
  "云端会话已失效，请重新连接并核对云端任务",
  "需要 Linux x86_64 或 ARM64 服务器，请使用普通 SSH 用户登录",
  "服务器缺少 rootless 容器所需的用户映射、工具、FUSE、TUN 或 cgroup v2",
  "SSH 用户的 systemd 用户服务不可用",
  "自动部署需要由字母、数字、点、短横线、下划线和斜杠组成的绝对配置路径",
  "目标目录或服务已属于其他配置。请选择空的配置目录，或填写已安装的 Cage 程序路径",
  "找不到指定的 Cage 程序。首次自动部署请将程序路径设为 cage",
  "此服务器正在部署 Cage，请稍后重新连接",
  "配置目录所在磁盘需要至少 7 GiB 可用空间",
  "部署包传输校验失败，请重新部署",
  "服务器的独立容器引擎启动失败，请检查用户服务日志和 cgroup 委派",
  "服务器无法加载或校验工作环境镜像，请检查磁盘空间",
  "服务器准备工作环境失败，可查看配置目录中的 cloud-host/setup.log 后重试",
  "下载容器引擎失败，请检查服务器的网络后重试",
  "服务器无法获取固定版本的 Debian 基础镜像，请检查云端网络后重试",
  "服务器安装工具失败。详细日志位于配置目录的 cloud-host/build 下",
  "云端 Cage 用户服务启动失败，请检查服务器用户服务日志",
  "服务器的 systemd 用户服务未委派 cpu、memory、pids 控制器。请管理员为 user@<UID>.service 添加 drop-in（如 /etc/systemd/system/user@.service.d/delegate.conf，写入 [Service] 与 Delegate=cpu memory pids），执行 systemctl daemon-reload 后重新登录或重启该用户管理器，再重新部署",
  "云端部署包与服务器 CPU 架构不匹配，请使用匹配该服务器架构的部署包",
  "上次部署已生成镜像或配置。请使用原安装包继续部署，或为新安装包选择空的配置目录",
  "SSH 用户的 D-Bus 会话总线不可用。Debian 或 Ubuntu 请检查 dbus-user-session 是否已安装，重新登录后再试。若启用了 linger，请管理员在保存任务后重启该用户的 systemd 用户服务",
  "服务器找不到 iptables 或 ip 命令。请检查 iptables 和 iproute2 是否已安装",
  "云端 Cage 未就绪，请检查服务器上的 Cage 程序、配置路径和用户服务",
  "目标服务器为 Linux ARM64，此客户端未随附 ARM64 云端部署包；请使用包含 ARM64 部署包的构建，或按云端部署说明手动部署",
  "此客户端缺少云端部署包，请安装包含部署包的 Cage",
  "Windows Cage 服务尚未就绪，请检查已部署的服务和配置路径；不能在此主机运行 Linux 部署包",
  "此主机尚未部署 Cage。部署将在 SSH 用户的目录中安装 Cage 和独立容器环境。",
  "无法读取云端部署包校验值，请检查 Cage 安装",
  "无法读取云端部署包，请检查 Cage 安装",
  "云端部署包无效，请检查 Cage 安装",
  "云端服务已请求启动，但连接入口尚未就绪，请检查用户服务日志后重连",
  "已有主机列表合计超过 100 项，请整理后重试；原配置已保留",
  "本机控制服务会话无效",
  "本机服务地址已改变",
  "本机服务重定向已拒绝",
  "远程连接服务已关闭",
  "请先断开当前连接，再连接其他主机",
  "正在连接远程主机",
  "远程连接未完成",
  "远程连接已中断，请重新连接并核对云端任务",
  "连接已断开或切换，请重新连接后重试",
  "连接已切换，未断开其他连接",
  "无法确定本机用户目录",
  "SSH 配置必须是不超过 1 MiB 的普通文件",
  "SSH 配置过大或不是有效的 UTF-8 文本",
  "SSH 配置引号未闭合",
  "SSH 配置指令格式无效",
  "暂不支持包含 Include 或 Match 的 SSH 配置，请手动添加主机；不会执行配置中的命令",
  "单个 Host 段的匹配规则过多",
  "SSH 主机别名或匹配规则过长",
  "SSH 配置最多导入 100 个主机别名",
  "SSH 配置指令过多",
  "SSH 配置行过长或无法读取",
  "导入只接受未保存的 SSH agent 主机",
  "无法读取本机 SSH 配置，请确认文件存在且可读",
  "SSH 配置需要位于本机磁盘",
  "远程主机系统需要选择 Linux、macOS 或 Windows",
  "主机标识无效",
  "请填写有效的主机名称",
  "请填写主机名或 IP 地址",
  "SSH 用户名或端口无效",
  "请选择 SSH 密钥文件或本机 SSH agent",
  "SSH 密钥文件需要使用本机绝对路径",
  "SSH agent 套接字需要使用本机绝对路径，且不超过系统长度上限",
  "云端 Cage 程序需要使用绝对路径或 cage",
  "云端配置文件需要使用绝对路径",
  "SSH 主机密钥指纹无效",
  "远程主机配置权限不安全",
  "无法读取远程主机配置",
  "远程主机配置过大或无法读取",
  "远程主机配置损坏，现有文件未修改",
  "远程主机配置内容无效",
  "无法创建私有远程主机配置目录",
  "无法保存远程主机配置",
  "远程主机配置未能保存，现有文件保持不变",
  "远程主机配置已不存在",
  "最多保存 100 台远程主机",
  ...progressTemplates.map(([, key]) => key),
];

function unquoteGo(raw) {
  try {
    return JSON.parse(raw);
  } catch {
    return raw.slice(1, -1);
  }
}

function translateTemplate(localize, template, ...values) {
  if (localize(template) === template) return null;
  return localize(template, ...values);
}

function localizeSkippedDetail(item, localize) {
  const match = item.match(/^第 (\d+) 个节点 ("(?:[^"\\]|\\.)*")：([\s\S]+)$/);
  if (!match) return localizeBackendMessage(item, localize);
  const name = unquoteGo(match[2]);
  const reason = localizeBackendMessage(match[3], localize);
  if (!name) {
    return translateTemplate(localize, "第 {0} 个节点：{1}", match[1], reason) ?? item;
  }
  return translateTemplate(localize, "第 {0} 个节点 {1}：{2}", match[1], name, reason) ?? item;
}

export function localizeBackendMessage(message, localize = translate) {
  if (typeof message !== "string" || !message) return message || "";
  const trimmed = message.trim();
  if (!trimmed) return message;
  const direct = localize(trimmed);
  if (direct !== trimmed) return direct;

  const stuck = trimmed.match(/^Claude Code 停在启动画面，需要在电脑的终端里确认后才能继续：\n([\s\S]+)$/);
  if (stuck) return translateTemplate(localize, "Claude Code 停在启动画面，需要在电脑的终端里确认后才能继续：{0}", "\n" + stuck[1]) ?? trimmed;
  const updateHTTP = trimmed.match(/^更新源返回 HTTP (\d{3})，请稍后重试$/);
  if (updateHTTP) return translateTemplate(localize, "更新源返回 HTTP {0}，请稍后重试", updateHTTP[1]) ?? trimmed;
  const updateRoute = trimmed.match(/^主机网络无法连接更新源，Cage 代理也不可用：(.+)$/);
  if (updateRoute) return translateTemplate(localize, "主机网络无法连接更新源，Cage 代理也不可用：{0}", localize(updateRoute[1])) ?? trimmed;
  const retryUpdate = trimmed.match(/^(.+)；失败时可以重试。$/);
  if (retryUpdate && componentUpdateStates.includes(retryUpdate[1])) {
    return translateTemplate(localize, "{0}；失败时可以重试。", localize(retryUpdate[1])) ?? trimmed;
  }
  if (trimmed === "请先启动 Cage 环境。") return translateTemplate(localize, "请先启动 Cage 环境") ?? trimmed;

  const disagreement = trimmed.match(/^(.+?)。同一出口 IP 的定位结果不同（设置检测 (.+?)，联网检查 (.+)）$/);
  if (disagreement) {
    const detail = translateTemplate(localize, "同一出口 IP 的定位结果不同（设置检测 {0}，联网检查 {1}）", disagreement[2], disagreement[3]);
    return detail ? [localize(disagreement[1]), detail].join(" · ") : trimmed;
  }

  let egress;
  if ((egress = trimmed.match(/^所选出口网卡（(.+)）不存在，外网保持关闭。请在设置中重新选择或改回自动；Cage 不会改用其他网卡$/))) {
    return translateTemplate(localize, "所选出口网卡（{0}）不存在，外网保持关闭。请在设置中重新选择或改回自动；Cage 不会改用其他网卡", egress[1]) ?? trimmed;
  }
  if ((egress = trimmed.match(/^所选出口网卡（(.+)）未启用，外网保持关闭。请启用该网卡，或在设置中重新选择或改回自动；Cage 不会改用其他网卡$/))) {
    return translateTemplate(localize, "所选出口网卡（{0}）未启用，外网保持关闭。请启用该网卡，或在设置中重新选择或改回自动；Cage 不会改用其他网卡", egress[1]) ?? trimmed;
  }
  if ((egress = trimmed.match(/^所选出口网卡（(.+)）没有可用的 IPv4 地址，外网保持关闭。请为该网卡配置 IPv4，或在设置中重新选择或改回自动；Cage 不会改用其他网卡$/))) {
    return translateTemplate(localize, "所选出口网卡（{0}）没有可用的 IPv4 地址，外网保持关闭。请为该网卡配置 IPv4，或在设置中重新选择或改回自动；Cage 不会改用其他网卡", egress[1]) ?? trimmed;
  }
  if ((egress = trimmed.match(/^所选出口网卡（(.+)）不能作为出口，外网保持关闭。请在设置中重新选择或改回自动；Cage 不会改用其他网卡$/))) {
    return translateTemplate(localize, "所选出口网卡（{0}）不能作为出口，外网保持关闭。请在设置中重新选择或改回自动；Cage 不会改用其他网卡", egress[1]) ?? trimmed;
  }
  if ((egress = trimmed.match(/^设置已保存，但代理核心未能按所选出口网卡重新绑定，外网保持关闭：([\s\S]+)$/))) {
    return translateTemplate(localize, "设置已保存，但代理核心未能按所选出口网卡重新绑定，外网保持关闭：{0}", localizeBackendMessage(egress[1], localize)) ?? trimmed;
  }

  for (const [pattern, key] of progressTemplates) {
    const match = trimmed.match(pattern);
    if (match) return translateTemplate(localize, key, ...match.slice(1)) ?? trimmed;
  }
  for (const [pattern, key] of packageMessages) {
    const match = trimmed.match(pattern);
    if (match) return translateTemplate(localize, key, match[1], match[2]) ?? trimmed;
  }
  for (const [prefix, key] of deviceValueMessages) {
    if (trimmed.startsWith(prefix)) return translateTemplate(localize, key, trimmed.slice(prefix.length)) ?? trimmed;
  }

  const retryStopped = "自动重试已停止，请手动重新检测或切换节点。";
  if (trimmed.endsWith(" " + retryStopped)) {
    const reason = trimmed.slice(0, -retryStopped.length).trimEnd();
    return localizeBackendMessage(reason, localize) + " " + localize(retryStopped);
  }
  let m;
  if ((m = trimmed.match(/^最多同时运行 (\d+) 个终端，请先关闭或归档不用的会话$/))) {
    return translateTemplate(localize, terminalLimitMessage, m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^(Windows (?:可用物理内存|系统提交余量)不足 3 GiB)（本次瞬时采样：可用物理内存 ([\d.]+ GiB|未知)，系统提交余量（提交上限减已提交量）([\d.]+ GiB|未知)）(?:。(.+))?$/))) {
    const detail = translateTemplate(localize, memorySnapshot, localize(m[2]), localize(m[3]));
    const hint = m[4] ? " " + localize(m[4]) : "";
    return detail ? `${localize(m[1])} (${detail})${hint}` : trimmed;
  }
  // A failure that carries a code is translated as a whole under that code;
  // the code stays visible, as it names the failure in any language.
  if ((m = trimmed.match(/（代码 ([a-z0-9_]+(?:[.-][a-z0-9_]+)*)）$/))) {
    const coded = translateTemplate(localize, m[1]);
    if (coded) return `${coded} (${m[1]})`;
  }
  if ((m = trimmed.match(/^代理基础设施 DNS：(.*)（主机网络，并行查询）$/))) {
    return translateTemplate(localize, "代理基础设施 DNS：{0}（主机网络，并行查询）", m[1].replaceAll("、", ", ")) ?? trimmed;
  }
  if ((m = trimmed.match(/^节点 ("(?:[^"\\]|\\.)*") 需要迁移：([\s\S]+)$/))) {
    return translateTemplate(localize, "节点 {0} 需要迁移：{1}", unquoteGo(m[1]), localizeBackendMessage(m[2], localize)) ?? trimmed;
  }
  if ((m = trimmed.match(/^节点 ("(?:[^"\\]|\\.)*")：([\s\S]+)$/))) {
    return translateTemplate(localize, "节点 {0}：{1}", unquoteGo(m[1]), localizeBackendMessage(m[2], localize)) ?? trimmed;
  }
  if ((m = trimmed.match(/^没有可导入的节点，已跳过 (\d+) 个；([\s\S]+)$/))) {
    const details = m[2].split("；").map((part) => localizeSkippedDetail(part, localize)).join("; ");
    return translateTemplate(localize, "没有可导入的节点，已跳过 {0} 个；{1}", m[1], details) ?? trimmed;
  }
  if ((m = trimmed.match(/^订阅更新移除或跳过了当前出口或中转节点 ("(?:[^"\\]|\\.)*")：([\s\S]+)；原配置已保留，请先应用其他节点再更新$/))) {
    return translateTemplate(
      localize,
      "订阅更新移除或跳过了当前出口或中转节点 {0}：{1}；原配置已保留，请先应用其他节点再更新",
      unquoteGo(m[1]),
      localizeBackendMessage(m[2], localize),
    ) ?? trimmed;
  }
  if ((m = trimmed.match(/^代理节点已保存，外网尚未恢复；请重新检查联网条件：([\s\S]+)$/))) {
    return translateTemplate(localize, "代理节点已保存，外网尚未恢复；请重新检查联网条件：{0}", localizeBackendMessage(m[1], localize)) ?? trimmed;
  }
  if ((m = trimmed.match(/^设置已保存，外网尚未恢复；请重新检查联网条件：([\s\S]+)$/))) {
    return translateTemplate(localize, "设置已保存，外网尚未恢复；请重新检查联网条件：{0}", localizeBackendMessage(m[1], localize)) ?? trimmed;
  }
  if ((m = trimmed.match(/^订阅服务器返回 HTTP (\d+)$/))) {
    return translateTemplate(localize, "订阅服务器返回 HTTP {0}", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^测速失败：代理核心返回 HTTP (\d+)$/))) {
    return translateTemplate(localize, "测速失败：代理核心返回 HTTP {0}", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^测速失败：([\s\S]+)$/))) {
    return translateTemplate(localize, "测速失败：{0}", localizeBackendMessage(m[1], localize)) ?? trimmed;
  }
  if ((m = trimmed.match(/^代理核心未运行或无法连接；请先应用节点。([\s\S]+)$/))) {
    return translateTemplate(localize, "代理核心未运行或无法连接；请先应用节点。{0}", localizeBackendMessage(m[1], localize)) ?? trimmed;
  }
  if ((m = trimmed.match(/^一次最多测速 (\d+) 个节点$/))) {
    return translateTemplate(localize, "一次最多测速 {0} 个节点", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^自动切换中转组最多包含 (\d+) 个候选节点；请改用自选节点缩小范围$/))) {
    return translateTemplate(localize, "自动切换中转组最多包含 {0} 个候选节点；请改用自选节点缩小范围", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^已导入 (\d+) 个节点，跳过 (\d+) 个$/))) {
    return translateTemplate(localize, "已导入 {0} 个节点，跳过 {1} 个", m[1], m[2]) ?? trimmed;
  }
  if ((m = trimmed.match(/^已更新订阅，并从中转组自动移除 (\d+) 个已下线候选节点$/))) {
    return translateTemplate(localize, "已更新订阅，并从中转组自动移除 {0} 个已下线候选节点", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^Cage 代理核心操作失败（([^）]+)）$/))) {
    return translateTemplate(localize, "Cage 代理核心操作失败（{0}）", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^节点字段 ([^\s]+) 存在重复写法，请仅保留一种$/))) {
    return translateTemplate(localize, "节点字段 {0} 存在重复写法，请仅保留一种", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^Hysteria2 字段 ([^\s]+) 无效，未忽略该字段$/))) {
    return translateTemplate(localize, "Hysteria2 字段 {0} 无效，未忽略该字段", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^Hysteria2 字段 ([^\s]+) 与 ([^\s]+) 冲突$/))) {
    return translateTemplate(localize, "Hysteria2 字段 {0} 与 {1} 冲突", m[1], m[2]) ?? trimmed;
  }
  if ((m = trimmed.match(/^订阅的第 (\d+) 个节点 DNS 需要远程 HTTPS DoH 地址，不支持用户名、密码或 # 路由参数$/))) {
    return translateTemplate(localize, "订阅的第 {0} 个节点 DNS 需要远程 HTTPS DoH 地址，不支持用户名、密码或 # 路由参数", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^订阅的第 (\d+) 个节点 DNS 端口无效$/))) {
    return translateTemplate(localize, "订阅的第 {0} 个节点 DNS 端口无效", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^第 (\d+) 行节点 DNS 需要远程 HTTPS DoH 地址，不支持用户名、密码或除 #DIRECT 外的 # 参数$/))) {
    return translateTemplate(localize, "第 {0} 行节点 DNS 需要远程 HTTPS DoH 地址，不支持用户名、密码或除 #DIRECT 外的 # 参数", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^第 (\d+) 行节点 DNS 不能使用本机或内网地址$/))) {
    return translateTemplate(localize, "第 {0} 行节点 DNS 不能使用本机或内网地址", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^第 (\d+) 行节点 DNS 端口无效$/))) {
    return translateTemplate(localize, "第 {0} 行节点 DNS 端口无效", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^([\s\S]+)。请在原软件中把节点 DNS（dns\.proxy-server-nameserver）改为远程 HTTPS DoH 地址后重新导出，或在 Cage 中手动添加节点$/))) {
    return translateTemplate(
      localize,
      "{0}。请在原软件中把节点 DNS（dns.proxy-server-nameserver）改为远程 HTTPS DoH 地址后重新导出，或在 Cage 中手动添加节点",
      localizeBackendMessage(m[1], localize),
    ) ?? trimmed;
  }
  if ((m = trimmed.match(/^有 (\d+) 份节点列表未能从本机缓存读取，这些节点不会导入。可先在原软件中更新配置，再重新检测。$/))) {
    return translateTemplate(localize, "有 {0} 份节点列表未能从本机缓存读取，这些节点不会导入。可先在原软件中更新配置，再重新检测。", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^ShadowTLS v(\d+) 暂不支持（支持 v1～v3）$/))) {
    return translateTemplate(localize, "ShadowTLS v{0} 暂不支持（支持 v1～v3）", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^Snell v(\d+) 暂不支持（支持 v1～v3）$/))) {
    return translateTemplate(localize, "Snell v{0} 暂不支持（支持 v1～v3）", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^协议 ([^\s]+) 暂不支持$/))) {
    return translateTemplate(localize, "协议 {0} 暂不支持", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^有 (\d+) 处引用了远程配置，未下载；这些节点不会导入。可在 Surge 中导出完整配置后再导入$/))) {
    return translateTemplate(localize, "有 {0} 处引用了远程配置，未下载；这些节点不会导入。可在 Surge 中导出完整配置后再导入", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^以下节点未导入：([\s\S]+)$/))) {
    const items = m[1].split("；").map((part) => {
      const counted = part.match(/^([\s\S]+)（(\d+) 个）$/);
      if (!counted) return localizeBackendMessage(part, localize);
      return translateTemplate(localize, "{0}（{1} 个）", localizeBackendMessage(counted[1], localize), counted[2]) ?? part;
    }).join("; ");
    return translateTemplate(localize, "以下节点未导入：{0}", items) ?? trimmed;
  }
  if ((m = trimmed.match(/^Cage 无法保留此连接设置：([a-z0-9]+)$/))) {
    return translateTemplate(localize, "Cage 无法保留此连接设置：{0}", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^包含暂不支持的连接选项：([a-z0-9]+)$/))) {
    return translateTemplate(localize, "包含暂不支持的连接选项：{0}", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^另一个操作仍在进行，请稍候：当前正在([^。]+)。请等待完成，或先停止当前操作。$/))) {
    return translateTemplate(localize, "另一个操作仍在进行，请稍候：当前正在{0}。请等待完成，或先停止当前操作。", localize(m[1])) ?? trimmed;
  }
  if ((m = trimmed.match(/^已取消：已被(.+)替换$/))) {
    return translateTemplate(localize, "已取消：已被{0}替换", localize(m[1])) ?? trimmed;
  }
  if ((m = trimmed.match(/^设置已保存，后续操作已被(.+)取消$/))) {
    return translateTemplate(localize, "设置已保存，后续操作已被{0}取消", localize(m[1])) ?? trimmed;
  }
  if ((m = trimmed.match(/^设置已保存，([\s\S]+)$/))) {
    return translateTemplate(localize, "设置已保存，{0}", localizeBackendMessage(m[1], localize)) ?? trimmed;
  }
  if ((m = trimmed.match(/^(.+) · ([\d.]+ \/ [\d.]+ GiB)$/))) {
    return `${localizeBackendMessage(m[1], localize)} · ${m[2]}`;
  }
  if ((m = trimmed.match(/^新环境未能启动，已换回原来的环境：([\s\S]+)$/))) {
    return translateTemplate(localize, "新环境未能启动，已换回原来的环境：{0}", localizeBackendMessage(m[1], localize)) ?? trimmed;
  }
  if ((m = trimmed.match(/^程序提前结束（退出码 (-?\d+)），未返回可识别的原因$/))) {
    return translateTemplate(localize, "程序提前结束（退出码 {0}），未返回可识别的原因", m[1]) ?? trimmed;
  }
  if ((m = trimmed.match(/^(.+)失败$/)) && JOB_NAMES.has(m[1])) {
    return translateTemplate(localize, "{0}失败", localize(m[1])) ?? trimmed;
  }
  if ((m = trimmed.match(/^([^：。]+)失败：([^。]+)。([\s\S]*)$/))) {
    const [, action, reason, next] = m;
    const translatedAction = localize(action);
    const translatedReason = localizeBackendMessage(reason, localize);
    const translatedNext = next ? localizeBackendMessage(next, localize) : "";
    if (translatedAction !== action || translatedReason !== reason || (next && translatedNext !== next)) {
      if (next) {
        return translateTemplate(localize, "{0}失败：{1}。{2}", translatedAction, translatedReason, translatedNext) ?? trimmed;
      }
      return translateTemplate(localize, "{0}失败：{1}。", translatedAction, translatedReason) ?? trimmed;
    }
  }
  return trimmed;
}
