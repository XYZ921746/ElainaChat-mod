// 设备网络出口：原生插件 → 本机中转 → 裸 fetch 三级降级，统一返回 { ok, status, rawText, payload }。
'use strict';

// 探测结果缓存成 Promise（首个请求可能比探测先到）；失败不缓存，否则整个页面会话会永久退回裸 fetch 撞 CORS。
let localRelayProbe = null;
function detectLocalRelay() {
    if (localRelayProbe) return localRelayProbe;
    localRelayProbe = (async () => {
        // APK 与 file://（Origin 是 null，服务端按跨站请求拒掉）都算没有中转，别白试。
        if (IS_NATIVE_APP) return false;
        if (location.protocol !== 'http:' && location.protocol !== 'https:') return false;
        try {
            const response = await fetchWithTimeout('/api/server-info', { method: 'GET' }, 5000);
            if (!response.ok) return false;
            const info = await response.json();
            return Boolean(info && info.ok);
        } catch {
            return false;
        }
    })().then((ok) => {
        if (!ok) localRelayProbe = null;
        return ok;
    });
    return localRelayProbe;
}


// Web 版绕开 CORS 的唯一办法：同源的 /api/relay 不触发预检，由 Node 去请求服务商；中转站常不发 CORS 头（OPTIONS 甚至回 405），裸 fetch() 只会抛 "Failed to fetch"。
async function relayRequest(url, { method = 'POST', headers = {}, body, timeoutMs = 120000 } = {}) {
    const response = await fetchWithTimeout('/api/relay', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url, method, headers, body, timeoutMs })
    }, timeoutMs + 10000);
    const rawText = await response.text();
    let payload = null;
    if (rawText) {
        try { payload = JSON.parse(rawText); } catch {}
    }
    // relayError 表示"连目标都没连上"，要与上游返回的错误分开报 —— 否则用户会去怪服务商。
    if (payload && payload.relayError) {
        throw new ClientApiError('UPSTREAM_UNAVAILABLE', String(payload.message || '本地中转请求失败'));
    }
    // 判据只能是 payload.needLogin：服务商的 401（Key 无效）会原样透传，按状态码判会把 Key 错报成本机登录失效。
    if (payload?.needLogin === true) {
        throw new ClientApiError('LOCAL_SERVER_UNAUTHORIZED',
            String(payload?.message || '本机服务的登录状态已失效，需要重新输入访问密码'));
    }
    return { ok: response.ok, status: response.status, rawText, payload };
}


// GET JSON 必须走设备层：APK 里 WebView 的 fetch 撞 CORS，而服务商并不都发 CORS 头。
async function getJsonFromDevice(url, headers = {}, timeoutMs = 20000) {
    const nativePlugin = getNativeByokHttpPlugin();
    if (nativePlugin?.get) {
        const result = await nativePlugin.get({
            url,
            headers,
            asText: true,
            timeoutMs
        });
        const rawText = String(result?.body || '');
        let payload = null;
        if (rawText) {
            try { payload = JSON.parse(rawText); } catch {}
        }
        return { ok: Boolean(result?.ok), status: Number(result?.status || 0), rawText, payload };
    }
    if (await detectLocalRelay()) {
        return await relayRequest(url, { method: 'GET', headers: { ...headers }, timeoutMs });
    }
    const response = await fetchWithTimeout(url, { method: 'GET', headers: { ...headers } }, timeoutMs);
    const rawText = await response.text();
    let payload = null;
    if (rawText) {
        try { payload = JSON.parse(rawText); } catch {}
    }
    return { ok: response.ok, status: response.status, rawText, payload };
}

function base64ToArrayBuffer(base64) {
    const binary = atob(String(base64 || '').replace(/\s+/g, ''));
    const bytes = new Uint8Array(binary.length);
    for (let index = 0; index < binary.length; index++) bytes[index] = binary.charCodeAt(index);
    return bytes.buffer;
}

// 从各种"OpenAI 兼容"实现里挖错误文案：OpenAI 在 error.message、DashScope 在 base_resp.status_msg、FastAPI 网关套 detail.error.message，漏掉最后一种就只剩兜底文案。
function extractProviderErrorMessage(payload) {
    if (!payload || typeof payload !== 'object') return '';
    const candidates = [
        payload.base_resp?.status_msg,
        payload.error?.message,
        payload.error,
        payload.message,
        payload.detail?.error?.message,
        payload.detail?.message,
        payload.detail,
        payload.msg
    ];
    for (const item of candidates) {
        if (typeof item === 'string' && item.trim()) return item.trim();
    }
    return '';
}

