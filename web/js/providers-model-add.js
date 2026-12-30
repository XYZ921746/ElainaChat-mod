/* 添加模型向导：类型 → 服务商 → 连接三步，协议自动识别（只查 GET /models，
 * 不发计费请求），以及模型列表拉取。 */
'use strict';

// ---- 对话协议自动识别 ----
// 协议自动识别
// 用户只填地址 / Key / 模型，协议由探测结果决定：
//   对话类只查 GET /models（不计费）；TTS/ASR 按地址域名即时识别（未知地址回落通用协议）；
//   嵌入/重排序只有一种协议，无需检测。

// 对话类协议探测 —— **只发 GET /models，不发任何对话请求**。
// 为什么不用"发一条 1 token 试试"：那是真调用，按 token 计费。探测是自动触发的（改地址就重跑），
// 用户不该为此付费，也不该在账单上看到莫名其妙的消耗。列表接口是免费的，足够区分协议。
//
// 判定依据是"哪个协议能取到模型列表"：
//   OpenAI 系（compatible / responses）→ GET {base}/models，Bearer 认证；
//   Anthropic → GET {base}/v1/models，x-api-key 认证（也接受 Bearer，中转常见）。
// 返回 200 且有非空 data[] 才算命中；401/403 记为"端点存在但 Key 被拒"（不立即定案，
// 因为先鉴权后路由的网关对任何路径都回 401）；404 与网络失败算端点不存在。
// 两家都取不到时按常见度取证据（OpenAI 兼容优先）。
// model 参数保留只为兼容调用方签名：列表接口不需要模型名，探测也不发对话请求。
async function detectChatProtocolForCreate(baseUrl, apiKey) {
    // 用户可能把整条端点粘进来（…/v4/chat/completions）：先剥掉功能段再拼候选。
    const base = stripChatFunctionSuffix(baseUrl);
    if (!base) return null;
    const key = String(apiKey || '').trim();
    const bearer = key ? { Authorization: 'Bearer ' + key } : {};
    // Anthropic 的候选地址与运行时同一条规则：带版本段拼 /models；不带则先试 /v1/models。
    // 版本段不猜 —— /v4 就查 /v4/models。
    const anthropicUrls = /\/v\d+$/i.test(base)
        ? [base + '/models']
        : [base + '/v1/models', base + '/models'];
    const candidates = [
        { id: 'openai-compatible', label: 'OpenAI 兼容', urls: [base + '/models'], headers: bearer },
        ...anthropicUrls.map((url) => ({
            id: 'anthropic', label: 'Anthropic Claude', urls: [url],
            headers: { 'x-api-key': key, ...bearer, 'anthropic-version': '2023-06-01' },
        })),
    ];
    let evidence = null;
    for (const c of candidates) {
        for (const url of c.urls) {
            try {
                const result = await getJsonFromDevice(url, c.headers, 15000);
                const parsed = result.ok ? parseModelList(result.payload) : { models: [], modelNames: {} };
                // 有模型列表 = 这个协议对。空列表不算命中（有些网关对任何路径都回 200 + 空 data）。
                if (parsed.models.length) {
                    return { id: c.id, label: c.label, keyOk: true, models: parsed.models, modelNames: parsed.modelNames };
                }
                if (result.ok) {
                    if (!evidence) evidence = { id: c.id, label: c.label, keyOk: false, reason: 'empty' };
                    continue;
                }
                if (result.status === 401 || result.status === 403) {
                    // 端点存在但 Key 被拒。不立即定案：先鉴权后路由的网关对任何路径都回 401，
                    // 让更靠前的候选（OpenAI 兼容）先有机会给出更强的证据。
                    if (!evidence) evidence = { id: c.id, label: c.label, keyOk: false, reason: 'auth' };
                    continue;
                }
                if (result.status === 400 || result.status === 405 || result.status === 422 || result.status === 429) {
                    if (!evidence) evidence = { id: c.id, label: c.label, keyOk: false, reason: 'rejected' };
                }
            } catch (e) { /* 换下一个地址 */ }
        }
    }
    return evidence;
}

