// 对话 API：错误归一化与错误文案（ClientApiError / 错误码反推 / getClientErrorPresentation）、
// 端点剥离（stripChatFunctionSuffix，模型列表与对话地址同源规则）、提供商卡到请求 settings 的映射、
// 思考档位词汇（THINKING_EFFORTS，供设置页与输入框共用）。
// 协议构造、思考参数映射、错误分类的最终判定都在服务端（internal/relay），这里只做呈现与本地兜底。
'use strict';

class ClientApiError extends Error {
    constructor(code, message, options = {}) {
        super(message);
        this.name = 'ClientApiError';
        this.code = code || 'UNKNOWN_ERROR';
        this.status = Number(options.status || 0);
        this.retryable = Boolean(options.retryable);
        // 本次请求是否真的带了图片，只用来决定报错时要不要提"图片转述"——无条件提会误导没发图的用户。
        this.imageHint = Boolean(options.imageHint);
    }
}

function getApiErrorText(payload, rawText = '') {
    return [
        payload?.message,
        typeof payload?.error === 'string' ? payload.error : payload?.error?.message,
        payload?.error?.code,
        payload?.code,
        payload?.base_resp?.status_msg,
        payload?.base_resp?.status_code,
        // FastAPI 系网关把错误套在 detail 里（自建中转站大量如此）
        typeof payload?.detail === 'string' ? payload.detail : payload?.detail?.error?.message,
        payload?.detail?.error?.code,
        rawText
    ].filter(Boolean).join(' ');
}

function inferApiErrorCode(status, payload, rawText = '') {
    const explicitCode = String(payload?.code || '').trim();
    if (explicitCode) return explicitCode;
    // keyRef 查不到凭据是「这家提供商没有 Key」的可重试形态：服务端用 409 + 该布尔标记，
    // 页面若没有 inline Key 可重试，就只剩这条文案；不归到 APP_KEY_MISSING 会落进「请求失败」。
    if (payload?.keyUnresolved === true) return 'APP_KEY_MISSING';
    // 两个字段名都认：网关信封（server/internal/relay/chat.go 的 writeChatUpstreamFailure）用驼峰
    // baseRespCode，直连服务商拿到的原样响应是下划线 base_resp.status_code。只认后者时，MiniMax
    // 的业务码会落到下面的 status>=500，把「额度耗尽 / Key 失效」报成「服务暂时不可用」。
    const providerStatus = Number(payload?.baseRespCode || payload?.base_resp?.status_code || 0);
    const text = getApiErrorText(payload, rawText).toLowerCase();
    // 「模型名不在这个服务上」是自建中转 / 新服务商最高频的问题：不单独给码的话它会落进 UNKNOWN_ERROR，用户只看到"请求失败"，无从下手。
    if (/model_not_found|model.{0,24}not.{0,12}(available|exist|found)|no such model|invalid model/.test(text)) return 'MODEL_NOT_FOUND';
    if (status === 401 || providerStatus === 1004 || /invalid.?api.?key|api.?key.?invalid|key.{0,8}(invalid|expired)|unauthori[sz]ed|authentication/.test(text)) return 'APP_KEY_INVALID';
    if (status === 402 || providerStatus === 1008 || /token[ _-]?plan|quota|insufficient|balance|credit|billing|payment|limit.?exceed|resource.?exhaust/.test(text)) return 'MINIMAX_QUOTA_EXHAUSTED';
    if (status === 429 || providerStatus === 1002 || /rate.?limit|too many requests|请求过于频繁/.test(text)) return 'RATE_LIMITED';
    if (status >= 500) return 'UPSTREAM_UNAVAILABLE';
    if (status === 400) return 'BAD_REQUEST';
    return 'REQUEST_FAILED';
}

