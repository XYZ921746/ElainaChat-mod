// 电脑窗口操作（CUA 式）：[操作:电脑…] 与 pc_ui_action 工具的执行链。
// 请求由服务端 /api/agent/pcui 执行（窗口截图、UI Automation 控件树、窗口消息投递与系统输入）。
// 安全边界：总开关（agentScreenEnabled，允许依蕾娜操作电脑）+ 应用级授权（首次操作某应用时确认，允许后可记住）。
'use strict';

// 工具 action（英文）→ 服务端中文动作名
const PC_UI_SERVER_ACTION = {
    status: '电脑状态', windows: '电脑窗口列表', tree: '电脑控件树', screenshot: '电脑窗口截图',
    click: '电脑点击', drag: '电脑拖拽', scroll: '电脑滚动', type: '电脑输入', key: '电脑按键',
    activate: '电脑激活', open: '电脑打开', wait: '电脑等待',
};

const PC_UI_ACTION_LABEL = {
    status: '电脑状态', windows: '窗口列表', select: '选择窗口', tree: '控件树', screenshot: '窗口截图',
    click: '点击', drag: '拖拽', scroll: '滚动', type: '输入文字', key: '按键',
    activate: '激活窗口', open: '打开应用', wait: '等待',
};

// 需要目标窗口对象的 action（都要应用级授权）。
const PC_UI_WINDOW_ACTIONS = new Set(['tree', 'screenshot', 'click', 'drag', 'scroll', 'type', 'key', 'activate']);

// 最近一次窗口列表 / 控件树快照（元素引用如 #3 解析成中心坐标）。
let pcuiLastWindows = [];
let pcuiLastTree = null;
// 本会话临时允许的应用（不写设置）。
let pcuiSessionApps = new Set();

function pcuiAllowedApps() {
    const list = state.settings.agentScreenAllowedApps;
    return Array.isArray(list) ? list.map(String) : [];
}

function pcuiAppIsAllowed(app) {
    const key = String(app || '').toLowerCase();
    if (!key) return false;
    if (pcuiSessionApps.has(key)) return true;
    return pcuiAllowedApps().some((a) => String(a).toLowerCase() === key);
}

function pcuiPersistAllows() {
    try {
        if (typeof persistSettings === 'function') persistSettings();
        if (window.Store && typeof Store._flush === 'function') Store._flush();
    } catch (e) { /* 持久化失败不拦操作 */ }
}

/** 应用级授权：首次操作某应用时弹一次确认；允许后记住到设置（可在设置里清除）。 */
async function pcuiEnsureAppApproval(app, windowInfo) {
    const name = String(app || '').trim() || '未知应用';
    if (app && pcuiAppIsAllowed(app)) return true;
    const rt = window.agentRuntime;
    const detail = 'AI 想操作应用「' + name + '」'
        + (windowInfo && windowInfo.title ? ' 的窗口「' + windowInfo.title + '」' : '')
        + '：可以截取它的画面、读取它的控件树，并向它发送点击 / 输入 / 按键。'
        + '\n\n⚠️ 点击 / 输入 / 按键可投递给这个窗口，也可直接使用系统鼠标和键盘。'
        + '\n允许后会记住这个应用（可在「设置 → 能力 → 电脑屏幕操作」里清除已保存的应用授权）。';
    let ok = false;
    try {
        ok = await rt.requestApproval('操作应用 ' + name, detail, { forceAsk: true });
    } catch (e) { ok = false; }
    if (!ok) return false;
    if (app) {
        pcuiSessionApps.add(String(app).toLowerCase());
        const list = pcuiAllowedApps();
        if (!list.some((a) => String(a).toLowerCase() === String(app).toLowerCase())) {
            list.push(String(app));
            state.settings.agentScreenAllowedApps = list;
            pcuiPersistAllows();
            renderAgentScreenAllows();
        }
    }
    return true;
}

function renderAgentScreenAllows() {
    const box = document.getElementById('agentScreenAllowedList');
    if (!box) return;
    const list = pcuiAllowedApps();
    if (!list.length) {
        box.textContent = '还没有保存的应用授权。';
        return;
    }
    box.textContent = '已保存允许的应用：' + list.join('、');
}

