// 基础设施：原生适配 / chat API 抽象 / 本机中转。

// 兼容旧 WebView（Chromium < 86 无 replaceChildren）
if (window.Element && !Element.prototype.replaceChildren) {
    Element.prototype.replaceChildren = function () {
        while (this.firstChild) this.removeChild(this.firstChild);
        for (var i = 0; i < arguments.length; i++) {
            var arg = arguments[i];
            this.appendChild(arg instanceof Node ? arg : document.createTextNode(String(arg)));
        }
    };
}

// 兼容旧 WebView（Chromium < 103 无 AbortSignal.timeout）。
// Agent 续跑的每一步都靠它设死线；缺这个 API 时抛 TypeError，而聊天路径用的是
// setTimeout 死线 —— 表现为「闲聊正常、AI 一动手就报错」，用户很难联想到 WebView 版本。
if (typeof AbortSignal !== 'undefined' && typeof AbortSignal.timeout !== 'function') {
    AbortSignal.timeout = function (ms) {
        var controller = new AbortController();
        var delay = Number(ms);
        if (!isFinite(delay) || delay < 0) delay = 0;
        setTimeout(function () {
            try {
                controller.abort(new DOMException('signal timed out', 'TimeoutError'));
            } catch (e) {
                try { controller.abort(); } catch (e2) { /* 忽略 */ }
            }
        }, delay);
        return controller.signal;
    };
}


// 原生（Capacitor APK）Live2D 模型存储适配：APK 的本机服务不提供模型目录接口，/api/live2d/ 下接口在本机用 Capacitor Filesystem 实现。
const IS_NATIVE_APP = !!(window.Capacitor && window.Capacitor.isNativePlatform && window.Capacitor.isNativePlatform());

// 桌面壳有两种宿主：Windows C# 壳注入 chrome.webview，跨平台 MyGo 壳注入 window.mygo。
// 平台判断只留在这个适配段（D5），页面其余地方读 ElainaRuntime / ElainaHost.shellBridge。
const IS_MYGO_SHELL = (function () {
    try {
        return !!(window.mygo && typeof window.mygo.call === 'function');
    } catch (e) { return false; }
})();
const IS_WEBVIEW2_SHELL = (function () {
    try {
        return !!(window.chrome && window.chrome.webview && typeof window.chrome.webview.postMessage === 'function');
    } catch (e) { return false; }
})();
const IS_DESKTOP_SHELL = IS_MYGO_SHELL || IS_WEBVIEW2_SHELL;

// MyGo 的绑定方法每次调用各跑在一条 goroutine 上，发往 Shell.Post 的消息必须按顺序落地
// （桌宠挪窗的 start/move/end 一旦乱序就丢位移），所以页面侧串成一条 Promise 链。
let mygoShellPostQueue = Promise.resolve();