function toClientApiError(error) {
    if (error instanceof ClientApiError) return error;
    const message = String(error?.message || error || '').trim();
    const lower = message.toLowerCase();
    if (error?.name === 'AbortError' || /timeout|timed out|请求超时/.test(lower)) {
        return new ClientApiError('REQUEST_TIMEOUT', message, { retryable: true });
    }
    if (error instanceof TypeError || /failed to fetch|networkerror|network request failed/.test(lower)) {
        return new ClientApiError('NETWORK_ERROR', message, { retryable: true });
    }
    if (/请先.*key|未.*key|key.*为空/.test(lower)) return new ClientApiError('APP_KEY_MISSING', message);
    const inferred = inferApiErrorCode(Number(error?.status || 0), null, message);
    return new ClientApiError(inferred === 'REQUEST_FAILED' ? 'UNKNOWN_ERROR' : inferred, message, { status: error?.status });
}

function getClientErrorPresentation(error) {
    const apiError = toClientApiError(error);
    switch (apiError.code) {
        case 'APP_KEY_MISSING': {
            const detail = String(apiError.message || '').trim();
            // keyUnresolved 的原始文案是给「页面刚填、密钥表防抖未落盘」准备的；页面没有 inline Key 时
            // 它只会出现在「这家根本没配」的场景，照抄会让人去查同步而不是去填 Key。
            const message = /还没同步到服务端/.test(detail)
                ? '这家提供商还没有填 API Key：到 设置 → 模型 → 我的模型 里打开它填写，再重试。'
                : (detail || '请先在设置中填写对应服务商的 API Key。');
            return { title: '需要填写 Key', message };
        }
        case 'DEFAULT_MODEL_NOT_SET':
            return { title: '还没选默认模型', message: apiError.message || '已配置的模型还没有被设为默认：到 设置 → 模型 → 总览 选择默认对话模型。' };
        case 'NO_CHAT_PROVIDER':
            return { title: '还没有对话模型', message: apiError.message || '先在 设置 → 模型 里添加提供商并配置 Key，再设为默认。' };        case 'APP_BAD_URL':
            return { title: '接口地址有问题', message: apiError.message || '请先在设置中填写可用的 API Base URL（https:// 开头）。' };
        case 'MISSING_CONFIG':
            return { title: '还差一项设置', message: apiError.message || '请先在设置里把这家服务必需的项填完。' };
        case 'MISSING_INPUT':
            return { title: '内容为空', message: apiError.message || '这次请求没有可处理的内容，请先输入要发送的文本。' };
        case 'UNSUPPORTED_FORMAT': {
            const detail = String(apiError.message || '').trim();
            return {
                title: '这个服务不支持',
                message: detail || '当前选择的协议或模型形态应用调不了，请换一个。'
            };
        }
        case 'UPSTREAM_EMPTY_RESULT': {
            const detail = String(apiError.message || '').trim();
            return {
                title: '服务商返回了空结果',
                message: (detail ? detail + '\n\n' : '')
                    + '上游回了成功状态，但内容为空（空音频 / 空向量 / 空结果）。'
                    + '\n· 换个模型名或音色再试一次；'
                    + '\n· 仍为空时多半是该模型在当前账号下不可用，去服务商控制台确认。'
            };
        }
        case 'APP_KEY_INVALID':
            return { title: 'Key 无效', message: '当前 Key 错误或已失效，请在设置中更换新的 Key。' };
        case 'MINIMAX_QUOTA_EXHAUSTED':
            return { title: '服务额度已耗尽', message: '当前服务商账号余额或额度不足，请登录服务商控制台检查。' };
        case 'RATE_LIMITED':
        case 'UPSTREAM_RATE_LIMITED':
            return { title: '请求过于频繁', message: '请求过于频繁，请稍后再试。' };
        case 'NETWORK_ERROR':
            return {
                title: '网络连接失败',
                message: '请求没能发出去。Web 版最常见的原因是服务商没有返回 CORS 响应头 —— '
                    + '浏览器会直接丢掉响应，报错就是一句 "Failed to fetch"，看不出真实原因。'
                    + '\n\n· 用 启动.bat 启动、再从它打出的地址打开（默认 http://127.0.0.1:3999）：会自动走本机中转，可绕开这个限制；'
                    + '\n· 直接双击 index.html 打开时不走中转；'
                    + '\n· 也请确认地址没写错、电脑能上网。'
            };
        case 'LOCAL_SERVER_UNAUTHORIZED':
            return {
                title: '本机服务需要重新登录',
                message: '本机服务的登录状态已失效（服务重启后会话会清空，不一定是真的过期）。'
                    + '\n\n点确定会跳到登录页，重新输入访问密码即可。'
                    + '\n\n本机（127.0.0.1）访问通常是免密的；如果你确实是在本机操作却看到这条，'
                    + '说明这个 401 来自别处 —— 请把完整报错发出来。'
            };
        case 'MODEL_NOT_FOUND': {
            const detail = String(apiError.message || '').trim();
            return {
                title: '模型名不可用',
                message: '地址和 Key 都是通的，但这个服务商没有你要的模型。'
                    + (detail ? '\n\n接口返回：' + detail.slice(0, 200) : '')
                    + '\n\n点「获取模型」从列表里挑一个，或按服务商文档填写正确的模型名。'
            };
        }
        case 'REQUEST_TIMEOUT':
            return {
                title: '模型响应超时',
                message: (apiError.message ? apiError.message + '\n\n' : '')
                    + '等待太久没有收到模型数据，连接已自动断开。常见原因与对策：'
                    + '\n· 网络不稳或服务商繁忙：稍等片刻再发一次通常就好；'
                    + '\n· 开了思考的模型（尤其高强度）首字可能要等一两分钟，连续超时可先关思考或换更快的模型；'
                    + '\n· 换一个服务商地址（中转站拥堵时最容易这样）。'
            };
        case 'BAD_REQUEST': {
            const detail = String(apiError.message || '').trim();
            // 只有"本次真的带了图片"或"服务商的话本身就在说图片"才提图片原因：无条件拼上去会让任何 400 都甩一句"图片转述常见原因"，用户会来问"我没发图片为什么会这样"。
            const imageRelated = apiError.imageHint === true || /image|vision|multimodal|多模态|图片/i.test(detail);
            // 中转站（new-api 系）按模型名后缀替我们决定要不要开 Claude 的扩展思考：名字里带 -thinking 就会开，而扩展思考的预算要求 max_tokens 更大；提示必须说清"后缀是干什么的、不想要就删掉"。
            const thinkingBudgetIssue = /max_tokens/i.test(detail) && /thinking/i.test(detail);
            let hint;
            if (thinkingBudgetIssue) {
                hint = '\n\n这条报错来自模型名里的 -thinking 后缀：中转站看到它就会开启 Claude 的扩展思考，'
                    + '而扩展思考的预算要求 max_tokens 更大（应用已自动抬高到安全值，若仍报错说明该中转站限制更严）。'
                    + '\n· 不想要思考：把模型名里的 -thinking 去掉，例如 claude-sonnet-4-5-thinking → claude-sonnet-4-5；'
                    + '\n· 想要思考：可以用 -thinking-<数字> 指定预算，但数字越大越慢、也越贵。';
            } else if (imageRelated) {
                hint = '\n\n图片转述常见原因：视觉模型名不对、图片过大、或该模型不支持图片。请检查 设置 → 模型 → 对话模型 → 图片转述 的模型名，或换用 Qwen-VL 等支持图片的模型。';
            } else {
                hint = '\n\n常见原因：服务商对请求格式有额外要求（例如只接受一条 system 消息）、模型名与接口不匹配、'
                    + '或该模型不支持当前参数。上面「服务商返回」那行通常已经写明了真正的原因。';
            }
            return {
                title: '请求内容有误',
                message: '本次请求内容有误（HTTP 400）。'
                    + (detail ? '\n\n服务商返回：' + detail.slice(0, 200) : '')
                    + hint
            };
        }
        case 'IMAGE_UNSUPPORTED':
            return {
                title: '当前模型不能看图',
                message: '图片没有发送给模型：当前对话模型不支持图片输入。\n'
                    + '\n· 换用支持图片的对话模型（如 Qwen-VL / GLM-4V / GPT-4o 等）；'
                    + '\n· 或在 设置 → 模型 → 图片转述 里配置一个视觉模型，由它先看图。'
            };
        case 'EMPTY_MODEL_OUTPUT':
            return { title: '模型未生成回复', message: apiError.message || '模型返回了空内容或仅返回思考内容，请重试。' };
        case 'SERVER_MISCONFIGURED':
        case 'UPSTREAM_KEY_INVALID':
        case 'UPSTREAM_UNAVAILABLE': {
            const detail = String(apiError.message || '').trim();
            return {
                title: '服务暂时不可用',
                message: '服务商接口暂时不可用，请检查 Base URL、模型名和账号状态。'
                    + (detail ? '\n\n接口返回：' + detail.slice(0, 200) : '')
            };
        }
        default:
            return { title: '请求失败', message: apiError.message || '请求服务商失败，请检查设置后重试。' };
    }
}

