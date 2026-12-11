// 后端存活监测：/api/server-info 在鉴权闸门之前、任何登录态都回 200，用它区分「服务活着」
// 与「进程没了」。APK 上用 __nodeBase 绝对地址探测 —— 转发层 nodeDown 之后探针仍能跑，
// 先于转发层发现恢复；桌面用同源相对地址。
//
// 掉线后 /api/logs/tail 随进程消失（日志在内存环形缓冲里），磁盘日志前端读不到，
// 所以正常时就把增量日志缓存在页面内存里：点「查看详细」看到的是断线前最后几分钟，
// 而不是一个已经连不上的端点。
//
// 掉线后整页切到失败视图：原页面留在 DOM 里（恢复后原样返回），用户不再停留在一个
// 所有请求都会失败、只能在原地干等的界面上。store 自己的暂存/重放机制继续工作。

const SERVER_HEALTH_PROBE_MS = 2000;
const SERVER_HEALTH_RETRY_MS = 500;
const SERVER_HEALTH_FAIL_THRESHOLD = 2;
const SERVER_HEALTH_PROBE_TIMEOUT_MS = 2500;
const SERVER_HEALTH_START_GRACE_MS = 5000;
const SERVER_HEALTH_NATIVE_GRACE_MS = 25000;
const SERVER_LOG_POLL_MS = 15000;
const SERVER_LOG_WINDOW_MS = 10 * 60 * 1000;
const SERVER_LOG_MAX_ENTRIES = 400;
const SERVER_LOG_FETCH_LIMIT = 200;
const SERVER_LOG_REPORT_MAX_ENTRIES = 300;
const SERVER_LOG_LINE_MAX = 500;
const SERVER_LOG_REPORT_MAX_CHARS = 20000;

let serverHealthStarted = false;
let serverHealthTimer = null;
let serverLogTimer = null;
let serverProbeInFlight = false;
let serverLogInFlight = false;
let serverFailCount = 0;
let serverOffline = false;
let serverOfflineSince = 0;
let serverLastOkAt = 0;
let serverReloading = false;
let serverLogEntries = [];
let serverLogCursorTs = 0;
let serverLogCursorSeq = -1;

/* file:// 是直接打开本地文件：本来就没有后端可探，别把「没有」报成「异常」。 */
function serverHealthSupported() {
    return typeof location !== 'undefined' && /^https?:$/.test(String(location.protocol || ''));
}

function serverProbeTarget() {
    const base = (typeof window.__nodeBase === 'string' && window.__nodeBase) ? window.__nodeBase : '';
    return base + '/api/server-info';
}

/* 探针成功必须同时满足 HTTP 2xx 与 ok:true：APK 在 __nodeBase 缺失时相对路径会落到
   静态资产服务器，拿回 200 + index.html —— 只看状态码会把「打错地址」当成「服务活着」。 */
async function probeServerOnce() {
    if (!serverHealthSupported() || serverProbeInFlight) return serverOffline;
    serverProbeInFlight = true;
    let alive = false;
    try {
        const controller = (typeof AbortController === 'function') ? new AbortController() : null;
        const timer = controller ? setTimeout(() => {
            try { controller.abort(); } catch (e) { /* 忽略 */ }
        }, SERVER_HEALTH_PROBE_TIMEOUT_MS) : null;
        try {
            const response = await fetch(serverProbeTarget(), {
                method: 'GET',
                cache: 'no-store',
                // APK 上探针打的是 __nodeBase 绝对地址，绕过了 fetch 拦截层，凭据得自己补。
                headers: (typeof window.__nodeAuthHeaders === 'function') ? window.__nodeAuthHeaders() : undefined,
                signal: controller ? controller.signal : undefined
            });
            const payload = await response.json().catch(() => null);
            alive = Boolean(response.ok && payload && payload.ok === true);
        } finally {
            if (timer) clearTimeout(timer);
        }
    } catch (e) {
        alive = false;
    } finally {
        serverProbeInFlight = false;
    }
    handleServerProbeResult(alive);
    return serverOffline;
}