// 运行环境事实（D5）：平台分支判断留在这里，对外只暴露与平台无关的语义。
window.ElainaRuntime = {
    get isNativeShell() { return IS_NATIVE_APP; },
    get isDesktopShell() { return IS_DESKTOP_SHELL; },

    // 桌面壳窗口控制：页面只调这些语义方法，壳协议（window-* 消息）只在这里和 core.js 的壳桥出现。
    // 非桌面壳返回 null；壳侧处理见 dist/Windows/shell/Form1.cs 与 dist/Desktop/shell/shell.go。
    get desktopShell() {
        if (!IS_DESKTOP_SHELL) return null;
        const bridge = window.ElainaHost && window.ElainaHost.shellBridge;
        if (!bridge) return null;
        return {
            /** MyGo 壳有原生拖拽区与边缘缩放，页面不再自绘拖拽和 5px 缩放热区。 */
            nativeChrome: IS_MYGO_SHELL,
            minimize() { return bridge.post({ type: 'window-minimize' }); },
            toggleMaximize() { return bridge.post({ type: 'window-toggle-maximize' }); },
            close() { return bridge.post({ type: 'window-close' }); },
            startDrag() { return bridge.post({ type: 'window-drag' }); },
            startResize(dir, x, y) {
                return bridge.post({
                    type: 'window-resize-start',
                    dir: String(dir || ''),
                    x: Math.round(Number(x) || 0),
                    y: Math.round(Number(y) || 0),
                });
            },
            resizeTo(x, y) {
                return bridge.post({
                    type: 'window-resize-move',
                    x: Math.round(Number(x) || 0),
                    y: Math.round(Number(y) || 0),
                });
            },
            endResize() { return bridge.post({ type: 'window-resize-end' }); },
            /** MyGo 壳在最大化时拖动标题栏：系统标题栏会还原并跟随鼠标，页面顶栏需要自己补这一步。 */
            startRestoreDrag(x, y) {
                return bridge.post({
                    type: 'window-restore-drag-start',
                    x: Math.round(Number(x) || 0),
                    y: Math.round(Number(y) || 0),
                });
            },
            moveRestoreDrag(x, y) {
                return bridge.post({
                    type: 'window-restore-drag-move',
                    x: Math.round(Number(x) || 0),
                    y: Math.round(Number(y) || 0),
                });
            },
            endRestoreDrag() { return bridge.post({ type: 'window-restore-drag-end' }); },
            setBackground(color) { return bridge.post({ type: 'window-theme-bg', color: String(color || '') }); },
            /** 订阅窗口最大化状态；先主动查询一次当前状态，返回退订函数。 */
            onState(cb) {
                const fn = typeof cb === 'function' ? cb : function () {};
                const off = typeof bridge.onMessage === 'function'
                    ? bridge.onMessage(function (data) {
                        if (!data || data.type !== 'window-state') return;
                        try { fn({ maximized: data.maximized === true }); } catch (e) { /* 单个订阅者出错不外抛 */ }
                    })
                    : function () {};
                bridge.post({ type: 'window-state-query' });
                return off;
            },
        };
    },
};
const IS_MOBILE_DEVICE = (function () {
    try {
        if (IS_NATIVE_APP) return true;   // 安卓版 App 一律按手机处理
        const ua = String(navigator.userAgent || '');
        if (/Android|iPhone|iPad|iPod|Windows Phone|HarmonyOS|Mobile/i.test(ua)) return true;
        // iPadOS 13+ 的 UA 伪装成 Macintosh，靠触摸点数区分（iPad 5 点，Mac 0）。
        if (/Macintosh/.test(ua) && navigator.maxTouchPoints > 1) return true;
    } catch (e) { /* 判断失败按电脑处理 */ }
    return false;
})();
const ASR_TARGET_SAMPLE_RATE = 16000;
const ASR_MAX_RECORD_SECONDS = 60;
const ASR_CLOUD_FINAL_TIMEOUT_MS = 20000;
const ASR_MIN_RMS = 0.006;
const ASR_MIN_ACTIVE_RATIO = 0.02;
const ASR_BAD_FINAL_TEXTS = new Set(['', '.', '。', '。.', '。。。', '我想想', '嗯', '啊', '哦']);

let asrMode = 'cloud-final-only';
let asrEnding = false;
let asrSubmitting = false;
let asrStarting = false;
let asrMediaStream = null;
let asrAudioContext = null;
let asrSourceNode = null;
let asrProcessorNode = null;
let asrRecordedChunks = [];
let asrRecordedSampleCount = 0;
let asrRecordedSquareSum = 0;
let asrRecordedPeak = 0;
let asrRecordedActiveSamples = 0;
let todayQuote = null;

function generateId() {
    return 'id_' + Date.now().toString(36) + '_' + Math.random().toString(36).substr(2, 6);
}


function getNativeByokHttpPlugin() {
    if (!window.Capacitor?.isNativePlatform?.()) return null;
    return window.Capacitor?.Plugins?.ByokHttp || null;
}