async function throwProviderResponseError(result, fallbackMessage) {
    const payload = result?.payload;
    const rawText = String(result?.rawText || '');
    let message = String(extractProviderErrorMessage(payload) || fallbackMessage).trim();
    // 本机会话过期：码必须由这里给，否则 inferApiErrorCode 会按 401 判成 APP_KEY_INVALID，
    // 把「该重新登录」说成「API Key 无效」。session-guard 负责在用户空闲时送去登录页。
    if (Number(result?.status || 0) === 401 && payload && payload.needLogin === true) {
        if (window.ElainaSession) window.ElainaSession.notify();
        throw new ClientApiError('LOCAL_SERVER_UNAUTHORIZED', '访问密码的登录状态已过期，需要重新登录', { status: 401 });
    }
    // 429 = 上游限流（不是请求写错）：补一句可执行提示，但不加重试 —— 无退避的自动重试只会撞得更狠。
    if (Number(result?.status || 0) === 429 && !/稍后|重试|频率|限流/.test(message)) {
        message += '（上游限流：请等 1～2 分钟再试；若同一个 Key 同时在跑语音识别和语音输出，两者共享同一份调用配额）';
    }
    // 状态码 + 截断原文压成一条日志（message / rawText / payload 基本是同一件事，一起打会记三遍）。
    console.error(`[Provider] HTTP ${Number(result?.status || 0)}: ${message}`
        + (rawText && rawText !== message ? ' | raw: ' + rawText.slice(0, 300) : ''));
    const error = new ClientApiError(inferApiErrorCode(Number(result?.status || 0), payload, rawText), message, {
        status: Number(result?.status || 0)
    });
    // 标记"详情已记过"：外层 catch 看到它就不再 console.error 一遍，同一次失败只留一条。
    error.providerLogged = true;
    throw error;
}



/* 服务商代理：搜索 / 语音合成 / 语音识别的请求构造与响应解析在 Go 端（/api/provider/*），
   页面只发配置与凭据。同源请求省掉 CORS 预检；显式带 AbortSignal 还能绕开 APK 拦截器
   对普通请求的 30s 硬顶（语音生成的超时本来就是 120s）。
   asBytes 读二进制音频并归一出 mp3 / wav；失败时统一回 {ok:false, status, message}，
   status 是上游状态码（0 = 没连上），前端按它做 Key 失效 / 限流等分类。 */
async function providerProxyRequest(kind, body, timeoutMs, asBytes) {
    const result = await providerProxyOnce(kind, body, timeoutMs, asBytes);
    // 服务端按 keyRef 查不到 Key（页面刚填、Store 防抖还没落盘）：带上调用方给的 inline key 重试一次。
    // 只在「明确给了 keyRef 却被判未解析」时发生，旧前端（只带 inline key）走不到这里。
    const unresolved = result && !result.ok && result.httpStatus === 409
        && result.payload && result.payload.keyUnresolved === true;
    if (!unresolved) return result;
    const inlineKey = String(body && body.inlineKey || '').trim();
    if (!inlineKey) return result;
    return providerProxyOnce(kind, Object.assign({}, body, { key: inlineKey }), timeoutMs, asBytes);
}

/* 代理请求的凭据字段：Web 端只发 keyRef，由服务端从密钥表读取，请求体里不再出现 Key；
   APK 的 Keystore 在启动后已同步到服务端（/api/secrets），所以两端都只发 keyRef；
   设置页测试按钮的草稿 Key 还没落盘，forceInline 让它直接走请求体（服务端优先用 inline）。
   inlineKey 只放进本地重试用的字段，请求体里是否发送由 forceInline 决定。 */
function providerKeyPayload(keyRef, inlineKey, forceInline = false) {
    // APK 的 Keystore 在启动后已同步到服务端（/api/secrets），所以两端都只发 keyRef。
    // 只有「还没落盘的草稿 Key」（设置页测试按钮）需要 inline —— 服务端查不到时回 409，本地再带 key 重试一次。
    const ref = String(keyRef || '');
    const inline = String(inlineKey || '');
    // 存在表明确说这把 Key 不存在、页面也没有草稿 Key 时，不要把 keyRef 发出去：
    // 本地网关（Ollama / LM Studio / 自建中转）可以完全不要 Key，发 keyRef 只会换来 409；
    // 真需要鉴权的公网服务会收到空 Key，由服务端回 APP_KEY_MISSING。
    const keyless = typeof secretKeylessMode !== 'undefined' && secretKeylessMode;
    const sendRef = (keyless && !forceInline && !inline && ref && !secretRefHasConfiguredKey(ref)) ? '' : ref;
    return {
        keyRef: sendRef,
        key: forceInline ? inline : '',
        inlineKey: inline
    };
}