function handleServerProbeResult(alive) {
    if (alive) {
        serverFailCount = 0;
        serverLastOkAt = Date.now();
        if (!serverOffline) return;
        serverOffline = false;
        serverOfflineSince = 0;
        hideServerOfflinePage();
        // APK 的转发停用是本会话永久的：不广播恢复，横幅消失了但数据请求仍不走内嵌服务、
        // 插件路由也还是空清单。桌面没有监听者，事件本身无副作用。
        try { window.dispatchEvent(new CustomEvent('elaina:backend-revived')); } catch (e) { /* 忽略 */ }
        // 进程可能重启过：seq 会从 0 重来，沿用旧游标可能错位，直接重置后全量重拉。
        resetServerLogCursor();
        startServerLogPolling();
        void refreshServerLogCache(true);
        return;
    }
    if (serverOffline) {
        updateServerOfflinePage();
        return;
    }
    serverFailCount += 1;
    if (serverFailCount < SERVER_HEALTH_FAIL_THRESHOLD) {
        // 失败后 0.5 秒补查：死进程前台典型 1~3.5 秒出失败页（等巡检 + 探针失败耗时 + 补查）；
        // 卡死进程要等探针 2.5s 超时，约 5 秒。用户关掉后端后不该盯着原页面干等。
        setTimeout(() => {
            if (!serverOffline && serverHealthStarted) void probeServerOnce();
        }, SERVER_HEALTH_RETRY_MS);
        return;
    }
    serverOffline = true;
    serverOfflineSince = Date.now();
    showServerOfflinePage();
    // 掉线后日志轮询只会白等超时；恢复时由探针重新启动。
    stopServerLogPolling();
}

// —— 日志缓存 ——

function resetServerLogCursor() {
    serverLogCursorTs = 0;
    serverLogCursorSeq = -1;
    serverLogEntries = [];
}

/* 纯函数：按时间窗与条数上限裁剪。窗口同时防「页面开很久、日志无限攒」，
   条数上限防「短时间大量日志把内存撑大」—— 报告只需要最后几分钟的上下文。 */
function pruneServerLogEntries(entries, nowMs) {
    const cutoff = nowMs - SERVER_LOG_WINDOW_MS;
    let out = (Array.isArray(entries) ? entries : []).filter((entry) => Number(entry && entry.ts) >= cutoff);
    if (out.length > SERVER_LOG_MAX_ENTRIES) {
        out = out.slice(out.length - SERVER_LOG_MAX_ENTRIES);
    }
    return out;
}

function pruneServerLogCache(nowMs) {
    serverLogEntries = pruneServerLogEntries(serverLogEntries, nowMs);
}

async function refreshServerLogCache(forceFull) {
    if (!serverHealthSupported() || serverOffline || serverLogInFlight) return;
    if (!forceFull && typeof document !== 'undefined' && document.hidden) return;
    serverLogInFlight = true;
    try {
        const params = new URLSearchParams();
        if (!forceFull && serverLogCursorTs > 0) {
            params.set('since', String(serverLogCursorTs));
            params.set('sinceSeq', String(serverLogCursorSeq));
        }
        params.set('limit', String(SERVER_LOG_FETCH_LIMIT));
        const response = await fetch('/api/logs/tail?' + params.toString(), { cache: 'no-store' });
        if (!response.ok) {
            // 会话过期后这个 15 秒轮询会一直打 401，把日志查看器刷满真正的告警；
            // 判定交给 session-guard，它负责在用户空闲时把页面送去登录页。
            if (response.status === 401 && window.ElainaSession) {
                window.ElainaSession.watch(response);
                stopServerLogPolling();
            }
            return;
        }
        const payload = await response.json().catch(() => null);
        if (!payload || payload.ok !== true || !Array.isArray(payload.entries)) return;
        // 服务端回新→旧；缓存按时间正序，报告与渲染都顺着时间读。
        const batch = payload.entries.slice().reverse();
        for (const entry of batch) {
            const ts = Number(entry && entry.ts) || 0;
            if (!ts) continue;
            const seq = Number(entry && entry.seq);
            serverLogEntries.push({
                ts,
                seq: Number.isFinite(seq) ? seq : -1,
                level: String((entry && entry.level) || ''),
                tag: String((entry && entry.tag) || ''),
                message: String((entry && entry.message) || '')
            });
        }
        if (batch.length) {
            const last = batch[batch.length - 1];
            serverLogCursorTs = Number(last.ts) || serverLogCursorTs;
            const lastSeq = Number(last.seq);
            serverLogCursorSeq = Number.isFinite(lastSeq) ? lastSeq : serverLogCursorSeq;
        }
        pruneServerLogCache(Date.now());
    } catch (e) {
        // 缓存失败不影响主流程：掉线判定只看探针，别让日志接口的抖动改变横幅状态。
    } finally {
        serverLogInFlight = false;
    }
}