// 桌面/文档/下载 的真实位置由同源 Go 服务端从注册表读出：用户可能移动过，AI 按惯例猜会失败。
let agentRootsProbe = null;
let agentRootsCache = null;
// 服务端自报的宿主平台（windows / linux / darwin …）：命令说明书要按它选 shell 提示，
// 在 Linux 上仍按 PowerShell 教模型写命令，每条都会失败。
let agentPlatformCache = '';
function detectAgentRoots() {
    if (agentRootsProbe) return agentRootsProbe;
    agentRootsProbe = (async () => {
        if (IS_NATIVE_APP) return null;
        if (location.protocol !== 'http:' && location.protocol !== 'https:') return null;
        try {
            const access = typeof currentAgentAccess === 'function' ? currentAgentAccess() : 'strict';
            const response = await fetchWithTimeout('/api/agent/roots?access=' + encodeURIComponent(access), { method: 'GET' }, 6000);
            if (!response.ok) return null;
            const info = await response.json();
            if (info && typeof info.platform === 'string') agentPlatformCache = info.platform;
            return info && info.ok && Array.isArray(info.roots) ? info.roots : null;
        } catch {
            return null;
        }
    })().then((roots) => {
        agentRootsCache = roots;
        // 只缓存成功：失败可能只是服务端在忙，缓存会整个会话拿不到真实路径。
        if (!roots) agentRootsProbe = null;
        return roots;
    });
    return agentRootsProbe;
}

/** 宿主平台（小写）；还不知道时返回空串，调用方按「不写平台专属提示」处理。 */
function agentHostPlatform() {
    // typeof 守卫：检查脚本只抽取顶层函数进沙箱，平台缓存那个变量不在里面。
    return typeof agentPlatformCache === 'undefined' ? '' : String(agentPlatformCache || '').toLowerCase();
}

/** 用户可见文案里该怎么称呼本机 shell：平台未探明时用中性说法，避免在 Linux 上指着 PowerShell。 */
function commandShellLabel() {
    const platform = agentHostPlatform();
    if (platform === 'windows') return 'PowerShell / cmd';
    if (platform === 'darwin') return 'sh / zsh';
    if (platform) return 'sh';
    return '本机 shell';
}

// 同步取真实位置拼提示：提示词构造函数是同步的，只能读缓存；off 档电脑操作整体关闭，真实路径也不注入。
function agentRootsText() {
    if (typeof agentAccessDisabled === 'function' && agentAccessDisabled()) return '';
    const roots = Array.isArray(agentRootsCache) ? agentRootsCache.filter(r => r && r.path) : [];
    if (!roots.length) return '';
    const platform = agentHostPlatform();
    // 反例按平台给：Linux 上写「不要猜 C:\Users\…」没有意义，反而让模型以为路径该带盘符。
    const wrongGuess = platform === 'windows'
        ? '**不要**按惯例猜 C:\\Users\\<用户名>\\Desktop）'
        : '**不要**按惯例猜 $HOME/Desktop）';
    return '\n# 这台电脑的真实位置（用户可能把桌面/文档移动过，' + wrongGuess + '\n'
        + roots.map(r => `${r.label} = ${r.path}`).join('\n')
        + '\n需要这些位置时直接用上面的绝对路径，或用别名 %DESKTOP% / %DOCUMENTS% / %DOWNLOADS%（服务端会自动换成真实路径）。路径猜错会直接失败，所以不确定就先 [操作:列出文件 %DESKTOP%] 看一眼。';
}

function getChatApiFormat(settings = state.settings) {
    const format = String(settings.apiFormat || 'openai-compatible').toLowerCase();
    return CHAT_API_FORMATS[format] ? format : 'openai-compatible';
}