/** ref 在存在表里是否已有凭据；未知（读取失败）按“有”处理，别让页面替服务端做否定判断。 */
function secretRefHasConfiguredKey(ref) {
    const text = String(ref || '');
    if (text.startsWith('provider:')) {
        return (typeof providerSecretConfigured === 'function')
            ? providerSecretConfigured(text.slice('provider:'.length))
            : true;
    }
    if (text.startsWith('setting:')) {
        return (typeof settingSecretConfigured === 'function')
            ? settingSecretConfigured(text.slice('setting:'.length))
            : true;
    }
    return true;
}

async function providerProxyOnce(kind, body, timeoutMs, asBytes) {
    // 超时与中止的合成统一走 request-json.js：这里保留自己的响应处理（音频要 arrayBuffer，
    // 不是 JSON），但不再重复那套 AbortController + setTimeout + 区分超时/中止的逻辑。
    const abort = createRequestAbort(timeoutMs, null);
    // inlineKey 只用于本地重试决策，绝不进请求体：Web 端的 Key 只该留在密钥表里。
    const { inlineKey, ...wireBody } = body || {};
    const init = {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(wireBody),
        signal: abort.signal
    };
    try {
        const response = await fetch('/api/provider/' + kind, init);
        if (asBytes) {
            if (response.ok) {
                const contentType = String(response.headers.get('content-type') || '');
                return {
                    ok: true,
                    status: response.status,
                    httpStatus: response.status,
                    bytes: await response.arrayBuffer(),
                    format: /mp3|mpeg/i.test(contentType) ? 'mp3' : 'wav'
                };
            }
            let payload = null;
            try { payload = await response.json(); } catch (e) { payload = null; }
            return {
                ok: false,
                status: Number(payload?.status) || 0,
                httpStatus: response.status,
                // payload 必须带出去：错误码（code）是服务端对失败原因的判定，
                // 丢在这里等于让页面按文案反猜，而音频链路恰恰是"缺 Key / 缺音色"最多的一条。
                payload,
                message: String(payload?.message || ('本机代理返回 HTTP ' + response.status))
            };
        }
        let payload = null;
        try { payload = await response.json(); } catch (e) { payload = null; }
        if (!payload || typeof payload !== 'object') {
            return {
                ok: false, status: 0, httpStatus: response.status,
                message: '本机代理返回了无法解析的响应（HTTP ' + response.status + '）'
            };
        }
        return {
            ok: payload.ok === true,
            status: Number(payload.status) || 0,
            httpStatus: response.status,
            payload
        };
    } finally {
        abort.cleanup();
    }
}

async function postProviderProxy(kind, body, timeoutMs = 30000) {
    return providerProxyRequest(kind, body, timeoutMs, false);
}

async function postProviderProxyAudio(body, timeoutMs = 120000) {
    return providerProxyRequest('tts', body, timeoutMs, true);
}

/* 代理失败 → ClientApiError：与 relay 路径同一套错误码与 429 提示，调用方只负责抛。
   把服务端给的 payload 一并传下去：code 是它对失败原因的判定（缺 Key / 缺配置 / 上游空结果），
   不传就只能按 message 文本反猜，猜错的代价是把"没填 Key"报成"请求内容有误"。 */
function providerProxyError(result, fallbackMessage) {
    const status = Number(result?.status) || 0;
    let message = String(result?.message || fallbackMessage || '').trim();
    if (!message) message = String(fallbackMessage || '');
    if (status === 429 && !/稍后|重试|频率|限流/.test(message)) {
        message += '（上游限流：请等 1～2 分钟再试；若同一个 Key 同时在跑语音识别和语音输出，两者共享同一份调用配额）';
    }
    return new ClientApiError(inferApiErrorCode(status, result?.payload || null, message), message, { status });
}

/* 对话网关：三协议请求构造与响应解析在 Go（/api/provider/chat）。页面只发语义请求。
   stream=true 时服务端回统一 SSE 帧 {type: delta|toolcall|done|error}，这里按帧累积并回调 onDelta，
   末帧 final 带整段结果（上游不支持流式时也只有这一帧）。返回与非流式同构的 {ok,status,payload}，
   所以页面侧的解析只需要读 payload.text / reasoning / toolCalls。 */