document.getElementById('agentScreenAllowedClearBtn')?.addEventListener('click', () => {
    state.settings.agentScreenAllowedApps = [];
    pcuiSessionApps = new Set();
    pcuiPersistAllows();
    renderAgentScreenAllows();
});

/** 服务端的拒绝码 → 本页措辞。用户当前就在这个界面，页面比服务端更清楚该指向哪个开关。 */
function pcuiFailureText(payload) {
    const fallback = String(payload?.message || payload?.text || '电脑屏幕操作失败');
    switch (String(payload?.code || '')) {
        case 'PCUI_LOCAL_ONLY':
            return '只有本机能用电脑屏幕操作：它能截屏并控制鼠标键盘，所以不对局域网开放。';
        case 'AGENT_DISABLED':
            return AGENT_DISABLED_NOTE;
        case 'PCUI_DISABLED':
            return '电脑屏幕操作没有打开。需要的话请在「设置 → 能力 → 电脑屏幕操作」里打开「允许依蕾娜操作电脑」。';
        default:
            return fallback;
    }
}

// 同一条回复里的多个电脑操作标签必须按顺序执行：并发下「点击 → 输入」会乱序。
let pcUiOpTail = Promise.resolve();

function enqueuePcUiOperation(input, traceItem) {
    const run = pcUiOpTail.then(
        () => runAgentPcUiOperation(input, traceItem),
        () => runAgentPcUiOperation(input, traceItem)
    );
    pcUiOpTail = run.catch(() => {});
    return run;
}

/** 新一轮任务不再继承上一轮挂住的屏幕操作调用。 */
function resetPcUiOperationQueue() {
    pcUiOpTail = Promise.resolve();
}

// --- 标签通道（[操作:电脑…]）→ 与工具通道同一份结构化调用 ---

