/* 模型列表：模型端点解析 / 列表拉取。 */
'use strict';

function modelsEndpointFor(baseUrl, apiFormat) {
    // 用户可能把完整的功能地址整条粘进来（chat/completions、responses、messages），先剥掉再拼。
    // 剥离规则与对话运行时同一份（core-chat.js 的 stripChatFunctionSuffix），否则会出现
    // "对话能通、获取模型 404"。
    const base = stripChatFunctionSuffix(baseUrl);
    if (!base) throw new Error('请先填写 API Base URL');
    if (/\/models$/i.test(base)) return base;
    // 版本段不猜：base 带 /v4 就查 /v4/models，只有 Anthropic 缺版本段时才补 /v1。
    if (apiFormat === 'anthropic' && !/\/v\d+$/i.test(base)) return base + '/v1/models';
    return base + '/models';
}

function parseModelList(payload) {
    const raw = Array.isArray(payload?.data) ? payload.data : [];
    const models = [];
    const names = {};
    for (const item of raw) {
        const id = typeof item === 'string' ? item : (item && typeof item === 'object' ? item.id : null);
        if (!id) continue;
        const text = String(id);
        models.push(text);
        if (item && typeof item === 'object' && typeof item.display_name === 'string') names[text] = item.display_name;
    }
    models.sort((a, b) => a.localeCompare(b));
    return { models, modelNames: normalizeModelNames(names) };
}

/* 端点规则必须留在前端：它得与对话地址同源（…/messages → …/models），而对话协议目前还在前端。
/* 端点规则必须留在前端：它得与对话地址同源（…/messages → …/models）。
   请求构造、认证头降级、响应解析与**失败原因判定**都在服务端（/api/provider/models）——
   APK 也就不用再各自实现一遍。措辞留在这里：服务端只回 code + 证据字段（url / snippet /
   hintedUrl / upstream），改文案不必动后端，也不必从字符串里反解析"该试哪个地址"。 */
async function fetchModelList(baseUrl, apiKey, apiFormat, { providerId = '', forceInline = false } = {}) {
    const endpoint = modelsEndpointFor(baseUrl, apiFormat);
    const result = await postProviderProxy('models', {
        endpoint,
        apiFormat: String(apiFormat || ''),
        ...providerKeyPayload(providerId ? 'provider:' + providerId : '', apiKey, forceInline)
    }, 20000);
    if (!result.ok) {
        throw new ClientApiError(
            inferApiErrorCode(Number(result.status) || 0, result.payload, String(result.message || '')),
            modelListFailureText(result.payload, String(result.message || '获取模型列表失败')),
            { status: Number(result.status) || 0 }
        );
    }
    const models = Array.isArray(result.payload?.models) ? result.payload.models : [];
    if (!models.length) throw new Error('接口未返回模型列表（data 为空），可能该服务不支持 /models');
    return { models, modelNames: normalizeModelNames(result.payload?.modelNames) };
}

/** 把服务端的失败码与证据拼成给用户看的排错文案（码 → 怎么办；证据 → 具体该试什么）。 */
function modelListFailureText(payload, fallback) {
    const code = String(payload?.code || '');
    const upstream = String(payload?.upstream || '').trim();
    const url = String(payload?.url || '').trim();
    const hinted = String(payload?.hintedUrl || '').trim();
    const snippet = String(payload?.snippet || '').trim();
    const withUpstream = (text) => (upstream ? text + '\n· 服务商原话：' + upstream : text);
    switch (code) {
        case 'MODELS_KEY_MISSING':
            return withUpstream('没有填写 API Key：这家服务商要求鉴权。'
                + '\n· 请在「API Key」里填入这家提供商的 Key（本地 Ollama / LM Studio 等无需 Key 的服务可留空）。');
        case 'MODELS_HTML_RESPONSE':
            return '接口返回的是网页（HTML），不是 API 响应'
                + (url ? '\n· 实际请求：' + url : '')
                + (hinted ? '\n· 多半是 Base URL 少了版本段，试试：' + hinted : '')
                + '\n  （OpenAI 兼容的 Base URL 惯例上就带 /v1，例如 https://api.deepseek.com/v1）';
        case 'MODELS_NOT_JSON':
            return '接口返回的不是有效 JSON'
                + (url ? '\n· 实际请求：' + url : '')
                + (snippet ? '\n· 原文开头：' + snippet : '');
        case 'MODELS_EMPTY_LIST':
            return '接口返回的 JSON 里没有模型列表（data 为空）'
                + (url ? '\n· 实际请求：' + url : '')
                + '\n· 如果这个服务确实有模型，可能是它的 /models 路径不同，或该账号下没有可用模型。';
        default:
            // 上游自己给了原因（码留空）或服务端没判出来：原样显示，不编。
            return withUpstream(fallback);
    }
}
// 不能只看 /models 列表（OpenAI 兼容的通常只回 id、没有模态字段，名字规则又会被中转别名骗）：两种判据 —— ① 名字规则（只作提示）② 探针请求（发一张 1×1 小图，结论缓存到设置）。

/** 缓存键：同一个 baseUrl + 模型名才算同一次结论，换了任一个都作废。 */
function modelVisionCacheKey(baseUrl, model) {
    return String(baseUrl || '').trim().replace(/\/+$/, '') + '|' + String(model || '').trim();
}

/** 设置里缓存的"主模型能否收图"结论：true / false / null（未测或已过期）。 */
function cachedModelImageVerdict() {
    const eff = activeChatSettings();
    const key = modelVisionCacheKey(eff.baseUrl, eff.model);
    if (!state.settings.chatModelVisionKey || state.settings.chatModelVisionKey !== key) return null;
    if (state.settings.chatModelVision === true) return true;
    if (state.settings.chatModelVision === false) return false;
    return null;
}

function rememberModelImageVerdict(verdict, baseUrl, model) {
    state.settings.chatModelVision = verdict === true ? true : (verdict === false ? false : null);
    state.settings.chatModelVisionKey = verdict === null ? '' : modelVisionCacheKey(baseUrl, model);
    try { persistSettings(); } catch (e) { /* 缓存写不进不该挡住任何主流程 */ }
}