function stripThinkTags(text) {
    return String(text || '')
        .replace(/<think>[\s\S]*?<\/think>/gi, '')
        .replace(/\[think\][\s\S]*?\[\/think\]/gi, '')
        .replace(/<thinking>[\s\S]*?<\/thinking>/gi, '')
        .trim();
}

function extractTextContent(content) {
    if (Array.isArray(content)) {
        return content.map(part => {
            if (typeof part === 'string') return part;
            return part?.text || part?.content || part?.transcript || '';
        }).join('');
    }
    return String(content ?? '');
}

function normalizeChatReply(content, reasoningContent = '', toolCalls = []) {
    const text = stripThinkTags(extractTextContent(content));
    const reasoning = String(reasoningContent || '').trim();
    // "只调工具、一个字不说"是合法回复，当空回复抛错会废掉工具通道。
    if (!text && Array.isArray(toolCalls) && toolCalls.length) return '';
    if (!text) {
        if (reasoning) {
            throw new ClientApiError('EMPTY_MODEL_OUTPUT', '模型只返回了思考内容，没有生成可见回复，请重试或缩短输出。');
        }
        throw new ClientApiError('EMPTY_MODEL_OUTPUT', '模型返回了空回复，请重试。');
    }
    return text;
}
// OpenAI Responses（/v1/responses）不是 chat/completions：系统提示走顶层 instructions，内容走 input 数组，
// 上限叫 max_output_tokens，回复在 output[] 里；字段名写错直接 400。

// 把开头连续的 system 合并成一条：有些网关只接受一条 system 且必须在位置 0（多条直接 400）
function mergeLeadingSystemMessages(messages) {
    const list = Array.isArray(messages) ? messages : [];
    let end = 0;
    while (end < list.length && list[end] && list[end].role === 'system') end++;
    if (end <= 1) return list;
    const merged = list.slice(0, end)
        .map(message => extractTextContent(message.content))
        .filter(text => String(text || '').trim())
        .join('\n\n');
    return [{ role: 'system', content: merged }, ...list.slice(end)];
}

/* 本轮回复的元信息交给调用方：工具调用、停止原因、思考正文、tools 是否被网关剥掉。
   只写调用方给的容器（opts.replyInfo），没有就什么也不做。 */
function reportChatReplyInfo(opts, info) {
    if (opts && opts.replyInfo) Object.assign(opts.replyInfo, info);
}