function showClientApiError(error) {
    const presentation = getClientErrorPresentation(error);
    // 本机登录态失效：文案说"点确定会跳登录页"就必须真的跳，否则用户按提示刷新还是撞同一个 401；其它错误维持"只提示、不跳转"。
    if (error && error.code === 'LOCAL_SERVER_UNAUTHORIZED') {
        showCustomAlert(presentation.message, presentation.title).then(() => {
            // 走统一入口：它会把当前页带进 next，登录后回到用户原来那一屏。
            if (window.ElainaSession) window.ElainaSession.goToLogin();
            else { try { location.href = '/login'; } catch { /* 忽略 */ } }
        });
        return;
    }
    showCustomAlert(presentation.message, presentation.title);
}

// 从用户填的地址里剥掉"功能段"，只留 base：很多人会把整条端点粘进来
// （…/v4/chat/completions、…/v1/responses、…/v1/messages），而拼接方各自只该管"在 base 后面加什么"。
// 版本段一律不猜、不改写：base 里写 /v4 就按 /v4 拼，网关用什么版本由用户和服务商决定。
const CHAT_FUNCTION_SUFFIX_RE = /\/(?:chat\/completions|completions|responses|messages)$/i;
function stripChatFunctionSuffix(baseUrl) {
    return String(baseUrl || '').trim().replace(/\/+$/, '').replace(CHAT_FUNCTION_SUFFIX_RE, '');
}