function startServerLogPolling() {
    if (serverLogTimer) return;
    serverLogTimer = setInterval(() => { void refreshServerLogCache(false); }, SERVER_LOG_POLL_MS);
}

function stopServerLogPolling() {
    if (serverLogTimer) {
        clearInterval(serverLogTimer);
        serverLogTimer = null;
    }
}

// —— 报告与横幅 ——

function formatServerClock(ts) {
    if (!ts) return '未知';
    const date = new Date(Number(ts));
    if (Number.isNaN(date.getTime())) return '未知';
    const pad = (n, width = 2) => String(n).padStart(width, '0');
    return pad(date.getHours()) + ':' + pad(date.getMinutes()) + ':' + pad(date.getSeconds());
}

function formatServerLogLine(entry) {
    const ts = Number(entry && entry.ts) || 0;
    const date = new Date(ts);
    const ms = Number.isNaN(date.getTime()) ? '000' : String(date.getMilliseconds()).padStart(3, '0');
    const level = String((entry && entry.level) || '').slice(0, 4).toUpperCase();
    const tag = String((entry && entry.tag) || '?');
    const message = String((entry && entry.message) || '').slice(0, SERVER_LOG_LINE_MAX);
    return '[' + formatServerClock(ts) + '.' + ms + '] [' + tag + '] ' + level + ' ' + message;
}

/* 纯函数：报告只依赖传入的数据，检查脚本可以脱开真实网络跑它。 */
function buildServerOfflineReportText(entries, offlineSince, lastOkAt, nowMs) {
    const lines = [];
    lines.push('断线时间：' + formatServerClock(offlineSince));
    lines.push('最后成功连接：' + (lastOkAt ? formatServerClock(lastOkAt) : '未知'));
    lines.push('');
    const cached = pruneServerLogEntries(entries, nowMs).slice(-SERVER_LOG_REPORT_MAX_ENTRIES);
    if (!cached.length) {
        lines.push('离线前没有缓存到服务端日志（服务可能在本页打开前就已不可用）。');
    } else {
        lines.push('服务端日志（最近 10 分钟，共 ' + cached.length + ' 条）：');
        for (const entry of cached) lines.push(formatServerLogLine(entry));
    }
    lines.push('');
    lines.push('这些日志只保存在当前页面内存里，重新加载后清空。');
    lines.push('如果重新加载后页面仍打不开，说明后端进程没有恢复，请重启应用。');
    let text = lines.join('\n');
    if (text.length > SERVER_LOG_REPORT_MAX_CHARS) {
        text = text.slice(0, SERVER_LOG_REPORT_MAX_CHARS) + '\n…（报告过长，已截断）';
    }
    return text;
}

function currentServerOfflineReport() {
    return buildServerOfflineReportText(serverLogEntries, serverOfflineSince, serverLastOkAt, Date.now());
}

function updateServerOfflinePage() {
    const desc = document.getElementById('serverOfflineDesc');
    if (!desc || !serverOfflineSince) return;
    const seconds = Math.max(0, Math.round((Date.now() - serverOfflineSince) / 1000));
    desc.textContent = '本机服务已断开，正在自动重试…（已断开 ' + seconds + ' 秒）';
}