async function callChatAPI(messages, opts = {}, settings = activeChatSettings()) {
    const format = getChatApiFormat(settings);
    // 发送前预检：默认模型对失效（删掉默认供应商 / 添加时没勾"设为默认"）时，
    // settings 回落到原始值 —— providerId 为空、flat apiKey 在多供应商迁移后也是空的。
    // 这种请求注定 400 APP_KEY_MISSING，而那条文案会把"已有 Key 但没选默认"
    // 误导成"没填 Key"（实测：卡片上有 Key 仍报「需要填写 Key」）。
    // 本地判定我们有而服务端没有：chatProviderKeys 里有没有已配置的 Key，决定了指引方向。
    const hasInlineKey = String(settings.apiKey || '').trim() !== '';
    const hasKeyRef = String(settings.providerId || '').trim() !== ''
        || String(settings.secretKeyRef || '').trim() !== '';
    if (!hasInlineKey && !hasKeyRef) {
        const anyConfigured = anyProviderSecretConfigured();
        throw new ClientApiError(anyConfigured ? 'DEFAULT_MODEL_NOT_SET' : 'NO_CHAT_PROVIDER',
            anyConfigured
                ? '已配置的模型还没有被设为默认：到 设置 → 模型 → 总览 的「当前使用」里选择默认对话模型。'
                : '还没有可用的对话模型：先在 设置 → 模型 里添加提供商并配置 Key，再设为默认。');
    }
    if (!String(settings.apiKey || '').trim() && /dashscope\.aliyuncs\.com/i.test(String(settings.baseUrl || ''))) {
        // 老平铺配置把 Key 放在 dashscopeApiKey：新模式只按 setting keyRef 取，不再读原文。
        if (secretKeylessMode && settingSecretConfigured('dashscopeApiKey')) {
            settings = Object.assign({}, settings, { secretKeyRef: 'setting:dashscopeApiKey' });
        } else if (!secretKeylessMode && String(settings.dashscopeApiKey || '').trim()) {
            settings = Object.assign({}, settings, { apiKey: settings.dashscopeApiKey });
        }
    }
    // 空 Key 是合法配置（本地网关、免鉴权中转）；需要鉴权的服务商会在上游回 401，
    // 由上游错误直接说明，不在页面提前拦。
    const normalized = mergeLeadingSystemMessages(messages);
    if (opts.replyInfo) {
        opts.replyInfo.toolCalls = [];
        opts.replyInfo.finishReason = '';
        opts.replyInfo.toolsSkipped = false;
        // 思考正文的兜底通道：流式失败退回非流式时 onDelta 不再触发，思考仍在响应体里（没有它这轮就等于"没有思考"）。
        opts.replyInfo.reasoning = '';
    }
    const resolvedOpts = Object.assign({}, opts, {
        maxTokens: resolveOutputTokenLimit(settings.model, opts.maxTokens, format === 'anthropic'),
        // 超时按是否开思考分开给（开思考时首个 token 可能等几分钟）；超时是空闲语义，服务端 RELAY_TIMEOUT_MAX 仍是硬上限。
        timeoutMs: Number.isFinite(opts.timeoutMs)
            ? opts.timeoutMs
            : (opts.thinking ? CHAT_TIMEOUT_THINKING_MS : CHAT_TIMEOUT_DEFAULT_MS),
    });
    // 只记 role 不记内容（可能含对话隐私与图片 base64），顺带记输出上限便于对 400。
    console.log(`[Chat] ${format} 发送 ${normalized.length} 条：${normalized.map(m => m && m.role).join(',')}，输出上限 ${Number.isFinite(resolvedOpts.maxTokens) ? resolvedOpts.maxTokens : '服务商默认'}`);
    // 网关请求：三协议差异由服务端按 apiFormat 处理；页面侧不再组装请求体。
    // 网关返回 { ok, status, payload }，与非流式解析同构，下面统一走一次解析。
    const proxyBody = {
        baseUrl: String(settings.baseUrl || '').trim(),
        apiFormat: format,
        model: String(settings.model || '').trim(),
        messages: normalized,
        maxTokens: resolvedOpts.maxTokens,
        thinking: resolvedOpts.thinking === true,
        thinkingEffort: String(resolvedOpts.thinkingEffort || ''),
        stream: resolvedOpts.stream !== false,
        ...(resolvedOpts.temperature !== undefined && { temperature: resolvedOpts.temperature }),
        ...(resolvedOpts.topP !== undefined && { topP: resolvedOpts.topP }),
        ...(Array.isArray(resolvedOpts.tools) && resolvedOpts.tools.length ? { tools: resolvedOpts.tools } : {}),
        ...(typeof providerKeyPayload === 'function'
            ? providerKeyPayload(settings.providerId ? 'provider:' + settings.providerId : String(settings.secretKeyRef || ''), settings.apiKey,
                // 连接测试的草稿 Key 还没落进密钥表，也不该等它落盘：带 forceInline 让 Key 随本次请求体直发。
                // 正常对话路径不带 forceInline —— Web 端的 Key 只走 keyRef，请求体不出现明文。
                settings.forceInlineKey === true)
            : { key: String(settings.apiKey || '') })
    };
    const result = await postProviderChat(proxyBody, resolvedOpts.timeoutMs, resolvedOpts.onDelta, resolvedOpts.signal);
    if (!result.ok) await throwProviderResponseError(result, '对话服务请求失败');
    if (!result.payload) throw new ClientApiError('UPSTREAM_UNAVAILABLE', '对话服务返回格式异常');
    const payload = result.payload;
    const toolCalls = Array.isArray(payload.toolCalls)
        ? payload.toolCalls.map((call) => ({
            id: String(call?.id || ''),
            name: String(call?.name || ''),
            args: (call && typeof call.args === 'object' && call.args) ? call.args : {},
            badArgs: call?.badArgs === true,
            raw: String(call?.raw || '')
        }))
        : [];
    const reasoning = String(payload.reasoning || '');
    reportChatReplyInfo(opts, {
        toolCalls,
        finishReason: String(payload.finishReason || ''),
        toolsSkipped: payload.toolsSkipped === true,
        reasoning
    });
    // 网关剥过 tools 就记下来：下一轮提示词据此改教标签写法（见 agent-tools.js）。
    if (typeof noteToolsSkipped === 'function') noteToolsSkipped(payload.toolsSkipped === true);
    return normalizeChatReply(payload.text, reasoning, toolCalls);
}