// 多提供商对话模型（配置见 settings.chatProviders，UI 在设置页「模型」分栏）

function chatProviderById(id) {
    const list = Array.isArray(state.settings.chatProviders) ? state.settings.chatProviders : [];
    return list.find(p => p && p.id === id) || null;
}

function normalizeModelNames(source) {
    const out = {};
    if (!source || typeof source !== 'object' || Array.isArray(source)) return out;
    for (const [id, name] of Object.entries(source)) {
        const key = String(id || '').trim();
        const text = typeof name === 'string' ? name.trim() : '';
        if (key && text && text !== key) out[key] = text;
    }
    return out;
}

// 显示名只作用于界面文本；存储与请求里的模型名始终是上游 id，避免别名被当 model 发给服务商。
function modelDisplayName(provider, model) {
    const id = String(model == null ? '' : model);
    if (!provider || !provider.modelNames || typeof provider.modelNames !== 'object' || Array.isArray(provider.modelNames)) return id;
    const name = provider.modelNames[id];
    return typeof name === 'string' && name.trim() ? name.trim() : id;
}

/** 一张卡映射成请求 settings；model 由**调用方给的对**决定（一张卡可勾选多个模型）。 */
function chatProviderToSettings(prov, model) {
    const s = state.settings;
    const keys = (s.chatProviderKeys && typeof s.chatProviderKeys === 'object') ? s.chatProviderKeys : {};
    const sampling = modelSamplingOverride(prov, model);
    const thinkingEffort = modelThinkingEffort(prov, model);
    return {
        ...s,
        // providerId 供对话网关按 keyRef 取凭据（Web 端请求体不再带 Key）。
        providerId: String(prov.id || ''),
        apiFormat: CHAT_API_FORMATS[prov.apiFormat] ? prov.apiFormat : (s.apiFormat || 'openai-compatible'),
        baseUrl: String(prov.baseUrl || '').trim() || s.baseUrl,
        model: String(model || '').trim() || String(prov.model || '').trim() || s.model,
        apiKey: String(keys[prov.id] || ''),
        // 模型级覆盖随请求 settings 一起走：采样与思考强度只认这一份，回退链逐项调用本函数时各自拿到自己的参数。
        ...(sampling ? { modelSampling: sampling } : {}),
        ...(thinkingEffort ? { modelThinkingEffort: thinkingEffort } : {})
    };
}

