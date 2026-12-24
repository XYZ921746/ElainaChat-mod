// Agent 纯解析 / 格式化工具：只做字符串变换，不读 state、不碰 DOM、不发网络、不写存储，
// 单列一个脚本以便单独测试。必须在 agent.js 之前加载 —— 顶层函数/const 才会成为后续脚本可见的全局。

/** 手机操作动作名（parsePhoneOperation 用 startsWith 顺序匹配；长的项必须在前） */
const AGENT_PHONE_OPS = [
    '手机查看界面', '手机状态', '手机截图', '手机等待',
    '手机点击', '手机滑动', '手机输入', '手机按键', '手机打开', '手机命令',
    // 读取信息（受隐私开关控制）+ 工作区文件访问。顺序有讲究：parsePhoneOperation 用 startsWith
    // 顺序匹配，前缀更长的项必须在前；这里没有互为前缀的项，但仍按"长的在前"排。
    '手机应用列表', '手机通知', '手机设备信息',
    '手机通讯录', '手机日历', '手机短信',
    '手机列出文件', '手机读文件', '手机写文件', '手机删除文件',
];

// 回忆检索的日期/摘录工具：在磁盘上的完整对话 + 日记里找原文，只读无副作用，
// 是"上下文只带压缩记忆"这层设计的补门。
function recallDateHintOf(input) {
    const t = String(input || '').trim();
    if (!t) return null;
    let m = t.match(/(\d{4})\s*[年\-/.]\s*(\d{1,2})\s*[月\-/.]\s*(\d{1,2})/);
    if (m) return { y: +m[1], m: +m[2], d: +m[3] };
    m = t.match(/(\d{1,2})\s*月\s*(\d{1,2})\s*日?/);
    if (m) return { m: +m[1], d: +m[2] };
    m = t.match(/^(\d{1,2})[-/.](\d{1,2})$/);
    if (m) return { m: +m[1], d: +m[2] };
    return null;
}

/** 日记日期串（"2026年8月11日" / "2026-08-11"）与用户给的日期提示是否同一天 */
function recallDiaryDateMatches(hint, dateStr) {
    if (!hint) return false;
    const t = String(dateStr || '');
    if (!t) return false;
    const pad = (n) => String(n).padStart(2, '0');
    if (hint.y != null) {
        return t.includes(`${hint.y}年${hint.m}月${hint.d}日`) || t.includes(`${hint.y}-${pad(hint.m)}-${pad(hint.d)}`);
    }
    return new RegExp(`${hint.m}\\s*月\\s*${hint.d}\\s*日?`).test(t)
        || t.includes(`${pad(hint.m)}-${pad(hint.d)}`);
}

/** 摘录：围绕关键词取一段，控制长度并压掉换行 */
function recallExcerpt(text, query, max) {
    const t = String(text || '').replace(/\s+/g, ' ').trim();
    if (t.length <= max) return t;
    const i = query ? t.toLowerCase().indexOf(String(query).toLowerCase()) : -1;
    const start = i > 40 ? Math.max(0, i - 40) : 0;
    return (start > 0 ? '…' : '') + t.slice(start, start + max) + (start + max < t.length ? '…' : '');
}

/** 把 [操作:手机…] 的正文解析成 { action, args }；认不出返回 null。
 *
 * 工具通道的 raw 参数按说明书是「手机点击 500 800」这类裸正文，但模型常把整条标签原样塞进来
 * （[操作:手机点击 500 800]，偶尔双层括号）。解析前剥掉这层包装，能省掉一整轮「失败 → 回灌 →
 * 模型重写」的往返 —— 手机操作每步隔着一次模型调用，这轮往返在真机上以几十秒计。
 * 包装判据收得很窄（必须以 [操作: 开头、以 ] 结尾），不带包装的原文一个字符都不动：
 * 参数本身可能以 ] 结尾（写文件的内容），不能无条件剥尾部。
 */
function parsePhoneOperation(text) {
    let s = String(text || '').trim();
    for (let i = 0; i < 3; i++) {
        const m = s.match(/^\[+\s*操作\s*[:：]\s*([\s\S]*?)\]+$/);
        if (!m) break;
        s = m[1].trim();
    }
    for (const action of AGENT_PHONE_OPS) {
        if (s.startsWith(action)) return { action, args: s.slice(action.length).trim() };
    }
    return null;
}

/** 电脑窗口操作动作名（标签通道；parsePcUiOperation 用 startsWith 顺序匹配；长的项必须在前） */
const AGENT_PC_UI_OPS = [
    '电脑窗口列表', '电脑窗口截图', '电脑控件树', '电脑选择窗口',
    '电脑状态', '电脑等待', '电脑激活', '电脑打开',
    '电脑点击', '电脑拖拽', '电脑滚动', '电脑输入', '电脑按键',
    // 旧写法当作同一动作（兼容已有对话里模型记住的标签）
    '电脑查看窗口', '电脑截图', '电脑滑动',
];