// 取 Live2D 插件注册的服务；插件不在/停用时返回 null（D3）。
function live2dService() {
    try {
        return (window.ElainaMods && typeof window.ElainaMods.service === 'function')
            ? window.ElainaMods.service('live2d') : null;
    } catch (e) { return null; }
}

// 宿主内部接口（D14：插件系统唯一可依赖的宿主面）：集中声明承诺保持签名的入口；直接摸全局名会让宿主改名时插件运行时炸。
// 加新成员前先问它是不是该做成插槽或事件（D7）；本文件先于 ui.js/voice.js 执行，所以用 getter 惰性取值。
window.ElainaHost = {
    get version() { return '1.0.0'; },

    get state() {
        try { return (typeof state === 'undefined') ? null : state; } catch (e) { return null; }
    },

    get sendUserMessage() {
        try { return typeof handleUserInput === 'function' ? handleUserInput : null; } catch (e) { return null; }
    },
    get newId() {
        try { return typeof generateId === 'function' ? generateId : null; } catch (e) { return null; }
    },
    get autoNameConversation() {
        try { return typeof autoNameConversation === 'function' ? autoNameConversation : null; } catch (e) { return null; }
    },
    get refreshAutoConversationTitle() {
        try {
            return typeof refreshAutoConversationTitle === 'function' ? refreshAutoConversationTitle : null;
        } catch (e) { return null; }
    },
    get renderFolderList() {
        try { return typeof renderFolderList === 'function' ? renderFolderList : null; } catch (e) { return null; }
    },
    get updateCurrentConversationTitle() {
        try { return typeof updateCurrentConversationTitle === 'function' ? updateCurrentConversationTitle : null; } catch (e) { return null; }
    },
    get loadConversation() {
        try { return typeof loadConversation === 'function' ? loadConversation : null; } catch (e) { return null; }
    },
    get renderMessageText() {
        try { return typeof renderMessageText === 'function' ? renderMessageText : null; } catch (e) { return null; }
    },
    get showCustomAlert() {
        try { return typeof showCustomAlert === 'function' ? showCustomAlert : null; } catch (e) { return null; }
    },
    get showCustomConfirm() {
        try { return typeof showCustomConfirm === 'function' ? showCustomConfirm : null; } catch (e) { return null; }
    },

    // 语音（TTS）：插件念一段话走这里，不要直接调 speakText（D14 同一条理由）；供应商/Key/朗读稿都在宿主设置里，插件不该复制。
    get speech() {
        try {
            if (typeof speakText !== 'function') return null;
            return {
                get configured() {
                    try { return typeof isTtsConfigured === 'function' ? !!isTtsConfigured(state.settings) : false; }
                    catch (e) { return false; }
                },
                speak(text, opts) {
                    const o = opts || {};
                    const t = String(text == null ? '' : text).trim();
                    if (!t) { if (o.onEnd) o.onEnd(); return Promise.resolve({ empty: true }); }
                    const id = o.messageId || ('mod-speech-' + Date.now());
                    return startVoicePlaybackOnce(id, t, o.onStart || (() => {}), {
                        onEnd: () => { if (o.onEnd) o.onEnd(); },
                    });
                },
                stop() {
                    try {
                        if (typeof stopActiveVoicePlayback === 'function') return stopActiveVoicePlayback(true);
                    } catch (e) { /* 停不下来不该阻塞关闭 */ }
                    return Promise.resolve();
                },
            };
        } catch (e) { return null; }
    },

    // 语音输入（ASR）：插件"按一下说话"走这里，不要自己点宿主麦克风（ASR 是流式状态机，抢设备会出问题）。
    get dictation() {
        try {
            if (typeof handleMicClick !== 'function') return null;
            const st = () => { try { return (typeof state === 'undefined' ? '' : String(state.voiceState || 'idle')); } catch (e) { return 'idle'; } };
            return {
                get configured() {
                    try { return typeof canUseCloudFinalAsr === 'function' && !!canUseCloudFinalAsr(); }
                    catch (e) { return false; }
                },
                get state() { return st(); },
                toggle() { try { handleMicClick(); return true; } catch (e) { return false; } },
                start() {
                    try {
                        if (st() === 'idle') { handleMicClick(); return true; }
                        return false;      // 已经在听：不重复开麦
                    } catch (e) { return false; }
                },
                stop() {
                    try {
                        if (st() !== 'idle') { handleMicClick(); return true; }
                        return false;
                    } catch (e) { return false; }
                },
            };
        } catch (e) { return null; }
    },

    // 主动消息（桌宠 / 定时提醒）：触发提示词不进入聊天记录，直接按当前角色与最近对话上下文生成一条回复；
    // 插件判断是否说出口后，再用 append 落成一条普通 AI 消息（剥标签、落盘、渲染与主链路一致）。
    get proactiveMessage() {
        try {
            if (typeof callAI !== 'function') return null;
            return {
                async generate(text, opts) {
                    const o = opts || {};
                    const options = {};
                    if (o.imageDataUrl) options.imageDataUrl = String(o.imageDataUrl);
                    if (o.maxTokens) options.maxTokens = o.maxTokens;
                    if (o.signal) options.signal = o.signal;
                    if (o.conversationId) options.conversationId = String(o.conversationId);
                    const reply = await callAI(String(text == null ? '' : text), options);
                    return String(reply == null ? '' : reply);
                },
                append(text, opts) {
                    const o = opts || {};
                    const raw = String(text == null ? '' : text);
                    const clean = (window.ElainaTags && typeof window.ElainaTags.strip === 'function')
                        ? window.ElainaTags.strip(raw)
                        : raw.trim();
                    if (!clean) return false;
                    let conv = (typeof getCurrentConversation === 'function') ? getCurrentConversation() : null;
                    if (o.conversationId && typeof state !== 'undefined' && state && Array.isArray(state.conversations)) {
                        conv = state.conversations.find((x) => x && x.id === String(o.conversationId)) || null;
                    }
                    if (!conv) return false;
                    if (!Array.isArray(conv.messages)) conv.messages = [];
                    const aiMessage = {
                        id: (typeof generateId === 'function') ? generateId() : ('proactive-' + Date.now()),
                        role: 'ai',
                        text: clean,
                        timestamp: new Date().toLocaleTimeString(),
                    };
                    conv.messages.push(aiMessage);
                    conv.updatedAt = new Date().toISOString();
                    try { if (typeof saveConversations === 'function') saveConversations(); } catch (e) { /* 忽略 */ }
                    try {
                        if (typeof renderFolderList === 'function') renderFolderList();
                        if (typeof updateCurrentConversationTitle === 'function') updateCurrentConversationTitle();
                    } catch (e) { /* 忽略 */ }
                    try {
                        if (window.ElainaTags && typeof window.ElainaTags.drive === 'function') window.ElainaTags.drive(raw);
                    } catch (e) { /* 忽略 */ }
                    try {
                        if (typeof state !== 'undefined' && state && state.currentConversationId === conv.id
                            && !state.notesMode && !state.diaryMode && !state.memoryPageMode && !state.achievementsMode
                            && typeof renderMessage === 'function') {
                            renderMessage(aiMessage);
                        }
                    } catch (e) { /* 忽略 */ }
                    return true;
                },
            };
        } catch (e) { return null; }
    },

    // 主题模板注册表（插件主题走 host.theme）；null 表示当前宿主没有主题系统。
    get theme() {
        try { return window.ElainaTheme || null; } catch (e) { return null; }
    },
    get achievements() {
        try { return window.ElainaAchievements || null; } catch (e) { return null; }
    },

    // 插件 Agent 工具桥（agent-mod-tools.js）：插件经能力组 agentTools 注册工具、桥里带分级确认门。
    // null = 桥未加载；插件系统经 host().agentTools 取，不自己摸 window 全局名（D14 同一条理由）。
    get agentTools() {
        try { return window.ElainaAgentToolBridge || null; } catch (e) { return null; }
    },

    // 桌面壳桥（桌面壳里才有）：插件要开原生透明置顶窗只能经这里，自己摸 window.chrome.webview /
    // window.mygo 会把壳协议散进每个插件，壳改一次消息格式全坏。null = 当前不在壳里（纯浏览器），调用方自行兜底。
    get shellBridge() {
        try {
            if (IS_MYGO_SHELL) {
                const rt = window.mygo;
                return {
                    /** 发一条扁平 JSON 消息给壳（壳侧只认白名单类型，未知类型忽略） */
                    post(payload) {
                        try {
                            const raw = JSON.stringify(payload);
                            mygoShellPostQueue = mygoShellPostQueue
                                .then(function () { return rt.call('Shell.Post', raw); })
                                .catch(function () { /* 单条失败不阻断后续消息 */ });
                            return true;
                        } catch (e) { return false; }
                    },
                    /** 订阅壳发来的消息（mod-window-closed 等）；返回退订函数 */
                    onMessage(cb) {
                        if (typeof rt.on !== 'function') return () => {};
                        try {
                            const off = rt.on('elaina:shell', (data) => {
                                try { cb(data); } catch (e) { /* 单个订阅者出错不断其它 */ }
                            });
                            return typeof off === 'function' ? off : () => {};
                        } catch (e) { return () => {}; }
                    },
                };
            }
            const wv = window.chrome && window.chrome.webview;
            if (!wv || typeof wv.postMessage !== 'function') return null;
            return {
                /** 发一条扁平 JSON 消息给壳（壳侧只认白名单类型，未知类型忽略） */
                post(payload) {
                    try { wv.postMessage(payload); return true; } catch (e) { return false; }
                },
                /** 订阅壳发来的消息（mod-window-closed 等）；返回退订函数 */
                onMessage(cb) {
                    if (typeof wv.addEventListener !== 'function') return () => {};
                    const handler = (ev) => {
                        try { cb(ev.data); } catch (e) { /* 单个订阅者出错不断其它 */ }
                    };
                    wv.addEventListener('message', handler);
                    return () => { try { wv.removeEventListener('message', handler); } catch (e) { /* 忽略 */ } };
                },
            };
        } catch (e) { return null; }
    },

    // 打开宿主设置面板（应用内浮层插件也要能从自己的界面指到设置，如桌宠透明窗的弹出菜单）；
    // 插件自己摸设置页的全局函数会绕开设置页的开合状态机。
    get openAppSettings() {
        try { return typeof openSettings === 'function' ? openSettings : null; } catch (e) { return null; }
    },
};