/** 模型级参数表按（提供商, 模型）精确取；参数页只给已勾选的模型写入，这里不做模糊匹配。 */
function modelSettingsEntry(prov, model) {
    const table = prov && prov.modelSettings;
    if (!table || typeof table !== 'object') return null;
    return table[String(model || '').trim()] || null;
}

function modelSamplingOverride(prov, model) {
    const entry = modelSettingsEntry(prov, model);
    return entry && entry.sampling && entry.sampling.enabled === true ? entry.sampling : null;
}

function modelThinkingEffort(prov, model) {
    const entry = modelSettingsEntry(prov, model);
    return entry && THINKING_EFFORTS.includes(entry.thinkingEffort) ? entry.thinkingEffort : '';
}

/** 图片转述覆盖：null = 没设置（跟随全局）；空对 = 明确不使用；有效对 = 用这一对。 */
function modelVisionPairOverride(prov, model) {
    const entry = modelSettingsEntry(prov, model);
    if (!entry || !Object.prototype.hasOwnProperty.call(entry, 'visionModelPair')) return null;
    return entry.visionModelPair;
}

/** 「提供商×模型」对的合法性：卡在、模型在其勾选列表里。 */
function validChatModelPair(pair) {
    const pid = String(pair && pair.providerId || '');
    const model = String(pair && pair.model || '').trim();
    if (!pid || !model) return null;
    const prov = chatProviderById(pid);
    if (!prov) return null;
    const selected = Array.isArray(prov.selectedModels) ? prov.selectedModels : [];
    // 模型不在勾选列表也放行（手填别名场景），只要卡存在 —— 勾选列表只约束 UI 呈现。
    return { providerId: pid, model };
}

// 默认模型对应的请求 settings，callChatAPI 的 settings 缺省值就是它 —— 主聊天、记忆摘要、用户印象、翻译、Agent 因此全部自动跟随「默认模型」；对失效时回落整份 state.settings，保证"永远拿得到一套可用凭据"。
function activeChatSettings() {
    const s = state.settings;
    const pair = validChatModelPair(s.defaultChatModel);
    if (!pair) return s;
    return chatProviderToSettings(chatProviderById(pair.providerId), pair.model);
}

// 会话级模型覆盖：「当前会话设定」里给这段对话指定的模型，经同一套合法性校验映射成请求 settings；
//   未设置或对已失效（提供商被删等）返回 null —— 调用方回落默认模型。
function conversationChatSettings(conv) {
    if (!conv || !conv.modelPair) return null;
    const pair = validChatModelPair(conv.modelPair);
    if (!pair) return null;
    return chatProviderToSettings(chatProviderById(pair.providerId), pair.model);
}