function parsePcUiTagArgs(parsed) {
    const a = String(parsed.args || '').trim();
    const fields = a.split(/\s+/).filter(Boolean);
    const num = (s) => parseInt(String(s || '').replace(/^["']|["']$/g, ''), 10);
    switch (parsed.action) {
        case '电脑窗口列表': case '电脑查看窗口':
            return { action: 'windows', params: {} };
        case '电脑控件树': {
            const params = {};
            if (fields[0]) params.max_elements = num(fields[0]);
            return { action: 'tree', params };
        }
        case '电脑窗口截图': case '电脑截图':
            return { action: 'screenshot', params: {} };
        case '电脑选择窗口':
            return a ? { action: 'select', params: { window: a } } : null;
        case '电脑状态':
            return { action: 'status', params: {} };
        case '电脑等待': {
            const params = {};
            if (fields[0]) params.ms = num(fields[0]);
            return { action: 'wait', params };
        }
        case '电脑激活':
            return { action: 'activate', params: {} };
        case '电脑打开':
            return a ? { action: 'open', params: { target: a } } : null;
        case '电脑点击': {
            if (fields.length < 2) return null;
            const params = { x: num(fields[0]), y: num(fields[1]) };
            if (fields[2]) params.button = fields[2];
            return { action: 'click', params };
        }
        case '电脑拖拽': case '电脑滑动': {
            if (fields.length < 4) return null;
            const params = { x: num(fields[0]), y: num(fields[1]), to_x: num(fields[2]), to_y: num(fields[3]) };
            if (fields[4]) params.duration_ms = num(fields[4]);
            return { action: 'drag', params };
        }
        case '电脑滚动': {
            if (fields.length < 3) return null;
            const dirText = String(fields[2]).toLowerCase();
            const params = {
                x: num(fields[0]), y: num(fields[1]),
                direction: /^(上|up|向上)$/.test(dirText) ? 'up' : 'down',
            };
            if (fields[3]) params.amount = num(fields[3]);
            return { action: 'scroll', params };
        }
        case '电脑输入':
            return a ? { action: 'type', params: { text: a } } : null;
        case '电脑按键':
            return a ? { action: 'key', params: { key: a } } : null;
    }
    return null;
}

/** 把两条通道的输入归一成 { action(英文), params }。 */
function normalizePcUiCall(input) {
    if (input && typeof input.raw === 'string') {
        const parsed = parsePcUiOperation(input.raw);
        if (!parsed) {
            return {
                error: '无法识别的电脑操作：' + String(input.raw || '').trim()
                    + '\n可用标签：电脑窗口列表 / 电脑选择窗口 <id> / 电脑控件树 / 电脑窗口截图 / 电脑状态 / '
                    + '电脑点击 x y [button] / 电脑拖拽 x1 y1 x2 y2 [毫秒] / 电脑滚动 x y 上|下 [格数] / '
                    + '电脑输入 文字 / 电脑按键 Enter|Ctrl+C / 电脑激活 / 电脑打开 应用名 / 电脑等待 毫秒',
            };
        }
        const converted = parsePcUiTagArgs(parsed);
        if (!converted) return { error: '这条电脑操作的参数不完整：' + describePcUiOperation(parsed) };
        return converted;
    }
    const action = String(input && input.action || '').trim().toLowerCase();
    if (!PC_UI_SERVER_ACTION[action] && action !== 'select') {
        return {
            error: '未知的电脑操作 action：' + action
                + '（可用：status / windows / select / tree / screenshot / click / drag / scroll / type / key / activate / open / wait）',
        };
    }
    const params = {};
    for (const k of Object.keys(input || {})) {
        if (k === 'raw' || k === 'action') continue;
        if (input[k] !== undefined && input[k] !== null) params[k] = input[k];
    }
    return { action, params };
}

function summarizePcUiArgs(action, params) {
    const p = params || {};
    switch (action) {
        case 'click':
            return (p.element ? '元素 ' + p.element + ' ' : '')
                + '(' + (p.x == null ? '?' : p.x) + ',' + (p.y == null ? '?' : p.y) + ')'
                + (p.button ? ' ' + p.button : '') + (p.use_system_input === true ? ' 系统输入' : '');
        case 'drag':
            return '(' + (p.x || 0) + ',' + (p.y || 0) + ') → (' + (p.to_x || 0) + ',' + (p.to_y || 0) + ')'
                + (p.use_system_input === true ? ' 系统输入' : '');
        case 'scroll':
            return (p.direction || '') + ' ' + (p.amount || 3) + ' 格 @(' + (p.x || 0) + ',' + (p.y || 0) + ')';
        case 'type':
            return String(p.text || '').slice(0, 60);
        case 'key':
            return String(p.key || '');
        case 'open':
            return String(p.target || '');
        case 'select': case 'activate': case 'tree': case 'screenshot':
            return String(p.window || '') || '当前选中窗口';
        case 'wait':
            return String(p.ms || 500) + ' 毫秒';
        default:
            return '';
    }
}

function findPcUiWindowInfo(id) {
    const want = String(id || '').trim();
    if (!want) return null;
    for (const w of pcuiLastWindows) {
        if (w && w.id === want) return w;
    }
    if (state._pcuiWindow && state._pcuiWindow.id === want) return state._pcuiWindow;
    return null;
}

/** 元素引用（#3 / 3 / e3）→ 最近一次控件树快照里的中心点（窗口截图坐标）。 */
function resolvePcUiElement(ref, windowId) {
    const raw = String(ref == null ? '' : ref).trim().replace(/^[#eE]+/, '');
    const n = parseInt(raw, 10);
    if (!n || n < 1) return { error: '元素引用不合法：' + String(ref) + '（写如 #3）' };
    const tree = pcuiLastTree;
    if (!tree || !Array.isArray(tree.elems) || !tree.elems.length) {
        return { error: '还没有控件树快照：先调 tree（电脑控件树）读一次，再按元素引用点击。' };
    }
    if (windowId && tree.window && tree.window !== String(windowId)) {
        return { error: '控件树是另一个窗口的快照：先对目标窗口重读 tree。' };
    }
    const elem = tree.elems.find((e) => Number(e.ref) === n);
    if (!elem) {
        return { error: '控件树里没有 #' + n + '（共 ' + tree.elems.length + ' 个元素，编号从 1 开始）。' };
    }
    return { x: Number(elem.x) || 0, y: Number(elem.y) || 0 };
}

// 两条通道送达方式必须分开（同 doAgentFile）：工具通道由 runToolCalls 以 role:'tool'
// 回灌，再插消息会说两遍；标签通道没有外层调用者，结果只能自己放进对话并排下一次续跑。
async function runAgentPcUiOperation(input, traceItem) {
    const rt = window.agentRuntime;
    const call = normalizePcUiCall(input || {});
    let ownTrace = !traceItem;
    if (call.error) {
        const m = call.error;
        if (ownTrace) {
            traceItem = recordTurnTool({
                kind: 'pcui', title: '电脑窗口 · 参数错误',
                summary: String(input && (input.raw || input.action) || '').slice(0, 120), state: 'error', result: m,
            });
        } else {
            updateTurnTool(traceItem, { state: 'error', result: m });
        }
        agentSessionRecordFailure(m, { progress: false, summary: '电脑操作参数错误' });
        return { ok: false, text: m };
    }
    const { action, params } = call;
    const label = PC_UI_ACTION_LABEL[action] || action;
    const summary = summarizePcUiArgs(action, params);
    if (ownTrace) {
        traceItem = recordTurnTool({
            kind: 'pcui', title: '电脑窗口 · ' + label, summary,
            args: JSON.stringify(params || {}).slice(0, 300), state: 'running',
        });
    } else {
        updateTurnTool(traceItem, { kind: 'pcui', title: '电脑窗口 · ' + label, summary });
    }
    if (IS_NATIVE_APP) {
        const m = '当前是安卓 App，电脑屏幕操作只支持电脑侧。请在电脑上运行本应用。';
        updateTurnTool(traceItem, { state: 'stopped', result: m });
        agentSessionRecordFailure(m, { progress: false, summary: '电脑屏幕操作只支持电脑侧' });
        return { ok: false, text: m };
    }
    if (agentAccessDisabled()) {
        updateTurnTool(traceItem, { state: 'stopped', result: AGENT_DISABLED_NOTE });
        agentSessionRecordFailure(AGENT_DISABLED_NOTE, { progress: false, summary: 'AI 权限已关闭' });
        return { ok: false, text: AGENT_DISABLED_NOTE };
    }
    // 注册表 available() 只影响工具清单，标签通道仍会派发到这里，开关必须在执行器里再判一次。
    if (state.settings.agentScreenEnabled !== true) {
        const m = '电脑屏幕操作没有打开。需要的话请在「设置 → 能力 → 电脑屏幕操作」里打开「允许依蕾娜操作电脑」。';
        updateTurnTool(traceItem, { state: 'stopped', result: m });
        agentSessionRecordFailure(m, { progress: false, summary: '电脑屏幕操作没有打开' });
        return { ok: false, text: m };
    }
    // 首个 PC 动作实际执行前启动子代理会话（与手机侧同款；已在运行时幂等）
    if (typeof agentSessionStart === 'function') agentSessionStart(state._agentGoal);

    const finishOk = (text) => {
        updateTurnTool(traceItem, {
            state: 'ok',
            result: text.length > 4000 ? text.slice(0, 4000) + '\n…（已截断）' : text,
        });
        const sum = '电脑窗口 · ' + label + '：' + summary;
        const routed = (typeof agentSessionRouteResult === 'function') && agentSessionRouteResult(text, { summary: sum });
        if (!routed && ownTrace) insertAgentResult(text, { continueLoop: true, asContext: true });
        return { ok: true, text: routed ? sum + '（完成，结果已回灌子代理）' : text };
    };
    const finishFail = async (text, stopped) => {
        updateTurnTool(traceItem, { state: stopped ? 'stopped' : 'error', result: text });
        const routed = (typeof agentSessionRouteResult === 'function')
            && agentSessionRouteResult(text, { progress: false, summary: '电脑窗口 · ' + label + '失败' });
        if (stopped) {
            agentSessionRecordFailure(text, { asContext: true, progress: false, summary: '用户未允许电脑操作' });
        } else if (!routed && ownTrace) {
            await explainAgentFailure(text);
        }
        return { ok: false, text };
    };

    // 选择窗口是前端的窗口对象动作（从最近一次窗口列表里选，不发服务端）；应用授权也在这里做。
    if (action === 'select') {
        const w = findPcUiWindowInfo(params.window);
        if (!w) {
            return finishFail('窗口列表里没有 ' + String(params.window || '（空）') + '：先调 windows（电脑窗口列表）刷新列表，再把它的 id 交给 select。');
        }
        const allowed = await pcuiEnsureAppApproval(w.app, w);
        if (!allowed) {
            return finishFail('用户没有允许操作应用「' + (w.app || '未知应用') + '」。请换一种方式，或先向用户说明为什么要操作它。', true);
        }
        state._pcuiWindow = { id: w.id, title: w.title, app: w.app };
        pcuiLastTree = null;
        return finishOk('已选中窗口「' + w.title + '」（' + (w.app || '未知程序') + '，id ' + w.id + '）'
            + (w.foreground ? '' : '；它不在前台：点击/输入默认走窗口消息投递，不抢焦点') + '。'
            + '后续动作省略 window 时都作用在这个窗口。下一步用 tree（电脑控件树）或 screenshot（电脑窗口截图）看内容。');
    }

    // 需要窗口对象的动作：解析窗口（显式 window 参数或当前选中窗口），再检查应用级授权。
    const winNeeded = PC_UI_WINDOW_ACTIONS.has(action);
    let windowInfo = null;
    if (winNeeded) {
        const id = String(params.window || (state._pcuiWindow && state._pcuiWindow.id) || '').trim();
        if (!id) {
            return finishFail('这个动作需要先选窗口：先调 windows 拿窗口 id，再调 select 选中它（或把 id 传给 window 参数）。');
        }
        windowInfo = findPcUiWindowInfo(id);
        if (!windowInfo) {
            return finishFail('窗口列表里没有 ' + id + '：先调 windows（电脑窗口列表）刷新列表再试。');
        }
        params.window = id;
        const allowed = await pcuiEnsureAppApproval(windowInfo.app, windowInfo);
        if (!allowed) {
            return finishFail('用户没有允许操作应用「' + (windowInfo.app || '未知应用') + '」。请换一种方式，或先向用户说明为什么要操作它。', true);
        }
    }

    if (action === 'click' && params.element !== undefined && params.element !== null && params.element !== '') {
        const resolved = resolvePcUiElement(params.element, params.window);
        if (resolved.error) return finishFail(resolved.error);
        params.x = resolved.x;
        params.y = resolved.y;
    }
    if (action === 'click' && (params.x === undefined || params.y === undefined)) {
        return finishFail('click 需要坐标：x 与 y（窗口截图里的像素坐标），或 element（控件树的元素引用如 #3）。');
    }

    // 启动应用在逐条确认档问一次（应用级授权在 select/操作窗口时才发生）。
    if (action === 'open' && agentAccessAsksBeforeChange() && rt) {
        const allowed = await rt.requestApproval('电脑打开', 'AI 想启动应用：' + String(params.target || ''), { forceAsk: true });
        if (!allowed) {
            return finishFail('用户没有允许启动：' + String(params.target || ''), true);
        }
    }

    try {
        const controller = new AbortController();
        if (rt && typeof rt.track === 'function') rt.track(controller);
        const res = await fetch('/api/agent/pcui', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            signal: controller.signal,
            body: JSON.stringify({ access: currentAgentAccess(), action: PC_UI_SERVER_ACTION[action], params }),
        });
        const payload = await res.json().catch(() => null);
        if (!payload) {
            return await finishFail('电脑屏幕接口返回的不是 JSON（HTTP ' + res.status + '）');
        }
        if (!payload.ok) {
            return await finishFail(pcuiFailureText(payload));
        }
        if (action === 'windows' && Array.isArray(payload.windows)) {
            pcuiLastWindows = payload.windows;
        }
        if (action === 'tree' && Array.isArray(payload.elems)) {
            pcuiLastTree = { window: params.window, at: Date.now(), elems: payload.elems };
        }
        // 截图交给下一条模型请求：与手机截图复用同一条图片回灌链路。
        if (payload.imageBase64 && typeof setPendingAgentImage === 'function') {
            setPendingAgentImage('data:' + (payload.imageMime || 'image/jpeg') + ';base64,' + payload.imageBase64);
        }
        const text = String(payload.text || '');
        return finishOk(text);
    } catch (err) {
        if (err && (err.name === 'AbortError' || err.agentAborted)) {
            updateTurnTool(traceItem, { state: 'stopped', result: '已停止' });
            return { ok: false, text: '已停止' };
        }
        const reason = String((err && err.message) || err || '电脑屏幕操作失败');
        return await finishFail(reason);
    }
}