/* 掉线后整页切到失败视图：原页面继续留在 DOM 里（恢复后原样返回），
   但用户看到的、能点的都只有失败页，不再对着一个所有请求都会失败的应用干等。 */
function showServerOfflinePage() {
    updateServerOfflinePage();
    const page = document.getElementById('serverOfflinePage');
    if (!page) return;
    page.classList.remove('hidden');
    page.classList.add('flex');
}

function hideServerOfflinePage() {
    const page = document.getElementById('serverOfflinePage');
    if (!page) return;
    page.classList.add('hidden');
    page.classList.remove('flex');
}

function bindServerOfflineActions() {
    const detail = document.getElementById('serverOfflineDetailBtn');
    if (detail) {
        detail.addEventListener('click', () => {
            const report = currentServerOfflineReport();
            if (typeof showCustomModal === 'function') {
                // plain：日志里的 [tag]、反引号、星号是原始内容，不能被轻量 Markdown 改写。
                showCustomModal({ title: '后端服务器异常', message: report, plain: true, showCancel: false, confirmText: '关闭' });
            } else if (typeof showCustomAlert === 'function') {
                showCustomAlert(report, '后端服务器异常');
            }
        });
    }
    const reload = document.getElementById('serverOfflineReloadBtn');
    if (reload) {
        reload.addEventListener('click', () => {
            if (serverReloading) return;
            serverReloading = true;
            reload.disabled = true;
            reload.textContent = '正在重新加载…';
            // 先让按钮状态渲染一帧再导航；刷新是用户明确要求的动作，不再二次确认。
            setTimeout(() => { location.reload(); }, 80);
        });
    }
}

// —— 启动与外部事件 ——

async function startServerHealth() {
    if (serverHealthStarted || !serverHealthSupported()) return;
    serverHealthStarted = true;
    bindServerOfflineActions();
    // APK 内嵌服务启动上限 20s：先等它就绪再判定，别把「正在启动」报成异常。
    if (window.__nodeReadyPromise) {
        try {
            await Promise.race([
                window.__nodeReadyPromise,
                new Promise((resolve) => setTimeout(resolve, SERVER_HEALTH_NATIVE_GRACE_MS))
            ]);
        } catch (e) { /* 就绪链内部已兜底，这里只取「结束了」这个信号 */ }
    } else {
        await new Promise((resolve) => setTimeout(resolve, SERVER_HEALTH_START_GRACE_MS));
    }
    void probeServerOnce();
    void refreshServerLogCache(true);
    if (serverHealthTimer) clearInterval(serverHealthTimer);
    serverHealthTimer = setInterval(() => {
        if (typeof document !== 'undefined' && document.hidden) return;
        void probeServerOnce();
    }, SERVER_HEALTH_PROBE_MS);
    startServerLogPolling();
}

// 后台标签页的定时器会被浏览器降频：回到前台先立即校正一次状态，不等下一个周期。
document.addEventListener('visibilitychange', () => {
    if (document.hidden || !serverHealthStarted) return;
    void probeServerOnce();
    void refreshServerLogCache(false);
});

// 保存失败是「后端可能已掉」的即时证据：在线态立刻补一次探针，让横幅更快出现；
// 离线态由探针自己的节奏负责，避免事件风暴。
window.addEventListener('elaina:store-save-failed', () => {
    if (!serverHealthStarted || serverOffline) return;
    void probeServerOnce();
});

// Web 后端的 save 网络失败会广播这个信号（见 store.js）：同样只做加速核实，
// 不改变 store 自己的暂存/重放行为。
window.addEventListener('elaina:backend-suspect', () => {
    if (!serverHealthStarted || serverOffline) return;
    void probeServerOnce();
});

window.ServerHealth = {
    start: startServerHealth,
    probeNow: probeServerOnce,
    isOffline: () => serverOffline,
    _test: {
        pruneServerLogEntries,
        buildServerOfflineReportText,
        formatServerLogLine,
        formatServerClock,
        probeTarget: serverProbeTarget,
        supported: serverHealthSupported
    }
};