/** 当前对话实际生效的请求 settings：会话覆盖优先，否则默认模型；显式传 settings 的调用方不需要它。 */
function effectiveChatSettings() {
    const conv = (typeof getCurrentConversation === 'function') ? getCurrentConversation() : null;
    return conversationChatSettings(conv) || activeChatSettings();
}

// 记忆整理（记忆摘要/日记）用的请求 settings：「对话优化」里指定了整理模型且对仍有效时用它；
//   未指定或对已失效回落默认模型 —— 整理请求不该因为一个被删掉的提供商而失败。
function memoryChatSettings() {
    const s = state.settings;
    const pair = validChatModelPair(s.memoryModelPair);
    if (!pair) return activeChatSettings();
    return chatProviderToSettings(chatProviderById(pair.providerId), pair.model);
}

// 页面不持有已保存的 Key 原文：只存「哪些 keyRef 有凭据」的存在表（/api/secrets/status）。
// 只有用户本次会话刚输入、还没提交的草稿才留在 state（明文只存在于用户刚输入的这一小段）。
const secretPresenceRefs = new Set();
// 存在表没读到（网络 / 服务端异常）时为 true：此时「不知道有没有 Key」。
// 不能把它当成「没有」——那会让已配置的 TTS / ASR / 嵌入 / 视觉全部误报「请先填 Key」，
// 用户去重填还会覆盖掉磁盘上本来好好的凭据。不确定时放行，由服务端按 keyRef 给权威结论。
let secretPresenceUnknown = false;
function replaceSecretPresence(refs) {
    secretPresenceRefs.clear();
    (Array.isArray(refs) ? refs : []).forEach((ref) => {
        const text = String(ref || '').trim();
        if (text) secretPresenceRefs.add(text);
    });
    secretPresenceUnknown = false;
}
/** 存在表读取失败：保留「不确定」而不是空集，门禁据此放行。 */
function markSecretPresenceUnknown() {
    secretPresenceRefs.clear();
    secretPresenceUnknown = true;
}
function secretRefPresent(ref) {
    return secretPresenceRefs.has(String(ref || ''));
}
function providerSecretConfigured(id) {
    return secretPresenceUnknown || secretRefPresent('provider:' + id);
}
function settingSecretConfigured(name) {
    return secretPresenceUnknown || secretPresenceRefs.has('setting:' + name);
}

function anyProviderSecretConfigured() {
    if (secretPresenceUnknown) return true;
    for (const ref of secretPresenceRefs) {
        if (String(ref).startsWith('provider:')) return true;
    }
    return Object.keys(draftProviderSecrets).length > 0;
}

const draftProviderSecrets = Object.create(null);
const clearedProviderSecrets = new Set();
const draftSettingSecrets = Object.create(null);
const clearedSettingSecrets = new Set();

// 读到的只是本次会话的草稿；已保存的 Key 不在页面里。
function getProviderSecret(id) {
    const keys = state.settings.chatProviderKeys;
    return (keys && typeof keys === 'object') ? String(keys[id] || '') : '';
}

function setProviderSecret(id, key) {
    const s = state.settings;
    if (!s.chatProviderKeys || typeof s.chatProviderKeys !== 'object') s.chatProviderKeys = {};
    const value = String(key || '').trim();
    if (value) {
        draftProviderSecrets[id] = value;
        clearedProviderSecrets.delete(id);
        s.chatProviderKeys[id] = value;
    } else {
        delete draftProviderSecrets[id];
        clearedProviderSecrets.add(id);
        s.chatProviderKeys[id] = '';
    }
}

/** 密钥框写回草稿的唯一判据：有输入就覆盖；编辑过且为空才清空；没碰过保持不动。 */
function commitProviderSecretInput(id, el) {
    const typed = String(el && el.value || '').trim();
    if (typed || secretInputDirty(el)) setProviderSecret(id, typed);
}

function setSettingSecretDraft(name, value) {
    const text = String(value || '').trim();
    if (text) {
        draftSettingSecrets[name] = text;
        clearedSettingSecrets.delete(name);
        state.settings[name] = text;
    } else {
        delete draftSettingSecrets[name];
        clearedSettingSecrets.add(name);
        state.settings[name] = '';
    }
}

