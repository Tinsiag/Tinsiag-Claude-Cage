namespace Cage.Companion;

/// <summary>What the companion shows, from first appearance to leaving.</summary>
public enum CompanionPhase
{
    Hidden,
    Entering,
    Observing,
    Thinking,
    Pointer,
    Typing,
    Loading,
    AwaitingApproval,
    Paused,
    TakenOver,
    Succeeded,
    Failed,
    Leaving,
}

/// <summary>Families of desktop tools; each has one look.</summary>
public enum ToolKind { Observe, Pointer, Keyboard, Wait, Other }

/// <summary>Where a piece of bubble text came from. Simulated text is always labelled.</summary>
public enum ProgressSource { Claude, ThinkingSummary, ToolStatus, Simulated, Companion }

/// <summary>Something the session reported. Every source, simulated or real, speaks these.</summary>
public abstract record CompanionEvent
{
    public DateTimeOffset At { get; init; } = DateTimeOffset.Now;
}

/// <summary>Desktop control began for a session (the first desktop tool call).</summary>
public sealed record ControlStarted(string SessionId, string SessionLabel) : CompanionEvent;

/// <summary>A desktop tool call is about to run. Target is a screen point in physical pixels when known.</summary>
public sealed record ToolStarted(string Tool, string CallId, Point? Target = null, int? Display = null) : CompanionEvent;

public sealed record ToolCompleted(string Tool, string CallId) : CompanionEvent;

public sealed record ToolFailed(string Tool, string CallId, string? Reason = null) : CompanionEvent;

/// <summary>Public text for the user: a delta of a streamed message, or a replacement.</summary>
public sealed record ProgressText(string MessageId, string Text, bool Append, ProgressSource Source) : CompanionEvent;

public sealed record ApprovalRequested(string Summary) : CompanionEvent;

public sealed record ApprovalResolved(bool Allowed) : CompanionEvent;

/// <summary>The control side confirmed a pause, resume or takeover.</summary>
public sealed record ControlStateChanged(ControlState State) : CompanionEvent;

/// <summary>The session finished its turn of desktop control.</summary>
public sealed record ControlFinished(bool Success, string? Summary = null) : CompanionEvent;

public enum ControlState { Running, Paused, TakenOver }

/// <summary>The desktop-control tools and what each one looks like.</summary>
public static class ToolCatalog
{
    public sealed record ToolInfo(string Name, ToolKind Kind, string Status);

    public static readonly IReadOnlyList<ToolInfo> DesktopControl =
    [
        new("screenshot", ToolKind.Observe, "正在观察屏幕…"),
        new("list_displays", ToolKind.Observe, "正在检查显示器…"),
        new("list_windows", ToolKind.Observe, "正在查找打开的窗口…"),
        new("cursor_position", ToolKind.Observe, "正在确认鼠标位置…"),
        new("click", ToolKind.Pointer, "正在点击目标位置…"),
        new("move_pointer", ToolKind.Pointer, "正在移动鼠标…"),
        new("drag", ToolKind.Pointer, "正在拖动目标…"),
        new("mouse_down", ToolKind.Pointer, "正在按下鼠标…"),
        new("mouse_up", ToolKind.Pointer, "正在释放鼠标…"),
        new("scroll", ToolKind.Pointer, "正在滚动页面…"),
        new("type_text", ToolKind.Keyboard, "正在输入内容…"),
        new("press_key", ToolKind.Keyboard, "正在执行键盘操作…"),
        new("wait", ToolKind.Wait, "正在等待页面响应…"),
    ];

    /// <summary>
    /// Strips an MCP prefix such as mcp__computer__ so that the tool is found
    /// whichever server name it was offered under.
    /// </summary>
    public static string BaseName(string tool)
    {
        var index = tool.LastIndexOf("__", StringComparison.Ordinal);
        return (index >= 0 ? tool[(index + 2)..] : tool).Trim().ToLowerInvariant();
    }