/** 把 [操作:电脑…] 的正文解析成 { action, args }；认不出返回 null。剥标签包装的规则与 parsePhoneOperation 相同。 */
function parsePcUiOperation(text) {
    let s = String(text || '').trim();
    for (let i = 0; i < 3; i++) {
        const m = s.match(/^\[+\s*操作\s*[:：]\s*([\s\S]*?)\]+$/);
        if (!m) break;
        s = m[1].trim();
    }
    for (const action of AGENT_PC_UI_OPS) {
        if (s.startsWith(action)) return { action, args: s.slice(action.length).trim() };
    }
    return null;
}

/** 电脑窗口操作 → 过程区里给人看的一句话 */
function describePcUiOperation(parsed) {
    const a = parsed.args;
    switch (parsed.action) {
        case '电脑窗口列表': case '电脑查看窗口': return '列出当前可见窗口';
        case '电脑控件树': return '读取窗口的控件树';
        case '电脑窗口截图': case '电脑截图': return '截取窗口画面';
        case '电脑选择窗口': return a ? ('选择窗口：' + a) : '选择窗口（没有给出 id）';
        case '电脑状态': return '查询屏幕与前台窗口';
        case '电脑等待': return a ? ('等待 ' + a + ' 毫秒') : '等待';
        case '电脑激活': return '把窗口带到前台';
        case '电脑打开': return a ? ('启动应用：' + a) : '启动应用（没有给出名称）';
        case '电脑点击': return a ? ('点击：' + a) : '点击（没有给出坐标）';
        case '电脑拖拽': case '电脑滑动': return a ? ('拖拽：' + a) : '拖拽（没有给出坐标）';
        case '电脑滚动': return a ? ('滚动：' + a) : '滚动（没有给出参数）';
        case '电脑输入': return a ? ('要输入的文字：' + a) : '输入（没有给出文字）';
        case '电脑按键': return a ? ('按键：' + a) : '按键（没有给出键名）';
        default: return '';
    }
}

/** 手机操作 → 过程区里给人看的一句话 */
function describePhoneOperation(parsed) {
    const a = parsed.args;
    switch (parsed.action) {
        case '手机点击': return a ? ('点击坐标：' + a + (parsed.resolvedRef ? '（来自 ' + parsed.resolvedRef + '）' : '')) : '点击（没有给出坐标）';
        case '手机滑动': return a ? '滑动：' + a : '滑动（没有给出坐标）';
        case '手机输入': return a ? '要输入的文字：' + a : '输入（没有给出文字）';
        case '手机按键': return a ? '按键：' + a : '按键（没有给出键名）';
        case '手机打开': return a ? '要打开的应用：' + a : '打开应用（没有给出包名）';
        case '手机等待': return a ? '等待 ' + a + ' 毫秒' : '等待';
        case '手机命令': return '要执行的命令：' + a;
        case '手机截图': return '截取当前屏幕画面';
        case '手机查看界面': return '读取当前界面的控件树';
        case '手机状态': return '查询设备与后端状态';
        case '手机应用列表': return '读取已安装应用列表';
        case '手机通知': return '读取最近的通知' + (a ? '（' + a + '）' : '');
        case '手机设备信息': return '读取设备与前台状态';
        case '手机短信': return '读取最近短信' + (a ? '（' + a + ' 条）' : '');
        case '手机通讯录': return '读取联系人' + (a ? '（筛选：' + a + '）' : '');
        case '手机日历': return '读取近期日程' + (a ? '（' + a + ' 天）' : '');
        case '手机列出文件': return a ? '列出：' + a : '列出 Agent 工作区';
        case '手机读文件': return a ? '读取：' + a : '读取文件（没有给出路径）';
        case '手机写文件': return a ? '写入：' + a.split('|')[0] : '写入文件（没有给出路径）';
        case '手机删除文件': return a ? '⚠️ 删除：' + a : '删除文件（没有给出路径）';
        default: return '';
    }
}

// 把中文标签（[操作:问用户…]）翻成 { question }。认不出返回 null，调用方据此给一句可照做的写法。
function parseAskUserTag(raw) {
    const text = String(raw || '').trim();
    if (!text) return null;
    const question = text.replace(/^(问用户|询问用户)\s*[:：]?\s*/, '').trim();
    return question ? { question } : null;
}

/** 问用户标签在过程行里的参数摘要 */
function summarizeAskUserArgs(args) {
    const a = args || {};
    return String(a.question || '').slice(0, 80);
}