function commitSettingSecretInput(name, el) {
    const typed = String(el && el.value || '').trim();
    if (typed || secretInputDirty(el)) setSettingSecretDraft(name, typed);
}

/** 密钥框的占位文案：只提示状态，不回显任何字符。 */
function secretInputPlaceholder(configured, emptyHint) {
    return configured ? '已保存，留空不修改' : (emptyHint || 'sk-...（只保存在本机）');
}

/** 用户是否实际编辑过这个密钥框：没碰过的空框表示“保留已保存的 Key”，
    只有编辑过之后清空才表示“删掉这个 Key”。 */
function secretInputDirty(el) {
    return Boolean(el && el.dataset && el.dataset.secretDirty === '1');
}

/** 保存成功后刷新占位：输入框已清空，只留「已保存 / 未配置」状态。 */
function refreshSecretInputPlaceholders() {
    if (typeof document === 'undefined') return;
    document.querySelectorAll('.secret-input[data-secret-ref]').forEach((el) => {
        const ref = String(el.getAttribute('data-secret-ref') || '');
        el.placeholder = secretInputPlaceholder(secretRefPresent(ref), el.getAttribute('data-secret-hint') || '');
    });
}

/** 旧服务端回退路径用：空框没编辑过就保留原值。 */
function secretInputNextValue(el, current) {
    const typed = String(el && el.value || '').trim();
    if (typed) return typed;
    return secretInputDirty(el) ? '' : String(current || '');
}

// 当前会话实际生效的模型名（顶栏胶囊显示用）：无覆盖或对失效返回 ''，由调用方回落默认模型名。
function effectiveConversationModel() {
    const conv = (typeof getCurrentConversation === 'function') ? getCurrentConversation() : null;
    if (!conv || !conv.modelPair) return '';
    const pair = validChatModelPair(conv.modelPair);
    return pair ? pair.model : '';
}

function activeModelDisplayName() {
    const conv = (typeof getCurrentConversation === 'function') ? getCurrentConversation() : null;
    const pair = (conv && validChatModelPair(conv.modelPair)) || validChatModelPair(state.settings.defaultChatModel);
    if (!pair) return '';
    return modelDisplayName(chatProviderById(pair.providerId), pair.model);
}

// 失败回退链：按用户排的先后顺序把回退对逐个映射成请求 settings，剔除失效对与「和默认同对」的项（同对回退等于把同一次失败再撞一遍）；数组顺序即回退顺序。
function fallbackChatChainSettings() {
    const s = state.settings;
    const list = Array.isArray(s.fallbackChatModels) ? s.fallbackChatModels : [];
    const defaultPair = validChatModelPair(s.defaultChatModel);
    const sameAsDefault = (pair) => {
        const v = validChatModelPair(pair);
        return v && defaultPair
            ? v.providerId === defaultPair.providerId && v.model === defaultPair.model
            : false;
    };
    const out = [];
    for (const pair of list) {
        if (sameAsDefault(pair)) continue;
        const v = validChatModelPair(pair);
        if (!v) continue;
        out.push(chatProviderToSettings(chatProviderById(v.providerId), v.model));
    }
    return out;
}

// 思考模式（各家参数差异很大，全部收在这里）：关掉思考开关时必须显式发 disabled，否则模型照样思考（还在等、还在扣 token，界面上什么都看不到）；同时保留「换模型名」一条路，供只认模型名的老中转站使用。

// 思考强度档位（对外只有这四档，映射到各家自己的取值）：off 不思考（默认，请求里显式发 disabled）、low 快速思考、high 均衡、max 深度思考。对外只给四档而不是把各家取值原样暴露：用户要表达的是「想多深」，off 就等于关思考。
const THINKING_EFFORTS = Object.freeze(['off', 'low', 'high', 'max']);