// ---- 添加模型三步页 ----
// 添加模型：独立三步页
// 添加不经“新建提供商”弹窗：类型 → 服务商 → 连接，三步各自只问一件事；协议在第三步自动识别。
const MODEL_ADD_CHAT_PRESETS = [
    { id: 'deepseek', name: 'DeepSeek', url: 'https://api.deepseek.com/v1', model: 'deepseek-chat', models: ['deepseek-chat', 'deepseek-reasoner'], protocol: 'openai-compatible' },
    { id: 'silicon', name: '硅基流动', url: 'https://api.siliconflow.cn/v1', model: 'Qwen/Qwen2.5-72B-Instruct', models: ['Qwen/Qwen2.5-72B-Instruct', 'deepseek-ai/DeepSeek-V3'], protocol: 'openai-compatible' },
    { id: 'openai', name: 'OpenAI', url: 'https://api.openai.com/v1', model: 'gpt-4.1-mini', models: ['gpt-4.1', 'gpt-4.1-mini', 'o4-mini'], protocol: 'openai-compatible' },
    { id: 'anthropic', name: 'Anthropic', url: 'https://api.anthropic.com/v1', model: 'claude-sonnet-4-5', models: ['claude-sonnet-4-5', 'claude-haiku-4-5'], protocol: 'anthropic' },
    { id: 'gemini', name: 'Google Gemini', url: 'https://generativelanguage.googleapis.com/v1beta/openai', model: 'gemini-2.5-pro', models: ['gemini-2.5-pro', 'gemini-2.5-flash'], protocol: 'openai-compatible' },
    { id: 'qwen', name: '通义千问', url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', model: 'qwen-plus', models: ['qwen-plus', 'qwen-max', 'qwen-turbo'], protocol: 'openai-compatible' },
    { id: 'mimo', name: '小米 MiMo', url: 'https://api.xiaomimimo.com/v1', model: 'mimo-v2.5', models: ['mimo-v2.5'], protocol: 'openai-compatible' },
    { id: 'kimi', name: '月之暗面 Kimi', url: 'https://api.moonshot.cn/v1', model: 'kimi-k3.2-flash', models: ['kimi-k3.2-flash', 'kimi-k3.1-pro', 'kimi-k3', 'kimi-k2.6'], protocol: 'openai-compatible' },
    { id: 'zhipu', name: '智谱 GLM', url: 'https://open.bigmodel.cn/api/paas/v4', model: 'glm-5.4', models: ['glm-5.4', 'glm-5.3-flash', 'glm-5.2'], protocol: 'openai-compatible' },
    { id: 'minimax', name: 'MiniMax', url: 'https://api.minimax.cn/v1', model: 'MiniMax-M4', models: ['MiniMax-M4', 'MiniMax-M3.1-Flash', 'MiniMax-M3'], protocol: 'openai-compatible' },
    { id: 'doubao', name: '火山方舟（豆包）', url: 'https://ark.cn-beijing.volces.com/api/v3', model: 'doubao-seed-2-1-pro-260915', models: ['doubao-seed-2-1-pro-260915', 'doubao-seed-2-1-lite-260915', 'doubao-seed-2-2-turbo-261215', 'doubao-seed-evolving'], protocol: 'openai-compatible' },
    { id: 'hunyuan', name: '腾讯混元', url: 'https://tokenhub.tencentmaas.com/v1', model: 'hy3', models: ['hy3'], protocol: 'openai-compatible' },
    { id: 'qianfan', name: '百度千帆', url: 'https://qianfan.baidubce.com/v2', model: 'ernie-4.5-turbo-128k', models: ['ernie-4.5-turbo-128k', 'ernie-x1-turbo-32k'], protocol: 'openai-compatible' },
    { id: 'spark', name: '讯飞星火', url: 'https://spark-api-open.xf-yun.com/v1', model: '4.0Ultra', models: ['4.0Ultra', 'generalv3.5', 'generalv3', 'lite'], protocol: 'openai-compatible' },
    { id: 'xai', name: 'xAI Grok', url: 'https://api.x.ai/v1', model: 'grok-4', models: ['grok-4', 'grok-3-mini'], protocol: 'openai-compatible' },
    { id: 'mistral', name: 'Mistral', url: 'https://api.mistral.ai/v1', model: 'mistral-large-latest', models: ['mistral-large-latest', 'mistral-small-latest'], protocol: 'openai-compatible' },
    { id: 'groq', name: 'Groq', url: 'https://api.groq.com/openai/v1', model: 'llama-3.3-70b-versatile', models: ['llama-3.3-70b-versatile', 'openai/gpt-oss-120b'], protocol: 'openai-compatible' },
    { id: 'openrouter', name: 'OpenRouter', url: 'https://openrouter.ai/api/v1', model: 'openai/gpt-4o-mini', models: ['openai/gpt-4o-mini', 'openai/gpt-4o'], protocol: 'openai-compatible' }
];

let modelAddState = null;

function modelAddPresets(kind) {
    if (kind === 'chat') return MODEL_ADD_CHAT_PRESETS;
    if (kind === 'tts') {
        return TTS_PROTOCOL_PRESETS.map((p) => ({
            id: p.id,
            name: p.name,
            url: p.baseUrl || '',
            model: p.model || '',
            models: p.model ? [p.model] : [],
            protocol: p.protocol || p.id,
            fixed: !p.editableBaseUrl,
            hint: p.hint || ''
        }));
    }
    if (kind === 'asr') {
        return ASR_PROTOCOL_PRESETS.map((p) => ({
            id: p.id,
            name: p.name,
            url: p.baseUrl || '',
            model: p.model || '',
            models: p.model ? [p.model] : [],
            protocol: p.protocol || p.id,
            fixed: !p.editableBaseUrl,
            hint: p.hint || ''
        }));
    }
    if (kind === 'embedding') {
        return EMBEDDING_PROTOCOL_PRESETS.map((p) => ({
            id: p.id, name: p.name, url: p.baseUrl || '', model: p.model || '',
            models: p.model ? [p.model] : [], protocol: p.protocol || p.id, hint: p.hint || ''
        }));
    }
    return RERANK_PROTOCOL_PRESETS.map((p) => ({
        id: p.id, name: p.name, url: p.baseUrl || '', model: p.model || '',
        models: p.model ? [p.model] : [], protocol: p.protocol || p.id, hint: p.hint || ''
    }));
}

function modelAddKindAvatar(kind) {
    const meta = MODEL_SECTION_ENTRIES.find((entry) => entry.key === kind);
    return meta ? meta.name.slice(0, 1) : '＋';
}

function newModelAddState(kind) {
    return {
        step: kind ? 2 : 1,
        kind: kind || 'chat',
        presetId: '',
        name: '',
        url: '',
        key: '',
        model: '',
        models: [],
        modelNames: {},
        detected: null,
        fixed: false,
        presetProtocol: '',
        setDefault: true,
        returnView: 'overview',
        returnFilter: 'chat'
    };
}

function openModelAddPage(kind) {
    commitChatProviderDetail();
    commitTtsProviderDetail();
    commitAsrProviderDetail();
    commitSimpleProviderDetail('embedding');
    commitSimpleProviderDetail('rerank');
    modelAddState = newModelAddState(kind);
    modelAddState.returnView = modelSectionView;
    modelAddState.returnFilter = modelFilter;
    modelSectionView = 'add';
    modelFilter = 'chat';
    modelSectionPage = 'chat';
    document.getElementById('tab-model')?.classList.add('is-add');
    syncModelViewPanes();
    renderModelAddPage();
    const content = document.getElementById('settingsContent');
    if (content) content.scrollTop = 0;
}

function closeModelAddPage() {
    const returnView = modelAddState ? modelAddState.returnView : 'overview';
    const returnFilter = modelAddState ? modelAddState.returnFilter : 'chat';
    modelAddState = null;
    document.getElementById('tab-model')?.classList.remove('is-add');
    modelSectionView = returnView === 'providers' ? 'providers' : 'overview';
    modelFilter = returnFilter;
    modelSectionPage = returnFilter;
    renderModelPage();
    const content = document.getElementById('settingsContent');
    if (content) content.scrollTop = 0;
}

function renderModelAddSteps() {
    const step = modelAddState.step;
    const labels = ['类型', '服务商', '连接'];
    let html = '<div class="model-add-steps">';
    for (let i = 1; i <= 3; i += 1) {
        if (i > 1) html += '<span class="model-add-step-line"></span>';
        const state = step === i ? ' is-on' : (step > i ? ' is-done' : '');
        html += '<span class="model-add-step' + state + '">'
            + '<span class="model-add-step-num">' + (step > i ? '✓' : i) + '</span>'
            + labels[i - 1] + '</span>';
    }
    return html + '</div>';
}

function renderModelAddKind() {
    return '<div class="model-add-section-title"><b>这属于哪类模型？</b><span>选完只需填连接信息</span></div>'
        + '<div class="model-add-kind-grid">'
        + MODEL_SECTION_ENTRIES.map((entry) => '<button type="button" class="model-add-kind-card" data-ma-kind="' + entry.key + '">'
            + '<span class="model-add-kind-avatar">' + escapeHtml(modelAddKindAvatar(entry.key)) + '</span>'
            + '<b>' + escapeHtml(entry.name) + '</b><span>' + escapeHtml(entry.desc || '') + '</span></button>').join('')
        + '</div>';
}

function renderModelAddPreset() {
    const kind = modelAddState.kind;
    const meta = MODEL_SECTION_ENTRIES.find((entry) => entry.key === kind);
    const list = modelAddPresets(kind);
    return '<div class="model-add-section-title"><b>选择' + escapeHtml((meta && meta.name) || '') + '服务商</b><span>内置地址与默认模型，之后仍可修改</span></div>'
        + '<div class="model-add-preset-grid">'
        + list.map((p) => '<button type="button" class="model-add-preset" data-ma-preset="' + escapeHtml(p.id) + '">'
            + '<span class="model-add-preset-logo">' + escapeHtml(p.name.slice(0, 1).toUpperCase()) + '</span>'
            + '<span class="model-add-preset-copy"><b>' + escapeHtml(p.name) + '</b><span>'
            + escapeHtml((p.model || p.hint || p.url || '固定端点')) + '</span></span></button>').join('')
        + '<button type="button" class="model-add-preset is-custom" data-ma-custom>'
        + '<span class="model-add-preset-logo">＋</span>'
        + '<span class="model-add-preset-copy"><b>自定义地址</b><span>任何兼容接口，协议自动识别</span></span></button>'
        + '</div>'
        + '<div class="model-add-foot"><button type="button" class="btn-secondary text-xs" data-ma-back>← 上一步</button></div>';
}

function renderModelAddModelChips() {
    const s = modelAddState;
    const preset = modelAddPresets(s.kind).find((p) => p.id === s.presetId);
    const models = s.models.length ? s.models : (preset && preset.models ? preset.models : []);
    if (!models.length) {
        const hint = modelAddSupportsFetch()
            ? '点「获取模型」拉取候选，或在上面直接输入模型名。'
            : '选择上方预设，或直接输入模型名。';
        return '<div class="model-add-chip-row"><span class="model-add-hint">' + hint + '</span></div>';
    }
    // 服务商的 /models 可能上百条（中转站尤其常见）；chips 只展示前 60 个，
    // 其余仍保留在候选清单里，用户可以直接输入模型名，保存后也能在详情里筛选。
    const shown = models.slice(0, 60);
    const more = models.length > shown.length
        ? '<span class="model-add-hint">… 共 ' + models.length + ' 个，可直接输入模型名，保存后可在详情里筛选。</span>'
        : '';
    return '<div class="model-add-chip-row">'
        + shown.map((m) => '<button type="button" class="model-add-chip' + (m === s.model ? ' is-on' : '') + '" data-ma-model="' + escapeHtml(m) + '" title="' + escapeHtml(m) + '">'
            + (m === s.model ? '✓ ' : '') + escapeHtml(modelDisplayName(s, m)) + '</button>').join('')
        + more
        + '</div>';
}

/** 只替换候选 chips，不重渲染整张表单：探测/获取模型是异步的，重渲染会打断正在输入的字段。 */
function refreshModelAddChips() {
    const box = document.querySelector('#modelAddBody [data-ma-model-chips]');
    if (!box || !modelAddState) return;
    box.innerHTML = renderModelAddModelChips();
}

/** 添加页是否提供「获取模型」：对话/嵌入/重排序都走 OpenAI 兼容的 /models；TTS/ASR 是固定模型。 */
function modelAddSupportsFetch() {
    const s = modelAddState;
    return Boolean(s && !s.fixed && (s.kind === 'chat' || s.kind === 'embedding' || s.kind === 'rerank'));
}

function renderModelAddForm() {
    const s = modelAddState;
    const meta = MODEL_SECTION_ENTRIES.find((entry) => entry.key === s.kind);
    // 协议状态行：识别结果在保存前就亮出来 —— 探测一旦误判，用户在"保存并打开"之前就能看到并改地址，
    // 而不是存完才发现提供商被标成了别的协议（对话协议在详情页不可改，只能删了重加）。
    const protocolRow = (s.kind === 'chat' && !s.fixed)
        ? '<div class="model-add-field is-full"><label>协议</label>'
          + '<span class="model-add-hint" data-ma-protocol-status>填写地址后自动识别</span></div>'
        : '';
    const fetchButton = modelAddSupportsFetch()
        ? '<button type="button" class="btn-secondary text-xs" data-ma-fetch>获取模型</button>'
        : '';
    return '<div class="model-add-card">'
        + '<div class="model-add-form-grid">'
        + '<div class="model-add-field"><label>名称</label>'
        + '<input class="modal-input" data-ma-name value="' + escapeHtml(s.name) + '" placeholder="如：DeepSeek / 中转 A"></div>'
        + '<div class="model-add-field"><label>模型</label>'
        + '<input class="modal-input" data-ma-model-input value="' + escapeHtml(s.model) + '" placeholder="如：deepseek-chat"></div>'
        + '<div class="model-add-field is-full"><label>接口地址</label>'
        + '<input class="modal-input" data-ma-url autocomplete="off" value="' + escapeHtml(s.url) + '" placeholder="https://api.deepseek.com/v1" ' + (s.fixed ? 'disabled' : '') + '>'
        + '<span class="model-add-hint">' + (s.fixed ? '官方固定端点，无需填写地址。' : '带版本段（如 /v1）。') + '</span></div>'
        + '<div class="model-add-field is-full"><label>API Key</label>'
        + '<input class="modal-input secret-input" data-ma-key type="text" autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" value="' + escapeHtml(s.key) + '" placeholder="sk-...（只保存在本机）"></div>'
        + protocolRow
        + '</div>'
        + '<div class="model-add-field is-full">'
        + '<div class="model-add-field-head"><label>可用模型</label>' + fetchButton + '</div>'
        + '<div data-ma-model-chips>' + renderModelAddModelChips() + '</div>'
        + '</div>'
        + '<div class="model-add-foot">'
        + '<label class="model-add-check"><input type="checkbox" data-ma-default ' + (s.setDefault ? 'checked' : '') + '> 保存后设为「' + escapeHtml((meta && meta.name) || '') + '」默认</label>'
        + '<span class="model-add-spacer"></span>'
        + '<button type="button" class="btn-secondary text-xs" data-ma-back>← 上一步</button>'
        + '<button type="button" class="btn-primary text-xs" data-ma-submit>保存并打开</button>'
        + '</div></div>';
}

function renderModelAddPage() {
    const body = document.getElementById('modelAddBody');
    if (!body || !modelAddState) return;
    body.innerHTML = renderModelAddSteps()
        + (modelAddState.step === 1 ? renderModelAddKind()
            : modelAddState.step === 2 ? renderModelAddPreset()
                : renderModelAddForm());
    // 重渲染会重置状态行的文本，这里按当前 state 补写一次（探测还在途时显示"自动识别"占位）。
    updateModelAddProtocolStatus();
}

function applyModelAddPreset(presetId) {
    const s = modelAddState;
    if (!s) return;
    const preset = modelAddPresets(s.kind).find((p) => p.id === presetId);
    if (!preset) return;
    s.presetId = preset.id;
    s.name = preset.name;
    s.url = preset.url || '';
    s.model = preset.model || '';
    s.models = Array.isArray(preset.models) ? preset.models.slice() : [];
    s.modelNames = {};
    s.fixed = Boolean(preset.fixed);
    s.presetProtocol = preset.protocol || '';
    if (s.fixed) {
        s.detected = { id: preset.protocol, label: preset.name, keyOk: true };
    } else if (preset.protocol && s.kind === 'chat') {
        const format = CHAT_API_FORMATS[preset.protocol];
        s.detected = { id: preset.protocol, label: (format && format.label) || preset.protocol, keyOk: true };
    } else {
        s.detected = null;
    }
    s.step = 3;
    renderModelAddPage();
    if (!s.fixed) void runModelAddDetect();
}

function openModelAddCustom() {
    const s = modelAddState;
    if (!s) return;
    s.presetId = '';
    s.name = '';
    s.url = '';
    s.model = '';
    s.models = [];
    s.modelNames = {};
    s.fixed = false;
    s.presetProtocol = '';
    s.detected = null;
    s.step = 3;
    renderModelAddPage();
}

let modelAddDetectTimer = null;
// 探测是异步的：连续输入会叠出多个在途请求，只有最新一次的结果允许落状态，否则先慢后快会把判定闪回去。
let modelAddDetectSeq = 0;

/** 把识别结论写进表单的协议状态行（只改文本，不重渲染 —— 重渲染会打断正在输入的焦点）。 */
function updateModelAddProtocolStatus() {
    const s = modelAddState;
    const el = document.querySelector('#modelAddBody [data-ma-protocol-status]');
    if (!el || !s || s.kind !== 'chat' || s.fixed) return;
    if (!String(s.url || '').trim()) {
        el.textContent = '填写接口地址后自动识别';
        return;
    }
    if (s.detected) {
        const format = CHAT_API_FORMATS[s.detected.id];
        const suffix = s.detected.reason === 'auth' ? '（地址连通但 Key 被拒，保存后请检查 Key）'
            : s.detected.reason === 'empty' ? '（地址连通但没返回模型列表，可能是 Key 权限或地址不全）'
                : s.detected.reason === 'rejected' ? '（端点连通但请求被拒，请核对地址）'
                    : '';
        el.textContent = '识别为「' + ((format && format.label) || s.detected.label || s.detected.id) + '」' + suffix;
    } else {
        el.textContent = '未能识别，将按「OpenAI 兼容」保存';
    }
}

async function runModelAddDetect() {
    const s = modelAddState;
    if (!s || s.fixed) return;
    const runId = ++modelAddDetectSeq;
    const base = String(s.url || '').trim().replace(/\/+$/, '');
    if (!base) {
        s.detected = null;
        updateModelAddProtocolStatus();
        return;
    }
    if (s.kind === 'chat') {
        // 探测只查模型列表，不需要模型名 —— 填完地址就能识别，用户不必先想好用哪个模型。
        const hit = await detectChatProtocolForCreate(base, s.key);
        if (runId !== modelAddDetectSeq || modelAddState !== s) return;   // 已有更新的输入在探测：这轮结果作废
        if (hit) {
            s.detected = { id: hit.id, label: hit.label, keyOk: hit.keyOk, reason: hit.reason };
            // 探测命中的就是 /models 的返回：直接拿来当候选，用户不必先保存再点一次「获取模型」。
            if (Array.isArray(hit.models) && hit.models.length) {
                s.models = hit.models.slice();
                s.modelNames = normalizeModelNames(hit.modelNames);
                refreshModelAddChips();
            }
        } else if (s.presetProtocol && CHAT_API_FORMATS[s.presetProtocol]) {
            s.detected = { id: s.presetProtocol, label: CHAT_API_FORMATS[s.presetProtocol].label, keyOk: false };
        } else {
            s.detected = null;
        }
        updateModelAddProtocolStatus();
    } else if (s.kind === 'tts') {
        const id = detectTtsProtocolByHost(base);
        const hit = TTS_PROTOCOL_PRESETS.find((p) => p.id === id);
        s.detected = { id, label: (hit && hit.name) || id, keyOk: true };
    } else if (s.kind === 'asr') {
        const id = detectAsrProtocolByHost(base);
        const hit = ASR_PROTOCOL_PRESETS.find((p) => p.id === id);
        s.detected = { id, label: (hit && hit.name) || id, keyOk: true };
    } else if (s.kind === 'embedding') {
        s.detected = { id: 'openai-compatible', label: 'OpenAI 兼容 /embeddings', keyOk: true };
    } else {
        s.detected = { id: 'rerank', label: '通用 /rerank', keyOk: true };
    }
}

function modelAddInput(attr, value, rerenderDetect) {
    const s = modelAddState;
    if (!s) return;
    if (attr === 'name') s.name = value;
    else if (attr === 'model') s.model = value;
    else if (attr === 'url') s.url = value;
    else if (attr === 'key') s.key = value;
    if (rerenderDetect) {
        clearTimeout(modelAddDetectTimer);
        modelAddDetectTimer = setTimeout(() => { void runModelAddDetect(); }, 420);
    }
}

async function createModelFromAdd() {
    const s = modelAddState;
    if (!s) return;
    if (!String(s.name || '').trim()) { showToast('请填写名称', { kind: 'warn' }); return; }
    if (!s.fixed && !String(s.url || '').trim()) { showToast('请填写接口地址', { kind: 'warn' }); return; }
    if (!String(s.model || '').trim()) { showToast('请填写模型名', { kind: 'warn' }); return; }
    let protocol = s.detected && s.detected.id ? s.detected.id : s.presetProtocol;
    if (!protocol && s.kind !== 'embedding' && s.kind !== 'rerank') {
        if (!s.fixed) await runModelAddDetect();
        protocol = (s.detected && s.detected.id) || s.presetProtocol;
    }
    if (!protocol && s.kind === 'chat') protocol = 'openai-compatible';
    if (!protocol && s.kind !== 'embedding' && s.kind !== 'rerank') {
        showToast('还没有识别出协议，请检查地址或模型名', { kind: 'warn' });
        return;
    }
    const initial = {
        name: s.name.trim(),
        baseUrl: s.url.trim(),
        apiKey: s.key.trim(),
        model: s.model.trim(),
        models: Array.isArray(s.models) ? s.models.slice() : [],
        modelNames: normalizeModelNames(s.modelNames)
    };
    // 选过预设时保留预设 id，详情页才能显示对应服务商的默认音色/提示；
    // 用户手动改了协议地址时仍以实际识别出的协议为准。
    const pickedPreset = s.presetId ? modelAddPresets(s.kind).find((p) => p.id === s.presetId) : null;
    const presetKey = pickedPreset && (pickedPreset.protocol || pickedPreset.id) === protocol ? s.presetId : protocol;
    if (s.kind === 'chat') addChatProvider(protocol, initial);
    else if (s.kind === 'tts') addTtsProviderFromPreset(presetKey, initial);
    else if (s.kind === 'asr') addAsrProviderFromPreset(presetKey, initial);
    else addSimpleProvider(s.kind, initial);

    const newId = s.kind === 'chat' ? chatProviderEditingId
        : s.kind === 'tts' ? ttsProviderEditingId
            : s.kind === 'asr' ? asrProviderEditingId
                : s.kind === 'embedding' ? embeddingProviderEditingId : rerankProviderEditingId;
    if (newId && s.setDefault) {
        const settings = state.settings;
        if (s.kind === 'chat') {
            settings.defaultChatModel = { providerId: newId, model: String(s.model || '').trim() };
            renderChatBindings();
        } else if (s.kind === 'tts') settings.defaultTtsProviderId = newId;
        else if (s.kind === 'asr') settings.defaultAsrProviderId = newId;
        else if (s.kind === 'embedding') settings.defaultEmbeddingProviderId = newId;
        else settings.defaultRerankProviderId = newId;
        void saveSettings({ silent: true });
    }
    modelAddState = null;
    document.getElementById('tab-model')?.classList.remove('is-add');
    modelSectionView = 'providers';
    modelFilter = s.kind;
    modelSectionPage = s.kind;
    renderModelPage();
    const content = document.getElementById('settingsContent');
    if (content) content.scrollTop = 0;
    showToast('已添加「' + initial.name + '」', { kind: 'ok' });
}

/** 拉取模型列表失败的统一文案：保留上游原因，网络失败再说明中转这一层。 */
function modelFetchFailureText(err) {
    const detail = String(err?.message || err);
    const isNetwork = /Failed to fetch|NetworkError|Load failed/i.test(detail);
    return '获取模型列表失败：' + detail
        + (isNetwork ? '\n\n（浏览器直连被跨域拦截且本机中转不可用）' : '')
        + '\n\n拉不到列表也可以手动输入模型名。';
}

/** 添加供应商页的「获取模型」：不必先保存，拉到候选直接点选。 */
async function fetchModelAddModels() {
    const s = modelAddState;
    if (!s) return;
    const urlEl = document.querySelector('#modelAddBody [data-ma-url]');
    const keyEl = document.querySelector('#modelAddBody [data-ma-key]');
    const url = String((urlEl && urlEl.value) || s.url || '').trim();
    const key = String((keyEl && keyEl.value) || s.key || '').trim();
    s.url = url;
    s.key = key;
    const btn = document.querySelector('#modelAddBody [data-ma-fetch]');
    const old = btn ? btn.textContent : '';
    if (btn) { btn.disabled = true; btn.textContent = '⏳ 获取中…'; }
    try {
        if (!url) throw new Error('请先填写接口地址');
        // 对话类沿用探测出的协议（Anthropic 要换认证头）；嵌入/重排序只有 OpenAI 兼容一种。
        const protocol = s.kind === 'chat'
            ? ((s.detected && s.detected.id) || s.presetProtocol || 'openai-compatible')
            : 'openai-compatible';
        const { models, modelNames } = await fetchModelList(url, key, protocol, { forceInline: true });
        if (modelAddState !== s) return;   // 用户已离开添加页：结果作废，别写到空状态上
        if (!models.length) throw new Error('接口未返回模型列表（data 为空），可能该服务不支持 /models');
        s.models = models;
        s.modelNames = modelNames;
        if (!String(s.model || '').trim()) {
            s.model = models[0];
            const modelEl = document.querySelector('#modelAddBody [data-ma-model-input]');
            if (modelEl) modelEl.value = s.model;
        }
        refreshModelAddChips();
        showToast('已获取 ' + models.length + ' 个模型', { kind: 'ok' });
    } catch (err) {
        if (modelAddState === s) showCustomAlert(modelFetchFailureText(err), '获取模型');
    } finally {
        if (btn) { btn.disabled = false; btn.textContent = old; }
    }
}
