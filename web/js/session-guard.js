// 会话到期检测与滑动续期。
//
// 规则：**24 小时没有任何操作才失效**，有操作就一直续。
// 失效后直接跳登录页 —— 不等、不挂提示条：能走到「失效」这一步，
// 说明用户已经 24 小时没动过，此刻不存在「正在操作被打断」的问题。
//
// 为什么续期不能靠普通请求：后台轮询（日志缓存 15s、网瘾鱼定时器、SSE 重连）
// 也在发请求，如果它们能续期，页面开着不动就永远不过期。所以续期只由
// 真实交互触发，调专用接口 /api/auth/touch。
//
// 为什么能直接跳：会话失效的唯一条件是 24 小时无操作，而用户此刻的任何一次
// 点击/输入都会先触发 touch 把它续上。所以「撞到 401」这个时刻，用户必然
// 不是在打字、不是在等回复 —— 直接跳不会打断任何正在进行的操作。

const SESSION_TOUCH_MIN_INTERVAL_MS = 60 * 1000;
const SESSION_TOUCH_PATH = '/api/auth/touch';

let sessionExpiredHandled = false;
let lastTouchAt = 0;
let touchInFlight = false;

/** 是否应当判定为「本机会话失效」：只有服务端明确说需要登录才算。 */
function isSessionExpiredPayload(status, payload) {
    if (Number(status) !== 401) return false;
    if (!payload || typeof payload !== 'object') return false;
    // needLogin 是服务端鉴权闸门的专用标记；服务商透传的 401 不会带它。
    return payload.needLogin === true || payload.code === 'AUTH_REQUIRED';
}

/** 立刻去登录页。next 只在站内应用页之间传递：登录后回到刷新前这一屏。 */
function goToLogin() {
    if (sessionExpiredHandled) return;
    sessionExpiredHandled = true;
    try {
        const here = location.pathname + location.search;
        const isAppPage = /^\/(chat|notes|memory|diary|settings|achievements|store)(\/|$)/.test(location.pathname);
        location.href = isAppPage ? '/login?next=' + encodeURIComponent(here) : '/login';
    } catch (e) {
        try { location.href = '/login'; } catch (e2) { /* 忽略 */ }
    }
}

/**
 * 会话失效：直接跳登录页。多次 401 并发时只跳一次。
 * 判定与跳转都收在这里，各轮询点只管把 401 交给 watch()。
 */
function notifySessionExpired() {
    goToLogin();
}

/**
 * 用户还在用：把 24 小时窗口往后推。
 * 节流到一分钟一次：连续打字、连续切会话不必每一下都发请求。
 */
function touchSession(force) {
    if (sessionExpiredHandled) return;
    const now = Date.now();
    if (!force && now - lastTouchAt < SESSION_TOUCH_MIN_INTERVAL_MS) return;
    if (touchInFlight) return;
    lastTouchAt = now;
    touchInFlight = true;
    fetch(SESSION_TOUCH_PATH, { method: 'POST', cache: 'no-store' })
        .then((res) => {
            // 失效了就直接跳：这里能收到 401 说明窗口确实过了 24 小时。
            if (res.status === 401) {
                const copy = typeof res.clone === 'function' ? res.clone() : null;
                if (!copy) { goToLogin(); return; }
                copy.json().then((payload) => {
                    if (isSessionExpiredPayload(res.status, payload)) goToLogin();
                }).catch(() => { goToLogin(); });
            }
        })
        .catch(() => { /* 网络失败不算失效：下一次交互再试 */ })
        .finally(() => { touchInFlight = false; });
}

/** 包装一次 fetch 的响应判定：命中「需要登录」就直接跳，原样返回响应让调用方继续处理。 */
function watchSessionResponse(response) {
    try {
        if (!response || response.status !== 401) return response;
        // 401 的正文可能已经被调用方读走：克隆一份再解析，读不到就按不是会话问题处理。
        const copy = typeof response.clone === 'function' ? response.clone() : null;
        if (!copy) return response;
        copy.json().then((payload) => {
            if (isSessionExpiredPayload(response.status, payload)) notifySessionExpired();
        }).catch(() => { /* 不是 JSON：不是本机鉴权响应 */ });
    } catch (e) { /* 判定失败不影响原响应 */ }
    return response;
}

/** 重新登录成功后清掉「已处理」标记（页面通常已重载，这里只防御同页复用）。 */
function resetSessionGuard() {
    sessionExpiredHandled = false;
    lastTouchAt = 0;
}

window.ElainaSession = {
    isExpiredPayload: isSessionExpiredPayload,
    notify: notifySessionExpired,
    watch: watchSessionResponse,
    touch: touchSession,
    reset: resetSessionGuard,
    goToLogin: goToLogin,
};

// 真实交互即续期：这几种事件覆盖了「用户还在用」的主要形态。
// 不用 mousemove / scroll 之类的高频事件：它们会在用户只是把鼠标停在页面上时也续期，
// 那就退化成「页面开着就一直有效」了。
(function bindInteractionTouch() {
    const onInteract = () => touchSession(false);
    document.addEventListener('pointerdown', onInteract, { passive: true });
    document.addEventListener('keydown', onInteract);
    document.addEventListener('submit', onInteract, true);
    // 切回前台是明确的「我回来了」信号：直接强制续一次，不受节流限制。
    document.addEventListener('visibilitychange', () => {
        if (!document.hidden) touchSession(true);
    });
})();
