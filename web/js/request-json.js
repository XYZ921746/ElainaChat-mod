// 同源 HTTP 请求的唯一实现：超时、外部中止、JSON 解析、错误归一都在这里。
// 为什么要有这一层：AbortController + setTimeout + finally clearTimeout 这套组合在页面里
// 被抄了十几份，每份都要处理「内部超时」与「外部主动中止」两种 AbortError 的区分 ——
// 漏一处就会把用户点停止当成超时、或把超时当成用户取消。收成一份，只在这里对。
//
// 两种超时语义，调用方按需选：
//   fetchWithTimeout —— 超时抛 REQUEST_TIMEOUT，错误信息面向用户（"等待 N 秒没有收到…"）。
//   requestJson      —— 同上，但额外把响应体解析成 JSON 并归一成 { ok, status, payload, message }，
//                       失败不抛而是返回 ok:false（调用方要的通常是"分支处理"而不是异常）。
'use strict';

/* 把内部计时器与外部 signal 合成一个 AbortSignal，并在结束时清掉计时器。
   返回 { signal, cleanup, didTimeout }：didTimeout() 用来区分「超时」与「用户中止」，
   两者都是 AbortError，只看 error.name 分不开。 */
function createRequestAbort(timeoutMs, externalSignal) {
    const controller = (typeof AbortController === 'function') ? new AbortController() : null;
    let timedOut = false;
    let timer = null;
    if (controller && Number.isFinite(timeoutMs) && timeoutMs > 0) {
        timer = setTimeout(() => {
            timedOut = true;
            try { controller.abort(); } catch (e) { /* 忽略 */ }
        }, timeoutMs);
    }
    const abortFromExternal = () => { try { controller && controller.abort(); } catch (e) { /* 忽略 */ } };
    if (controller && externalSignal && typeof externalSignal.addEventListener === 'function') {
        if (externalSignal.aborted) abortFromExternal();
        else externalSignal.addEventListener('abort', abortFromExternal, { once: true });
    }
    return {
        signal: controller ? controller.signal : undefined,
        didTimeout: () => timedOut,
        cleanup() {
            if (timer) clearTimeout(timer);
            if (externalSignal && typeof externalSignal.removeEventListener === 'function') {
                externalSignal.removeEventListener('abort', abortFromExternal);
            }
        }
    };
}

/* 带超时的 fetch：超时转成 REQUEST_TIMEOUT，外部中止保持 AbortError（调用方按"用户取消"安静收尾）。
   超时错误优先用 ClientApiError（页面各处按 .code 分类、按类型分支），拿不到时才退化成带 code 的 Error。 */
async function fetchWithTimeout(url, options = {}, timeoutMs = 30000, externalSignal = null) {
    const abort = createRequestAbort(timeoutMs, externalSignal || options.signal);
    const init = Object.assign({}, options, { signal: abort.signal });
    try {
        return await fetch(url, init);
    } catch (error) {
        // 内部超时且外部没中止 → 是超时；外部也中止了就按用户取消处理（别把停止说成超时）。
        if (abort.didTimeout() && !(externalSignal && externalSignal.aborted)) {
            const seconds = Math.round(Number(timeoutMs) / 1000);
            const message = '等待 ' + seconds + ' 秒没有收到响应，连接已按超时断开（timeout）。';
            if (typeof ClientApiError === 'function') {
                throw new ClientApiError('REQUEST_TIMEOUT', message, { retryable: true });
            }
            const timeoutError = new Error(message);
            timeoutError.name = 'TimeoutError';
            timeoutError.code = 'REQUEST_TIMEOUT';
            timeoutError.retryable = true;
            throw timeoutError;
        }
        throw error;
    } finally {
        abort.cleanup();
    }
}

/* 同源 JSON 请求的通用出口。
   expectOk 为 true（默认）时按「HTTP 2xx 且 payload.ok !== false」判定成功，否则回 ok:false。
   返回 { ok, status, payload, message, rawText }，不抛异常 —— 调用方几乎都在做分支处理，
   抛出去反而要写一层 try/catch 包住整段业务逻辑。网络层失败（超时 / 断网）同样折算成 ok:false，
   status 为 0，与「服务端回了错误」区分开（0 = 没连上）。 */
async function requestJson(url, options = {}) {
    const {
        timeoutMs = 30000,
        signal: externalSignal = null,
        expectOk = true,
        ...init
    } = options;
    const headers = Object.assign({}, init.headers || {});
    if (init.body && typeof init.body === 'string' && !headers['Content-Type']) {
        headers['Content-Type'] = 'application/json';
    }
    let response;
    try {
        response = await fetchWithTimeout(url, Object.assign({}, init, { headers }), timeoutMs, externalSignal);
    } catch (error) {
        const timedOut = error && error.code === 'REQUEST_TIMEOUT';
        return {
            ok: false,
            status: 0,
            payload: null,
            rawText: '',
            timedOut,
            message: timedOut
                ? error.message
                : String((error && error.message) || '请求没有发出去')
        };
    }
    // 优先用 response.json()：它是标准 Response 的方法，也是各处测试桩提供的唯一方法；
    // 拿不到原文时才退到 text()（需要 rawText 的调用方另说，这里只保证 payload 能解析出来）。
    let rawText = '';
    let payload = null;
    if (typeof response.json === 'function') {
        try { payload = await response.json(); } catch (e) { payload = null; }
    }
    if (payload === null && typeof response.text === 'function') {
        try {
            rawText = await response.text();
            payload = rawText ? JSON.parse(rawText) : null;
        } catch (e) { payload = null; }
    }
    const ok = expectOk
        ? (response.ok && payload && payload.ok !== false)
        : response.ok;
    return {
        ok,
        status: response.status,
        payload,
        rawText,
        timedOut: false,
        message: String((payload && payload.message) || (ok ? '' : 'HTTP ' + response.status))
    };
}