async function postProviderChat(body, timeoutMs, onDelta, signal) {
    const { inlineKey, ...wireBody } = body || {};
    // 空闲超时（与 core-config.js 的契约一致：多久没收到新数据算死，不是整请求上限）：
    // 计时器每读到一块就续期，长回复只要持续推进就不会被掐。外部中止（用户点停止）与
    // 内部超时合成到同一个 AbortController，但收尾必须分开 —— 超时是故障要报错，
    // 用户停止是正常收尾，混在一起就是「长回复静默消失」。
    const controller = (typeof AbortController === 'function') ? new AbortController() : null;
    let timedOut = false;
    let timer = null;
    const armIdleTimer = () => {
        if (!controller || !Number.isFinite(timeoutMs) || timeoutMs <= 0) return;
        if (timer) clearTimeout(timer);
        timer = setTimeout(() => {
            timedOut = true;
            try { controller.abort(); } catch (e) { /* 忽略 */ }
        }, timeoutMs);
    };
    const abortFromExternal = () => { try { controller && controller.abort(); } catch (e) { /* 忽略 */ } };
    if (controller && signal && typeof signal.addEventListener === 'function') {
        if (signal.aborted) abortFromExternal();
        else signal.addEventListener('abort', abortFromExternal, { once: true });
    }
    const cleanup = () => {
        if (timer) clearTimeout(timer);
        if (signal && typeof signal.removeEventListener === 'function') {
            signal.removeEventListener('abort', abortFromExternal);
        }
    };
    const init = {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(wireBody),
        signal: controller ? controller.signal : undefined,
    };
    try {
        armIdleTimer();   // 等响应头也算空闲：开思考时首字延迟经常超过普通对话的超时
        const response = await fetch('/api/provider/chat', init);
        const contentType = String(response.headers.get('content-type') || '');
        if (!response.ok || !/text\/event-stream/i.test(contentType)) {
            let payload = null;
            try { payload = await response.json(); } catch (e) { payload = null; }
            // 本机会话过期也是 401，但它不是服务商的 Key 问题：交给 session-guard 判定，
            // 否则会被 inferApiErrorCode 误报成「API Key 无效」。
            if (response.status === 401 && payload && payload.needLogin === true) {
                if (window.ElainaSession) window.ElainaSession.notify();
                return { ok: false, status: 401, rawText: JSON.stringify(payload), payload };
            }
            if (payload && payload.keyUnresolved === true) {
                const retryKey = String(body && body.inlineKey || '').trim();
                if (retryKey) {
                    // 换新请求重试前先拆掉本轮的计时器：否则外层的 timedOut 可能在内层
                    // 请求期间触发，把内层的真实错误改写成一次假的超时。
                    cleanup();
                    timedOut = false;
                    return await postProviderChat(Object.assign({}, body, { key: retryKey }), timeoutMs, onDelta, signal);
                }
            }
            if (!payload || typeof payload !== 'object') {
                return { ok: false, status: 0, rawText: '', payload: null };
            }
            return { ok: payload.ok === true, status: Number(payload.status) || 0, rawText: JSON.stringify(payload), payload };
        }
        if (!response.body || typeof response.body.getReader !== 'function') {
            throw new Error('响应没有可读流（该环境不支持流式）');
        }
        const reader = response.body.getReader();
        const decoder = new TextDecoder('utf-8');
        let buffer = '';
        let finalResult = null;
        let streamError = null;
        for (;;) {
            const { done, value } = await reader.read();
            if (done) break;
            armIdleTimer();   // 空闲续期：块间间隔才是"死"的判据，长回复持续推进不算超时
            buffer += decoder.decode(value, { stream: true });
            let index;
            while ((index = buffer.indexOf('\n')) >= 0) {
                let line = buffer.slice(0, index);
                buffer = buffer.slice(index + 1);
                if (line.endsWith('\r')) line = line.slice(0, -1);
                if (!line.startsWith('data:')) continue;
                let frame = null;
                try { frame = JSON.parse(line.slice(5).trim()); } catch (e) { frame = null; }
                if (!frame) continue;
                if (frame.type === 'text' || frame.type === 'reasoning') {
                    if (typeof onDelta === 'function') onDelta({ kind: frame.kind || frame.type, text: String(frame.text || '') });
                } else if (frame.type === 'error') {
                    streamError = frame;
                } else if (frame.type === 'done' && frame.final) {
                    finalResult = frame.final;
                }
            }
        }
        if (streamError) {
            return {
                ok: false,
                status: Number(streamError.status) || 0,
                rawText: String(streamError.message || ''),
                payload: { message: streamError.message, code: streamError.code, base_resp: { status_code: streamError.baseRespCode } }
            };
        }
        if (!finalResult) throw new Error('流式响应没有给出最终结果');
        // 组装成与非流式同构的 payload（text / reasoning / toolCalls / finishReason），交给 callChatAPI 统一解析。
        return { ok: true, status: 200, rawText: JSON.stringify(finalResult), payload: finalResult };
    } catch (error) {
        // 内部空闲超时是故障，不能以 AbortError 上抛 —— 上层按 error.name === 'AbortError'
        // 判定「用户点了停止」而静默吞掉（不落消息、不报错）。外部中止保持原样上抛。
        if (timedOut && !(signal && signal.aborted)) {
            const seconds = Math.round(Number(timeoutMs) / 1000);
            const message = '等待 ' + seconds + ' 秒没有收到新的回复内容，连接已按空闲超时断开（timeout）。';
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
        cleanup();
    }
}