    public static ToolInfo Lookup(string tool)
    {
        var name = BaseName(tool);
        return DesktopControl.FirstOrDefault(t => t.Name == name) ?? new ToolInfo(name, ToolKind.Other, "正在执行桌面操作…");
    }

    /// <summary>
    /// Cage offers host plugin tools to Claude through one MCP server named
    /// "computer", where tool names are unique; another server's "wait" is not
    /// a desktop tool.
    /// </summary>
    public const string HostServerPrefix = "mcp__computer__";

    public static bool IsDesktopTool(string tool)
    {
        tool = tool.Trim();
        if (tool.StartsWith("mcp__", StringComparison.Ordinal) && !tool.StartsWith(HostServerPrefix, StringComparison.Ordinal)) return false;
        return DesktopControl.Any(t => t.Name == BaseName(tool));
    }

    /// <summary>How the pet shows a Claude Code tool: its look, a status line and a short label.</summary>
    public sealed record ToolLook(WorkKind Kind, string Status, string Label);

    /// <summary>
    /// Describes any tool Claude uses. detail is the short, already reduced
    /// description from the session hooks (a file's base name, a command's own
    /// description, a web host); it is cleaned again here.
    /// </summary>
    public static ToolLook Describe(string tool, string detail)
    {
        detail = TextSanitizer.Clean(detail, 60);
        var name = tool.Trim();
        if (IsDesktopTool(name))
        {
            var info = Lookup(name);
            return new(WorkKind.Desktop, info.Status, "操作电脑");
        }
        string With(string verb, string noun) => detail.Length > 0 ? $"{verb} {detail}…" : $"{verb}{noun}…";
        switch (name)
        {
            case "Read": case "NotebookRead": return new(WorkKind.Reading, With("正在读取", "文件"), "读取文件");
            case "Grep": return new(WorkKind.Searching, "正在搜索代码…", "搜索代码");
            case "Glob": case "LS": return new(WorkKind.Searching, "正在查找文件…", "查找文件");
            case "Write": return new(WorkKind.Writing, With("正在创建", "文件"), "创建文件");
            case "Edit": case "MultiEdit": case "NotebookEdit": return new(WorkKind.Writing, With("正在修改", "文件"), "修改文件");
            case "Bash": case "PowerShell":
                return new(WorkKind.Running, detail.Length > 0 ? $"正在执行：{detail}…" : "正在执行命令…", "执行命令");
            case "BashOutput": return new(WorkKind.Running, "正在查看命令输出…", "查看命令输出");
            case "KillShell": case "KillBash": return new(WorkKind.Running, "正在停止命令…", "停止命令");
            case "WebSearch": return new(WorkKind.Browsing, "正在搜索资料…", "搜索资料");
            case "WebFetch": return new(WorkKind.Browsing, With("正在读取网页", ""), "读取网页");
            case "Task": case "Agent": return new(WorkKind.Tool, "正在分派子任务…", "子任务");
            case "TodoWrite": return new(WorkKind.Tool, "正在整理任务清单…", "任务清单");
        }
        if (name.StartsWith("mcp__", StringComparison.Ordinal))
        {
            var parts = name.Split("__", 3);
            var server = parts.Length > 1 ? parts[1] : "";
            var action = parts.Length > 2 ? parts[2] : "";
            if (server.Contains("browser", StringComparison.OrdinalIgnoreCase) || server.Contains("playwright", StringComparison.OrdinalIgnoreCase)
                || server.Contains("chrome", StringComparison.OrdinalIgnoreCase) || action.StartsWith("browser_", StringComparison.Ordinal))
                return new(WorkKind.Browsing, "正在使用浏览器…", "使用浏览器");
            return new(WorkKind.Tool, $"正在调用 {TextSanitizer.Clean(server, 30)} 工具…", $"{TextSanitizer.Clean(server, 30)} 工具");
        }
        var plain = TextSanitizer.Clean(name, 40);
        return new(WorkKind.Tool, plain.Length > 0 ? $"正在执行 {plain}…" : "正在执行工具…", plain.Length > 0 ? plain : "工具");
    }
}
