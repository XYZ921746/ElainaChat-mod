// 对话与模型的回归检查：请求格式适配器、Anthropic 请求形状、模型列表、
// 思考参数的网关兼容、system 消息合并、授权三档 + 停止按钮。
// 每段用例在自己的函数作用域里跑，共用顶层的 extractFnFrom / extractClassFrom / extractNumberConstFrom，
// 断言经 c.ok 记账，失败信息形如「对话 API 格式适配器 :: openai: 端点是 /chat/completions」。
// 用法：node scripts/check-chat.mjs            跑全部
//       node scripts/check-chat.mjs 模型列表   只跑名字含该子串的用例

import { readFileSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { readFrontend, readWebFile, PROVIDERS_FILES, readProviders } from './frontend-sources.mjs';
import { runChecks, ROOT, wait, freePort } from './check-harness.mjs';
import { extractFunction as extractFnFrom, extractClass as extractClassFrom, extractVariable, extractTopLevelFunctions, makeVmSandbox, runClassicScripts } from './check-source.mjs';
import { launchTestBrowser, resolveChromePath, resolvePlaywrightPath } from './test-browser.mjs';

// 共用工具：从真实源码里抠函数 / 类 / 数字常量——抄一份到测试里等于自己测自己，实现改了测试照绿。
// extractFnFrom / extractClassFrom 统一来自 check-source.mjs（跳过字符串与注释的花括号配对）。

/** 抠一个数字常量（形如 `const NAME = 4096;`） */
function extractNumberConstFrom(html, name) {
    const m = new RegExp('const\\s+' + name + '\\s*=\\s*([0-9_]+)\\s*;').exec(html);
    if (!m) throw new Error('在 web/index.html 里找不到常量: ' + name + '（重命名了？请同步更新本检查）');
    return Number(m[1].replace(/_/g, ''));
}

// 1. 对话协议（已上移 Go；前端只发语义请求）
// 这三个函数是对话功能的全部出口，用依赖注入从 window.ChatDeps 取依赖；漏挂一个要到运行那步
// 才报 "xxx is not a function"，静态看源码看不出来，所以专门盯住依赖有没有挂全。
// 覆盖：依赖清单 / 分发表完整 / 签名一致 / 假依赖实跑请求形状 / index.html 接线。

// 1. 对话协议：已整体上移到 Go 网关（internal/relay/chat.go）。
// 页面不再组装/解析三套协议，所以这里断言两件事：
//   ① 前端确实不再持有协议实现（防止有人把死代码"复活"成第二条链路）；
//   ② Go 侧对三协议的覆盖存在（真正的行为用例在 chat_test.go）。
async function caseProviders(c) {
    const html = readFrontend();
    const core = readFileSync(path.join(ROOT, 'web', 'js', 'core.js'), 'utf8');
    const goChat = readFileSync(path.join(ROOT, 'server', 'internal', 'relay', 'chat.go'), 'utf8');
    const goStream = readFileSync(path.join(ROOT, 'server', 'internal', 'relay', 'chat_stream.go'), 'utf8');

    console.log('=== 1. 前端不再持有协议实现 ===');
    c.ok(!/<script[^>]*src="\/js\/chat-providers\.js"/.test(html), 'index.html 不再加载 chat-providers.js');
    c.ok(!/window\.ChatProviders/.test(html), '页面不再依赖 window.ChatProviders');
    c.ok(/postProviderChat\(proxyBody/.test(core), '★ callChatAPI 只发语义请求（协议在服务端）');
    c.ok(/apiFormat: format/.test(core), '语义请求带 apiFormat');
    c.ok(!/convertOpenAIToAnthropicMessages|convertOpenAIToResponsesInput/.test(core), '页面不再做协议消息转换');

    // 默认模型对失效（删默认供应商 / 添加时没勾"设为默认"）→ providerId 与 inline Key 都为空。
    // 这种请求注定 400，必须在本地抛准确的码，而不是让服务端把它误报成"没填 Key"（卡片上明明有 Key）。
    console.log('=== 1b. 默认模型对失效的本地预检（误导性报错的修复）===');
    const coreChatSrc = readFileSync(path.join(ROOT, 'web', 'js', 'core-chat.js'), 'utf8');
    c.ok(/const hasInlineKey = String\(settings\.apiKey \|\| ''\)\.trim\(\) !== '';\s*\n\s*const hasKeyRef = String\(settings\.providerId \|\| ''\)\.trim\(\) !== ''\s*\n\s*\|\| String\(settings\.secretKeyRef \|\| ''\)\.trim\(\) !== '';\s*\n\s*if \(!hasInlineKey && !hasKeyRef\) \{/.test(core),
        '★ callChatAPI 发送前预检：providerId / secretKeyRef 与 inline Key 都空时不发请求');
    c.ok(/'DEFAULT_MODEL_NOT_SET'/.test(core) && /'NO_CHAT_PROVIDER'/.test(core),
        '★ 两个码分开"有 Key 没选默认"与"完全没配"');
    c.ok(/anyProviderSecretConfigured\(\)/.test(core), '指引方向由服务端存在表判定（页面不读 Key 原文）');
    for (const code of ['DEFAULT_MODEL_NOT_SET', 'NO_CHAT_PROVIDER']) {
        c.ok(new RegExp("case '" + code + "'").test(coreChatSrc), '页面有 ' + code + ' 的展示分支');
    }
    // 连接测试的草稿 Key 必须能直发：网关请求体只在 forceInline 时带 Key ——
    // 检测按钮不传 forceInline 的话，填了 Key 也永远报「需要填写 Key」（第 136 周期修的正是这个回归）。
    c.ok(/providerKeyPayload\(settings\.providerId \? 'provider:' \+ settings\.providerId : String\(settings\.secretKeyRef \|\| ''\), settings\.apiKey,[\s\S]{0,400}?settings\.forceInlineKey === true\)/.test(core),
        '★ callChatAPI 透传 forceInlineKey / secretKeyRef（已保存走 keyRef，草稿才直发）');
    const providersSrc = readProviders();
    c.ok(/providerId: String\(providerId \|\| ''\),\s*\n\s*forceInlineKey: secretInputDirty\(keyInput\),/.test(providersSrc),
        '★ 检测草稿带 providerId；只有刚输入的草稿才 inline（已保存走 keyRef）');

    // 只有思考没有正文：网关强制开思考、又不认 thinking 字段时，闲聊的 900 会在正文开始前被思考吃光。
    // 主聊天路径与子代理路径都必须能用更大预算重试一次，否则用户那句消息直接报错。
    console.log('\n=== 1c. 只有思考没有正文时的预算重试 ===');
    {
        const chatSrc = readFileSync(path.join(ROOT, 'web', 'js', 'chat.js'), 'utf8');
        const configSrc = readFileSync(path.join(ROOT, 'web', 'js', 'core-config.js'), 'utf8');
        c.ok(/const EMPTY_OUTPUT_RETRY_TOKEN_LIMIT = 4096;/.test(configSrc),
            '★ 常量 EMPTY_OUTPUT_RETRY_TOKEN_LIMIT 在 core-config.js 定义（4096）');
        c.ok(/err\.code === 'EMPTY_MODEL_OUTPUT'/.test(chatSrc) && /_emptyOutputRetried/.test(chatSrc),
            '★ callAI 只对 EMPTY_MODEL_OUTPUT 重试一次（其它失败不白付请求）');
        c.ok(/maxTokens: EMPTY_OUTPUT_RETRY_TOKEN_LIMIT/.test(chatSrc),
            '★ 重试时显式抬高输出预算');
    }

    console.log('\n=== 2. Go 侧覆盖三种协议 ===');
    for (const format of ['openai-compatible', 'anthropic', 'openai-responses']) {
        c.ok(goChat.includes('"' + format + '"'), 'chat.go 认识 ' + format);
    }
    c.ok(/func buildOpenAIChat|func buildAnthropicChat|func buildResponsesChat/.test(goChat),
        '三种协议的请求构造各自独立');
    c.ok(/func parseChatPayload/.test(goChat), '响应解析统一入口');
    c.ok(/chatFunctionSuffix|stripChatFunctionSuffix/.test(goChat), '端点剥离功能段（与对话地址同源规则）');
    c.ok(/anthropicVersionHeader/.test(goChat), 'Anthropic 带 anthropic-version');
    c.ok(/func buildThinkingParams/.test(goChat) && /detectThinkingVendor/.test(goChat),
        '思考参数按厂商判定（与前端原判据同口径）');
    c.ok(/func rejectedChatParam/.test(goChat) && /noteChatThinkingRejected|noteChatToolsRejected/.test(goChat),
        '400 点名参数剥离 + 记忆');
    c.ok(/func convertToAnthropicMessages/.test(goChat) && /func convertToResponsesInput/.test(goChat),
        'Anthropic / Responses 的消息转换在服务端');
    c.ok(/func extractChatFrames/.test(goStream), '流式增量解析在服务端');
    c.ok(/newIdleReader/.test(goStream), '★ 流式空闲超时看门狗（上游卡死不等 10 分钟硬顶）');
    c.ok(/final/.test(goStream), '流式末帧带最终结果');

    console.log('\n=== 2b. 失败原因由服务端判定、页面只选文案 ===');
    // 服务端知道确切原因（缺 Key / 缺配置 / 上游空结果），页面知道该怎么说。
    // 只给 message 的话页面只能按文案反猜，猜错就把"没填 Key"报成"请求内容有误"。
    const goProviders = readFileSync(path.join(ROOT, 'server', 'internal', 'relay', 'providers.go'), 'utf8');
    const relayJs = readFileSync(path.join(ROOT, 'web', 'js', 'core-relay.js'), 'utf8');
    const coreChatJs = readFileSync(path.join(ROOT, 'web', 'js', 'core-chat.js'), 'utf8');
    c.ok(/func writeProviderFailure\([^)]*code, message string\)/.test(goProviders),
        'writeProviderFailure 带 code 参数');
    for (const code of ['APP_KEY_MISSING', 'APP_BAD_URL', 'MISSING_CONFIG', 'MISSING_INPUT',
        'UNSUPPORTED_FORMAT', 'UPSTREAM_EMPTY_RESULT', 'UPSTREAM_UNAVAILABLE', 'BAD_REQUEST']) {
        c.ok(goProviders.includes('"' + code + '"'), '服务端错误码表含 ' + code);
        c.ok(new RegExp("case '" + code + "'").test(coreChatJs), '页面有 ' + code + ' 的展示分支');
    }
    c.ok(/inferApiErrorCode\(status, result\?\.payload \|\| null, message\)/.test(relayJs),
        'providerProxyError 把 payload 传给错误分类（否则 code 丢失）');
    // keyless 模式下页面不持有 Key，keyUnresolved 不会再带 inline Key 重试；它等价于「这家没填 Key」。
    c.ok(/payload\?\.keyUnresolved === true\) return 'APP_KEY_MISSING'/.test(coreChatJs),
        '★ keyUnresolved 归类为 APP_KEY_MISSING（不是笼统的请求失败）');
    c.ok(/还没同步到服务端[\s\S]{0,120}还没有填 API Key/.test(coreChatJs),
        '★ keyUnresolved 的展示文案改成「这家提供商还没有填 Key」');
    // 空 Key 是合法配置：页面不按「这家有没有 Key」提前拦，交给上游按 401 说明。
    c.ok(!/还没有填 API Key：到 设置 → 模型 → 我的模型/.test(core),
        '★ 聊天不再按「这家没 Key」提前拦（空 Key 交给上游判定）');
    c.ok(/keyless && !forceInline && !inline && ref && !secretRefHasConfiguredKey\(ref\)/.test(relayJs),
        '★ 存在表确认没有 Key 且无草稿时不发 keyRef（空 Key 请求不带引用）');
    // 服务端信封的字段是驼峰 baseRespCode（writeChatUpstreamFailure），直连上游的响应是
    // 下划线 base_resp.status_code。只认后者的话，MiniMax 的 1008/1004/1002 会落到 status>=500，
    // 把「额度耗尽 / Key 失效」报成「服务暂时不可用」。
    c.ok(/payload\?\.baseRespCode \|\| payload\?\.base_resp\?\.status_code/.test(coreChatJs),
        '★ 错误分类同时认 baseRespCode（网关信封）与 base_resp.status_code（直连上游）');
    c.ok(/baseRespCode/.test(goChat),
        '服务端失败信封仍下发 baseRespCode（页面据此分类）');
    c.ok(/payload,\s*\n\s*message: String\(payload\?\.message/.test(relayJs),
        'asBytes 失败分支也带出 payload（音频链路同样要靠 code 选文案）');

    console.log('\n=== 3. 格式表仍在前端（供 UI 与网关参数） ===');
    const formatsBlock = html.match(/const CHAT_API_FORMATS = Object\.freeze\(\{([\s\S]*?)\n\s*\}\);/);
    c.ok(Boolean(formatsBlock), '能读到 CHAT_API_FORMATS');
    if (formatsBlock) {
        const declared = [...formatsBlock[1].matchAll(/^\s*'?([a-z-]+)'?\s*:\s*\{/gm)].map((m) => m[1]);
        console.log('  CHAT_API_FORMATS 声明: ' + declared.join(', '));
        for (const d of declared) {
            c.ok(goChat.includes('"' + d + '"'), `声明了的格式 ${d} 在 Go 侧有实现`);
        }
    }
}

async function caseAnthropicRequest(c) {
    const html = readFrontend();
    const extractFn = (name) => extractFnFrom(html, name);
    const extractClass = (name) => extractClassFrom(html, name);
    const extractNumberConst = (name) => extractNumberConstFrom(html, name);

    // 整脚本装载 core.js 的函数环境 + 常量，只把「对话网关出口」换成假的：
    // 请求体由 Go 按 apiFormat 组装，这里断言的是页面发出的**语义请求**。
    const coreSrc = readFileSync(path.join(ROOT, 'web', 'js', 'core-config.js'), 'utf8')
    + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'core-chat.js'), 'utf8')
    + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'core.js'), 'utf8');
    const fakeWindow = {};
    const chatSandbox = makeVmSandbox({ window: fakeWindow, URL, TextEncoder, TextDecoder });
    vm.runInContext(
        ['DEEPSEEK_DIRECT_BASE_URL', 'ANTHROPIC_MIN_MAX_TOKENS', 'CHAT_TIMEOUT_DEFAULT_MS',
            'CHAT_TIMEOUT_THINKING_MS', 'THINKING_EFFORTS', 'CHAT_API_FORMATS', 'CHAT_FUNCTION_SUFFIX_RE']
            .map((n) => extractVariable(coreSrc, n)).join('\n')
        + '\n' + extractTopLevelFunctions(coreSrc),
        chatSandbox,
        { filename: 'core.js#chat-env' },
    );
    vm.runInContext(String.raw`
        const calls = [];
        let nextPayload = { text: '好的', reasoning: '', toolCalls: [], finishReason: 'stop' };
        function setPayload(p) { nextPayload = p; }
        // 唯一的假实现：对话网关出口。页面只发语义请求（messages / 参数 / 工具 / apiFormat）。
        globalThis.postProviderChat = async function (body, timeoutMs, onDelta) {
            calls.push({ body, timeoutMs, onDelta });
            if (nextPayload && Array.isArray(nextPayload.frames)) {
                for (const frame of nextPayload.frames) {
                    if (onDelta && (frame.type === 'text' || frame.type === 'reasoning')) onDelta({ kind: frame.kind, text: frame.text });
                }
                return { ok: true, status: 200, payload: nextPayload.final };
            }
            return { ok: true, status: 200, payload: nextPayload };
        };
        globalThis.throwProviderResponseError = async function (result) {
            const err = new Error(String((result && result.payload && result.payload.message) || '上游失败'));
            err.status = Number(result && result.status) || 0;
            throw err;
        };
        globalThis.providerKeyPayload = function (keyRef, inlineKey) {
            return { keyRef: String(keyRef || ''), key: '', inlineKey: String(inlineKey || '') };
        };
        globalThis.state = { settings: {} };
    `, chatSandbox, { filename: 'core.js#chat-fakes' });

    const { callChatAPI, normalizeChatReply, ClientApiError } = chatSandbox;
    const calls = vm.runInContext('calls', chatSandbox);
    const setPayload = vm.runInContext('setPayload', chatSandbox);
    const last = () => calls[calls.length - 1];
    void normalizeChatReply; void ClientApiError;

    function check(label, actual, expected) {
        const a = JSON.stringify(actual);
        const b = JSON.stringify(expected);
        const same = a === b;
        c.ok(same, label, same ? '' : `got=${a} want=${b}`);
    }
    function atLeast(label, actual, floor) {
        const same = Number(actual) >= floor;
        c.ok(same, label, same ? '' : `got=${actual}，需要 >= ${floor}`);
    }
    function absent(label, body, key) {
        const same = !(key in body);
        c.ok(same, label, same ? '' : `got=${JSON.stringify(body[key])}，不该存在`);
    }

    const S = (s) => ({ role: 'system', content: s });
    const U = (s) => ({ role: 'user', content: s });
    const A = (s) => ({ role: 'assistant', content: s });
    const msgs = [S('你是伊蕾娜。'), S('# 世界观\n魔法世界'), U('你好'), A('你好呀'), U('只回复OK')];

    async function send(opts, settings = {}, format = 'anthropic') {
        await callChatAPI(msgs, opts, {
            apiKey: 'test-key', model: 'claude-sonnet-4-5', baseUrl: 'https://newapi.example.com',
            apiFormat: format, ...settings,
        });
        return last();
    }

    console.log('\n— 语义请求：协议与消息 —');
    const main = await send({ maxTokens: 900 });
    check('apiFormat 原样带给网关', main.body.apiFormat, 'anthropic');
    check('baseUrl / model 原样带给网关', [main.body.baseUrl, main.body.model],
        ['https://newapi.example.com', 'claude-sonnet-4-5']);
    c.ok(main.body.messages.length === 4, '开头连续的 system 已合并成一条', String(main.body.messages.length));
    check('合并后的 system 保留两段内容', /伊蕾娜[\s\S]*世界观/.test(String(main.body.messages[0].content)), true);

    console.log('\n— Anthropic 的 max_tokens 下限（页面侧仍负责抬上限）—');
    atLeast('主对话（900）发出的 maxTokens > 1024', main.body.maxTokens, 1025);
    const test8 = await send({ maxTokens: 8 });
    atLeast('测试连接（8）发出的 maxTokens > 1024', test8.body.maxTokens, 1025);
    const big = await send({ maxTokens: 32000 });
    check('传了更大的值时不被压低', big.body.maxTokens, 32000);

    console.log('\n— 工具声明与回复解析 —');
    const toolDefs = [{
        type: 'function',
        function: {
            name: 'save_file', description: '在电脑上写一个文本文件',
            parameters: { type: 'object', properties: { path: { type: 'string' } }, required: ['path'] },
        },
    }];
    const withTools = await send({ tools: toolDefs }, { apiFormat: 'openai-compatible' });
    c.ok(Array.isArray(withTools.body.tools) && withTools.body.tools.length === 1
        && withTools.body.tools[0].function.name === 'save_file',
        '★ 请求体带上调用方给的 tools 清单（原样透传，形状由网关按协议换）',
        JSON.stringify(withTools.body.tools));
    const withoutTools = await send({}, { apiFormat: 'openai-compatible' });
    absent('没传 tools 时请求体里也不带这个字段', withoutTools.body, 'tools');

    setPayload({
        text: '', reasoning: '', finishReason: 'tool_calls',
        toolCalls: [{ id: 'call_9', name: 'save_file', args: { path: 'D:\\tmp.txt', content: 'hi' }, badArgs: false, raw: '{}' }],
    });
    const replyInfo = {};
    const toolReplyText = await callChatAPI(msgs, { tools: toolDefs, replyInfo }, {
        apiKey: 'test-key', model: 'qwen3.7-flash', baseUrl: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
        apiFormat: 'openai-compatible',
    });
    c.ok(Array.isArray(replyInfo.toolCalls) && replyInfo.toolCalls.length === 1
        && replyInfo.toolCalls[0].args.path === 'D:\\tmp.txt',
        '★ 回复里的工具调用交给调用方（replyInfo.toolCalls）', JSON.stringify(replyInfo.toolCalls));
    check('停止原因一并带出', replyInfo.finishReason, 'tool_calls');
    check('★ 只调工具、一字不说时返回空正文', toolReplyText, '');

    setPayload({ text: '好的', reasoning: '想想', finishReason: 'stop' });
    {
        const info = {};
        const t = await callChatAPI(msgs, { replyInfo: info }, {
            apiKey: 'test-key', model: 'claude-sonnet-4-5', baseUrl: 'https://api.anthropic.com',
            apiFormat: 'anthropic',
        });
        check('正文原样返回', t, '好的');
        check('思考正文走兜底通道', info.reasoning, '想想');
    }

    console.log('\n— 思考开关与强度（字段由网关按厂商组装）—');
    const dsOff = await send({ thinking: false }, { baseUrl: 'https://api.deepseek.com', model: 'deepseek-flash' }, 'openai-compatible');
    check('关思考 → 语义请求里 thinking=false', dsOff.body.thinking, false);
    const dsOn = await send({ thinking: true, thinkingEffort: 'high' }, { baseUrl: 'https://api.deepseek.com' }, 'openai-compatible');
    check('开思考 → thinking=true 且带档位', [dsOn.body.thinking, dsOn.body.thinkingEffort], [true, 'high']);
    const anTemp = await send({ thinking: true, temperature: 0.7 }, { baseUrl: 'https://api.anthropic.com' }, 'anthropic');
    check('温度原样带给网关（开思考时是否发送由网关按协议决定）', anTemp.body.temperature, 0.7);

    console.log('\n— 流式：统一帧 → onDelta —');
    setPayload({
        frames: [
            { type: 'reasoning', kind: 'reasoning', text: '想' },
            { type: 'text', kind: 'text', text: '你' },
            { type: 'text', kind: 'text', text: '好' },
        ],
        final: { text: '你好', reasoning: '想', toolCalls: [], finishReason: 'stop' },
    });
    const deltas = [];
    const streamText = await callChatAPI(msgs, { onDelta: (chunk) => deltas.push(chunk) }, {
        apiKey: 'test-key', model: 'm', baseUrl: 'https://x/v1', apiFormat: 'openai-compatible',
    });
    check('最终正文来自末帧 final', streamText, '你好');
    check('增量帧按顺序回调（reasoning 在前）', deltas.map((d) => d.kind + ':' + d.text), ['reasoning:想', 'text:你', 'text:好']);
    check('流式默认开启', last().body.stream, true);

    setPayload({ text: '好的', reasoning: '', toolCalls: [], finishReason: 'stop' });
    const noStream = await send({ stream: false });
    check('stream:false 时请求带 false', noStream.body.stream, false);

    console.log('\n— DeepSeek 官方模型名映射 —');
    const ds = await send({ maxTokens: 900, thinking: true },
        { baseUrl: 'https://api.deepseek.com', model: 'deepseek-chat' }, 'openai-compatible');
    check('老模型名原样交给网关（映射在服务端）', ds.body.model, 'deepseek-chat');
}

async function caseModelList(c) {
    const html = readFrontend();
    const extractFn = (name) => extractFnFrom(html, name);
    const extractClass = (name) => extractClassFrom(html, name);
    const extractNumberConst = (name) => extractNumberConstFrom(html, name);

    // 整脚本装载 core.js 的函数环境 + 常量，把“假网络出口 / 假 DOM”桩装进同一个 VM。
    const coreSrc = readFileSync(path.join(ROOT, 'web', 'js', 'core-config.js'), 'utf8')
    + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'core-chat.js'), 'utf8')
    + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'core.js'), 'utf8');
    const initSrc = readFileSync(path.join(ROOT, 'web', 'js', 'core-relay.js'), 'utf8')
        + readFileSync(path.join(ROOT, 'web', 'js', 'models.js'), 'utf8')
        + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'bindings.js'), 'utf8')
        + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'init.js'), 'utf8');
    const fakeWindow = {};
    const modelSandbox = makeVmSandbox({ window: fakeWindow, URL, TextEncoder, TextDecoder });
    vm.runInContext(
        ['ANTHROPIC_MIN_MAX_TOKENS', 'THINKING_EFFORTS', 'CHAT_FUNCTION_SUFFIX_RE']
            .map((n) => extractVariable(coreSrc, n)).join('\n')
        + '\n' + extractTopLevelFunctions(coreSrc)
        + '\n' + extractTopLevelFunctions(initSrc),
        modelSandbox,
        { filename: 'core.js#models-env' },
    );
    vm.runInContext(String.raw`
        // 两个假实现：GET 出口（获取模型）与 POST 出口（对话，用来对拍地址）
        const getCalls = [];
        let queued = [];
        function setGetResults(list) { queued = list.slice(); }
        /** 清空已发出的请求记录 —— 断言“这次一共打了几次”前必须先清，否则是累计值 */
        function resetGetCalls() { getCalls.length = 0; }
        globalThis.getJsonFromDevice = async function (url, headers, timeoutMs) {
            getCalls.push({ url, headers, timeoutMs });
            if (!queued.length) return { ok: true, status: 200, payload: { data: [] } };
            const next = queued.shift();
            // 跨 VM realm 的 Error 不满足 instanceof（测试在宿主 realm 造 Error），
            //   用 toString 判据，行为与原来的 instanceof 一致。
            if (next && Object.prototype.toString.call(next) === '[object Error]') throw next;
            return next;
        };
        const postCalls = [];
        globalThis.throwProviderResponseError = async function () { throw new Error('不该走到这里'); };
        globalThis.toClientApiError = function (error) { return error; };
        globalThis.state = { settings: {} };
        // 假 DOM / 假弹窗：VM 内的公共桩。
        const alertMessages = [];
        globalThis.showCustomAlert = function (msg) { alertMessages.push(String(msg)); };
        globalThis.document = {
            createElement() { return { value: '', textContent: '' }; },
        };
        globalThis.ClientApiError = (${extractClassFrom(coreSrc, 'ClientApiError')});
        globalThis.__ctx = {
            modelsEndpointFor: globalThis.modelsEndpointFor,
            parseModelList: globalThis.parseModelList,
            fetchModelList: globalThis.fetchModelList,
            ClientApiError: globalThis.ClientApiError,
            stripChatFunctionSuffix: globalThis.stripChatFunctionSuffix,
            normalizeChatReply: globalThis.normalizeChatReply,
            throwProviderResponseError: globalThis.throwProviderResponseError,
            extractTextContent: globalThis.extractTextContent,
            stripThinkTags: globalThis.stripThinkTags,
            resolveOutputTokenLimit: globalThis.resolveOutputTokenLimit,
            ANTHROPIC_MIN_MAX_TOKENS,
            setGetResults, resetGetCalls, getCalls, postCalls,
            lastGet: () => getCalls[getCalls.length - 1],
            lastPost: () => postCalls[postCalls.length - 1],
            alertMessages,
        };
    `, modelSandbox, { filename: 'core.js#models-fakes' });
    const ctx = modelSandbox.__ctx;

    // 协议实现已搬到 Go：这里只测端点规则（modelsEndpointFor）与代理调用形状（fetchModelList）。
    const {
        modelsEndpointFor, parseModelList, fetchModelList,
        setGetResults, resetGetCalls, getCalls, postCalls, lastGet, lastPost,
        alertMessages,
    } = ctx;

    void setGetResults; void resetGetCalls; void getCalls; void lastGet; void lastPost; void alertMessages;

    // 断言适配器：check / has / throws 三种风格。
    function check(label, actual, expected) {
        const a = JSON.stringify(actual);
        const b = JSON.stringify(expected);
        const same = a === b;
        c.ok(same, label, same ? '' : `got=${a} want=${b}`);
    }
    function has(label, actual, needle) {
        const same = String(actual ?? '').includes(needle);
        c.ok(same, label, same ? '' : `got=${JSON.stringify(actual)}，应包含 ${JSON.stringify(needle)}`);
    }
    function throws(label, fn, expect) {
        let err = null;
        try { fn(); } catch (e) { err = e; }
        const same = Boolean(err) && (expect ? String(err.message).includes(expect) : true);
        c.ok(same, label, same ? '' : `got=${err ? err.message : '（没抛错）'}，应包含 ${JSON.stringify(expect || '任何错误')}`);
    }

    console.log('\n— 地址拼接 —');
    check('Anthropic 官方裸域名 → /v1/models（原来拼成 /models，404）',
        modelsEndpointFor('https://api.anthropic.com', 'anthropic'),
        'https://api.anthropic.com/v1/models');
    check('Anthropic 已带 /v1 → 不重复拼',
        modelsEndpointFor('https://api.anthropic.com/v1', 'anthropic'),
        'https://api.anthropic.com/v1/models');
    check('Anthropic 结尾多余斜杠被吃掉',
        modelsEndpointFor('https://api.anthropic.com/v1/', 'anthropic'),
        'https://api.anthropic.com/v1/models');
    check('Anthropic 粘了完整 /v1/messages → 剥掉再拼',
        modelsEndpointFor('https://api.anthropic.com/v1/messages', 'anthropic'),
        'https://api.anthropic.com/v1/models');
    check('Anthropic 已经指向 /v1/models → 原样用',
        modelsEndpointFor('https://api.anthropic.com/v1/models', 'anthropic'),
        'https://api.anthropic.com/v1/models');
    check('Anthropic 中转站裸域名 → /v1/models（和对话的 /v1/messages 对齐）',
        modelsEndpointFor('https://newapi.gay', 'anthropic'),
        'https://newapi.gay/v1/models');

    check('OpenAI 兼容 + 裸域名 → /models（**不加** /v1，与对话地址规则一致）',
        modelsEndpointFor('https://api.deepseek.com', 'openai-compatible'),
        'https://api.deepseek.com/models');
    check('OpenAI 兼容 + /v1 → /v1/models',
        modelsEndpointFor('https://api.openai.com/v1', 'openai-compatible'),
        'https://api.openai.com/v1/models');
    check('OpenAI 兼容 粘了 /chat/completions → 剥掉',
        modelsEndpointFor('https://api.siliconflow.cn/v1/chat/completions', 'openai-compatible'),
        'https://api.siliconflow.cn/v1/models');
    check('Responses 粘了 /responses → 剥掉',
        modelsEndpointFor('https://api.openai.com/v1/responses', 'openai-responses'),
        'https://api.openai.com/v1/models');
    // 版本段不是 /v1 的服务（如 /v4）必须原样保留：网关用哪个版本由用户与服务商决定，猜不得。
    check('★ OpenAI 兼容 + /v4 → /v4/models（版本段不猜、不改写）',
        modelsEndpointFor('https://gw.example.com/v4', 'openai-compatible'),
        'https://gw.example.com/v4/models');
    check('★ 粘了 /v4/chat/completions → 剥掉功能段、保留 /v4',
        modelsEndpointFor('https://gw.example.com/v4/chat/completions', 'openai-compatible'),
        'https://gw.example.com/v4/models');
    throws('没填 Base URL → 明确报"请先填写"', () => modelsEndpointFor('', 'anthropic'), '请先填写');

    // 版本段归一后，调用点不能再拼一次 /v1：baseUrl 已经"含到版本段为止"，拼 /v1/chat/completions
    // 会变成 …/v1/v1/chat/completions。这类"变量改了、调用点没跟着改"的重复拼接只能靠扫源码发现。
    console.log('\n— 版本段归一后不得重复拼 /v1 —');
    for (const rel of ['asr.js', 'tts.js', ...PROVIDERS_FILES]) {
        const src = readFileSync(path.join(ROOT, 'web', 'js', rel), 'utf8');
        const dup = src.split('\n')
            .map((line, i) => ({ line, n: i + 1 }))
            .filter((x) => !/^\s*\/\//.test(x.line))
            .filter((x) => /baseUrl\s*\+\s*['"`]\/v1\//.test(x.line));
        check(`${rel} 没有 baseUrl + '/v1/…' 的重复拼接`, dup.map((x) => 'L' + x.n).join(',') || 'none', 'none');
    }

    // 核心不变量：模型列表地址必须和对话地址同源（只差最后一段），否则"对话能通、获取模型 404"。
    console.log('\n— 不变量：与对话地址同源 —');
    // 对话地址由 Go 侧拼（chat.go 的 buildAnthropicChat），模型地址由前端拼：
    // 两者必须只差最后一段，否则会出现"对话能通、获取模型 404"。
    // Go 侧规则：带版本段 → base + /messages；不带 → base + /v1/messages。
    function goAnthropicChatEndpoint(baseUrl) {
        const base = String(baseUrl || '').trim().replace(/\/+$/, '')
            .replace(/\/(?:chat\/completions|completions|responses|messages)$/i, '');
        return /\/v\d+$/i.test(base) ? base + '/messages' : base + '/v1/messages';
    }
    for (const base of ['https://api.anthropic.com', 'https://api.anthropic.com/v1', 'https://newapi.gay', 'https://newapi.gay/v1/', 'https://gw.example.com/v4']) {
        check(`${base} → 模型地址 == 对话地址换掉末段`,
            modelsEndpointFor(base, 'anthropic'),
            goAnthropicChatEndpoint(base).replace(/\/messages$/, '/models'));
    }
    check('★ Anthropic 粘了完整 /v4/messages → 对话与模型都不重复拼功能段',
        [goAnthropicChatEndpoint('https://gw.example.com/v4/messages'), modelsEndpointFor('https://gw.example.com/v4/messages', 'anthropic')],
        ['https://gw.example.com/v4/messages', 'https://gw.example.com/v4/models']);

    // 探测判定：401 不能抢在更靠前的证据之前定案（先鉴权后路由的网关对任何路径都回 401）。
    // 地址形态与所存协议明显矛盾时，加载设置要纠正旧条目（否则改了代码，老条目照样 404）。
    console.log('\n— 协议探测：只查模型列表、不发计费请求 —');
    {
        // 协议探测在添加模型向导里（providers-model-add.js），后面紧跟预设表。
        const provSrc = readFileSync(path.join(ROOT, 'web', 'js', 'providers-model-add.js'), 'utf8');
        // 抠出探测函数体做局部断言，避免被文件里其它 POST 调用干扰。
        const start = provSrc.indexOf('async function detectChatProtocolForCreate');
        const end = provSrc.indexOf('const MODEL_ADD_CHAT_PRESETS');
        const body = (start >= 0 && end > start) ? provSrc.slice(start, end) : '';
        check('找得到 detectChatProtocolForCreate 的函数体', body.length > 200, true);
        // 注释里会提到这些词（解释"为什么不用 POST"），断言只看代码。
        const bodyCode = body.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/[^\n]*$/gm, '');
        // 探测绝不能发对话请求：那是真调用、按 token 计费，而探测是改地址就自动重跑的。
        check('★★ 探测里没有任何 POST 对话请求（不产生计费）',
            /postJsonFromDevice|chat\/completions|'\/responses'/.test(bodyCode), false);
        check('★ 探测只走 GET 模型列表（getJsonFromDevice）', /getJsonFromDevice\(/.test(bodyCode), true);
        check('★ 用 /models 端点判定，不靠对话响应', /\/models/.test(body), true);
        check('★★ 空模型列表不算命中（有些网关对任何路径都回 200 + 空 data）',
            /parseModelList\(result\.payload\)[\s\S]{0,160}if \(parsed\.models\.length\)/.test(body), true);
        check('探测命中把模型显示名一并交给候选清单',
            /modelNames:\s*parsed\.modelNames/.test(body), true);
        check('401 不抢判（先鉴权后路由的网关对任何路径都回 401）',
            /result\.status === 401[\s\S]{0,200}if \(!evidence\) evidence =/.test(body), true);
        // 历史数据：地址形态与所存协议明显矛盾时纠正（否则改了代码，老条目照样 404）。
        const dataSrc = readFileSync(path.join(ROOT, 'web', 'js', 'data.js'), 'utf8');
        check('★ 加载设置时纠正"地址是 OpenAI 风格、协议存成 anthropic"的旧条目',
            /compatible-mode[\s\S]{0,200}p\.apiFormat = 'openai-compatible'/.test(dataSrc), true);
    }

    console.log('\n— 供应商模型清单的归属 —');
    {
        const provSrc = readProviders();
        const commitStart = provSrc.indexOf('function commitChatProviderDetail');
        const commitEnd = provSrc.indexOf('function openChatProviderDetail');
        const commitFn = (commitStart >= 0 && commitEnd > commitStart) ? provSrc.slice(commitStart, commitEnd) : '';
        // 候选清单与已配置清单必须分开：并集会把手输入、又未被服务商返回的模型永远留在「可选模型」。
        check('★★ 切详情不再把已配置模型反向并入候选清单', /prov\.models\s*=/.test(commitFn), false);

        const removeStart = provSrc.indexOf('function removeChatProviderModelById');
        const removeEnd = provSrc.indexOf('async function deleteChatProviderById');
        const removeFn = (removeStart >= 0 && removeEnd > removeStart) ? provSrc.slice(removeStart, removeEnd) : '';
        // 移除已配置只撤勾选：候选清单归「获取模型」与预设所有，删掉它会让模型从两张清单同时消失。
        check('★ 移除已配置模型只撤勾选，候选清单保留（移除后回到可选列表）',
            /prov\.selectedModels[\s\S]{0,200}\.filter/.test(removeFn) && !/prov\.models\s*=/.test(removeFn), true);

        // 行为用例：直接跑移除函数，钉住「候选模型回到可选段 / 手工模型彻底消失」两种结果。
        const removeSandbox = makeVmSandbox({ state: { settings: {} } });
        vm.runInContext([
            extractFnFrom(provSrc, 'clearModelVisionPairRefs'),
            extractFnFrom(provSrc, 'removeChatProviderModelById')
                + '\nglobalThis.removeChatProviderModelById = removeChatProviderModelById;',
        ].join('\n'),
        removeSandbox, { filename: 'providers-chat.js#remove-model' });
        removeSandbox.state.settings = {
            chatProviders: [
                { id: 'p1', models: ['candidate-a', 'candidate-b'], selectedModels: ['candidate-a', 'candidate-b'] },
                { id: 'p2', models: [], selectedModels: ['manual-model'] }
            ],
            defaultChatModel: { providerId: 'p1', model: 'candidate-a' },
            fallbackChatModels: []
        };
        removeSandbox.removeChatProviderModelById('p1', 'candidate-a');
        removeSandbox.removeChatProviderModelById('p2', 'manual-model');
        const rp1 = removeSandbox.state.settings.chatProviders[0];
        const rp2 = removeSandbox.state.settings.chatProviders[1];
        check('★ 移除候选模型：候选清单原样保留（回到可选段）', rp1.models, ['candidate-a', 'candidate-b']);
        check('★ 移除候选模型：只从已配置撤出，默认指向换到剩下的模型', [rp1.selectedModels, removeSandbox.state.settings.defaultChatModel],
            [['candidate-b'], { providerId: 'p1', model: 'candidate-b' }]);
        check('★ 移除手工模型：不在候选清单，已配置里也不再出现', [rp2.models, rp2.selectedModels], [[], []]);

        const addStart = provSrc.indexOf("if (ev.target.closest('.cpc-add-model'))");
        const addEnd = provSrc.indexOf("if (ev.target.closest('.cpc-enable-model'))");
        const addBlock = (addStart >= 0 && addEnd > addStart) ? provSrc.slice(addStart, addEnd) : '';
        check('★ 手工添加只进已配置模型（不再写入候选清单）',
            /prov\.selectedModels/.test(addBlock) && !/prov\.models\s*=/.test(addBlock), true);

        // 添加供应商页不再要求“先保存再进详情获取”：保存前就能拉候选。
        check('★ 添加页有「获取模型」入口', /data-ma-fetch/.test(provSrc) && /async function fetchModelAddModels/.test(provSrc), true);
        check('★ 可选模型行只提供「＋ 加入」，不设移除按钮', /cpc-forget-model/.test(provSrc), false);
    }

    console.log('\n— 失败回退的候选来源 —');
    {
        // 只认已配置模型时，只有一张卡且只勾了一个模型（默认模型）的界面没有任何回退候选，
        // 「失败回退」就成了点不开的死功能；候选清单必须能兜底。
        const provSrc = readProviders();
        const fbSandbox = makeVmSandbox({});
        vm.runInContext(extractFnFrom(provSrc, 'fallbackCandidatePairs')
            + '\nglobalThis.fallbackCandidatePairs = fallbackCandidatePairs;',
        fbSandbox, { filename: 'providers-model.js#fallback-candidates' });
        fbSandbox.chatModelKey = (pair) => String(pair && pair.providerId || '') + '|' + String(pair && pair.model || '');
        fbSandbox.chatModelLabel = (prov, model) => String(prov && prov.name || '未命名') + ' · ' + String(model || '');
        fbSandbox.chatModelPairOptions = (providers) => {
            const out = [];
            providers.forEach((p) => (Array.isArray(p.selectedModels) ? p.selectedModels : []).forEach((m) => {
                out.push({ key: p.id + '|' + m, providerId: p.id, model: m, label: p.name + ' · ' + m });
            }));
            return out;
        };
        const single = [{ id: 'p1', name: 'A', models: ['m1', 'm2', 'm3'], selectedModels: ['m1'] }];
        check('★ 回退候选只取已配置模型（不把「获取模型」清单全倒出来）',
            fbSandbox.fallbackCandidatePairs(single, new Set(['p1|m1'])).map((p) => p.key), []);
        const multi = single.concat([{ id: 'p2', name: 'B', models: [], selectedModels: ['x1'] }]);
        check('★ 回退候选 = 已配置模型，候选清单不参与',
            fbSandbox.fallbackCandidatePairs(multi, new Set(['p1|m1'])).map((p) => p.key), ['p2|x1']);

        const addStart = provSrc.indexOf('async function addModelFallback');
        const addEnd = provSrc.indexOf('async function removeModelFallback', addStart);
        const addFn = (addStart >= 0 && addEnd > addStart) ? provSrc.slice(addStart, addEnd) : '';
        check('★ 选中候选清单里的回退模型时先加入已配置（否则会被当失效对清掉）',
            /prov\.selectedModels[\s\S]{0,200}concat\(\[pair\.model\]\)/.test(addFn), true);
        check('★ 失败回退仍按顺序追加（多级链）',
            /s\.fallbackChatModels = chain\.concat\(\[pair\]\)/.test(addFn), true);
        check('★ 失败回退配置收进悬浮页（总览只留一个入口按钮）',
            /data-open-fallback/.test(provSrc) && /id="modelFallbackOverlay"/.test(readFrontend()), true);
        await checkModelFallbackSearchDOM(c, provSrc);
    }

    console.log('\n— 走服务端代理（请求构造 / 认证降级 / 响应解析在 Go）—');
    // fetchModelList 现在只算端点、带凭据引用并转发结果；网络细节由 /api/provider/models 处理。
    vm.runInContext(`
        var proxyCalls = [];
        var proxyQueue = [];
        globalThis.postProviderProxy = async function (kind, body, timeoutMs) {
            proxyCalls.push({ kind, body, timeoutMs });
            if (!proxyQueue.length) return { ok: true, status: 200, payload: { models: [] } };
            return proxyQueue.shift();
        };
    `, modelSandbox);
    const lastProxyCall = () => {
        const list = JSON.parse(vm.runInContext('JSON.stringify(proxyCalls)', modelSandbox));
        return list[list.length - 1] || null;
    };
    const setProxyResults = (list) => {
        vm.runInContext('proxyQueue = ' + JSON.stringify(list) + ';', modelSandbox);
    };

    setProxyResults([{ ok: true, status: 200, payload: {
        models: ['b-model', 'a-model'],
        modelNames: { 'b-model': 'B 显示名', 'a-model': 'a-model', 'x': 3 }
    } }]);
    check('返回服务端解析好的模型列表与显示名映射',
        await fetchModelList('https://api.deepseek.com/v1', 'sk-test', 'openai-compatible', { providerId: 'prov_1' }),
        { models: ['b-model', 'a-model'], modelNames: { 'b-model': 'B 显示名' } });
    check('请求走 /api/provider/models', lastProxyCall().kind, 'models');
    check('端点由前端按规则算好再发', lastProxyCall().body.endpoint, 'https://api.deepseek.com/v1/models');
    check('保存过的提供商只带 keyRef', lastProxyCall().body.keyRef, 'provider:prov_1');
    check('Web 端不带 inline key', lastProxyCall().body.key, '');

    setProxyResults([{ ok: true, status: 200, payload: { models: ['m'] } }]);
    await fetchModelList('https://api.deepseek.com', 'draft-key', 'openai-compatible', { forceInline: true });
    check('草稿（添加页/卡片内获取）带 inline key', lastProxyCall().body.key, 'draft-key');

    // 失败原因由服务端判定成码、措辞由页面拼（models.js 的 modelListFailureText）。
    setProxyResults([{
        ok: false, status: 401,
        payload: { code: 'MODELS_KEY_MISSING', message: '没有填写 API Key：这家服务商要求鉴权。', upstream: "You didn't provide an API key." }
    }]);
    let proxyErr = null;
    try { await fetchModelList('https://api.deepseek.com', '', 'openai-compatible'); } catch (e) { proxyErr = e; }
    has('缺 Key 按码拼出排错文案', proxyErr && proxyErr.message, '没有填写 API Key');
    has('上游原话单独拼进文案', proxyErr && proxyErr.message, "You didn't provide an API key.");
    check('错误码来自服务端而不是文本反猜', proxyErr && proxyErr.code, 'MODELS_KEY_MISSING');

    // HTML 响应：页面要拿"试哪个地址"直接显示，不该从文案里反解析。
    setProxyResults([{
        ok: false, status: 200,
        payload: { code: 'MODELS_HTML_RESPONSE', message: '接口返回的是网页（HTML），不是 API 响应',
            url: 'https://x.com/models', hintedUrl: 'https://x.com/v1' }
    }]);
    let htmlErr = null;
    try { await fetchModelList('https://x.com', 'k', 'openai-compatible'); } catch (e) { htmlErr = e; }
    has('HTML 响应给出建议的版本段地址', htmlErr && htmlErr.message, 'https://x.com/v1');
    has('HTML 响应带实际请求地址', htmlErr && htmlErr.message, 'https://x.com/models');

    // Anthropic 的 limit=1000 / x-api-key→Bearer 降级在 Go 侧（models_test.go）；这里钉 apiFormat 必须带过去。
    setProxyResults([{ ok: true, status: 200, payload: { models: ['c'] } }]);
    await fetchModelList('https://api.anthropic.com', 'k', 'anthropic');
    check('apiFormat 随请求带给服务端（认证头由它决定）', lastProxyCall().body.apiFormat, 'anthropic');

    setProxyResults([{ ok: true, status: 200, payload: { models: [] } }]);
    let emptyErr = null;
    try { await fetchModelList('https://api.deepseek.com', 'k', 'openai-compatible'); } catch (e) { emptyErr = e; }
    has('空列表明确报错（不静默当成功）', emptyErr && emptyErr.message, 'data 为空');

    console.log('\n— 模型显示名（上游 display_name）—');
    check('parseModelList 同时产出 id 列表与 display_name 映射',
        parseModelList({ data: [
            { id: 'group/deepseek', display_name: '111' },
            { id: 'group/k3.2-flash', display_name: '222' },
            { id: 'same', display_name: 'same' },
            'plain'
        ] }),
        { models: ['group/deepseek', 'group/k3.2-flash', 'plain', 'same'], modelNames: { 'group/deepseek': '111', 'group/k3.2-flash': '222' } });
    {
        const lblSandbox = makeVmSandbox({});
        vm.runInContext(
            extractFnFrom(coreSrc, 'modelDisplayName') + '\n'
                + extractFnFrom(readProviders(), 'chatModelLabel')
                + '\nglobalThis.chatModelLabel = chatModelLabel;',
            lblSandbox, { filename: 'core-chat.js#model-display-name' });
        check('模型标签优先显示 display_name，请求标识仍取 id',
            lblSandbox.chatModelLabel({ name: '网关', modelNames: { 'group/deepseek': '111' } }, 'group/deepseek'),
            '网关 · 111');
        check('没有 display_name 的模型仍显示 id',
            lblSandbox.chatModelLabel({ name: '网关', modelNames: {} }, 'plain'),
            '网关 · plain');
    }

    void postCalls;
}

async function checkModelFallbackSearchDOM(c, provSrc) {
    if (!resolvePlaywrightPath() || !resolveChromePath()) {
        console.log('  SKIP  回退搜索真实 DOM（环境缺少 Playwright 或 Chrome/Edge；用 node scripts/check-chat.mjs 模型列表 在具备浏览器的环境复核）');
        return;
    }
    const browser = await launchTestBrowser();
    try {
        const page = await browser.newPage();
        await page.setContent('<div id="modelFallbackOverlay" class="hidden"><div id="modelFallbackBody"></div></div>'
            + '<button id="modelFallbackCloseBtn"></button><button id="modelFallbackDoneBtn"></button>');
        const source = [
            extractFnFrom(readFileSync(path.join(ROOT, 'web', 'js', 'ui.js'), 'utf8'), 'escapeHtml'),
            extractFnFrom(readFileSync(path.join(ROOT, 'web', 'js', 'core-chat.js'), 'utf8'), 'chatProviderById'),
            extractFnFrom(readFileSync(path.join(ROOT, 'web', 'js', 'core-chat.js'), 'utf8'), 'modelDisplayName'),
            ...['chatModelKey', 'parseChatModelKey', 'chatModelLabel', 'chatModelPairOptions'].map((name) => extractFnFrom(readProviders(), name)),
            'let modelFallbackSearchQuery = \'\';',
            ...['modelProviderList', 'fallbackCandidatePairs', 'renderModelFallbackPanel', 'filterModelFallbackCandidates', 'bindModelFallbackPanel', 'addModelFallback', 'closeModelFallbackPanel'].map((name) => extractFnFrom(provSrc, name)),
            'function closeOverlayPanel(overlay) { overlay.classList.add(\'hidden\'); }',
        ].join('\n');
        await page.addScriptTag({ content: source });
        await page.evaluate(() => {
            window.state = { settings: {
                defaultChatModel: { providerId: 'p1', model: 'default' },
                fallbackChatModels: [],
                chatProviders: [
                    { id: 'p1', name: 'Alpha', selectedModels: ['default', 'GPT-4o', '翻译模型'] },
                    { id: 'p2', name: '乙 provider', selectedModels: ['Claude-Sonnet'] },
                ],
            } };
            window.savedFallbacks = [];
            window.renderChatBindings = () => {};
            window.renderModelOverview = () => {};
            window.saveSettings = async () => { window.savedFallbacks.push(JSON.parse(JSON.stringify(state.settings.fallbackChatModels))); };
            bindModelFallbackPanel();
            renderModelFallbackPanel();
        });
        const candidates = page.locator('[data-mfb-candidate]');
        const search = page.locator('.mfb-search');
        c.ok(await candidates.count() === 3, '回退候选有真实可搜索标记，默认模型不进候选');
        await search.fill('gpt-4O');
        c.ok(await page.locator('[data-mfb-candidate]:visible').count() === 1
            && await page.locator('[data-mfb-add="p1|GPT-4o"]').isVisible(), '输入事件按模型名过滤且不区分大小写');
        await search.fill('翻译');
        c.ok(await page.locator('[data-mfb-candidate]:visible').count() === 1
            && await page.locator('[data-mfb-add="p1|翻译模型"]').isVisible(), '中文候选可搜索');
        await search.fill('  乙 PROVIDER  ');
        c.ok(await page.locator('[data-mfb-candidate]:visible').count() === 1
            && await page.locator('[data-mfb-add="p2|Claude-Sonnet"]').isVisible(), '提供商名、大小写和首尾空白按现有规则过滤');
        await search.fill('没有匹配的模型');
        c.ok(await page.locator('[data-mfb-candidate]:visible').count() === 0, '无匹配时全部候选隐藏');
        await search.fill('');
        c.ok(await page.locator('[data-mfb-candidate]:visible').count() === 3, '清空查询恢复全部候选');
        await search.fill('gpt');
        await page.locator('[data-mfb-add="p1|GPT-4o"] .mfb-candidate-label').click();
        await page.waitForFunction(() => window.savedFallbacks.length === 1);
        const selected = await page.evaluate(() => ({
            chain: state.settings.fallbackChatModels,
            saved: window.savedFallbacks,
            candidates: [...document.querySelectorAll('[data-mfb-add]')].map((el) => el.getAttribute('data-mfb-add')),
            visible: [...document.querySelectorAll('[data-mfb-candidate]')].filter((el) => getComputedStyle(el).display !== 'none').length,
        }));
        c.ok(JSON.stringify(selected.chain) === JSON.stringify([{ providerId: 'p1', model: 'GPT-4o' }])
            && JSON.stringify(selected.saved) === JSON.stringify([selected.chain]), '过滤后点击内部标签仍添加原 key，回退链和静默保存不变');
        c.ok(selected.candidates.length === 2 && selected.visible === 0
            && await page.locator('[data-mfb-add="p1|GPT-4o"]').count() === 0, '添加后原候选移除，当前搜索继续过滤其余候选');
        await page.locator('.mfb-search').fill('');
        c.ok(await page.locator('[data-mfb-candidate]:visible').count() === 2, '添加后清空查询恢复其余候选');
        await page.close();
    } finally {
        await browser.close();
    }
}

// 没有哪个思考字段全网通用（参考 hermes-agent #34786）：先发 → 400 点名参数 → 按点名剥参数重试；
// 认 thinking 的网关一次成功，不认的自动重发，其它 400 照常抛错。测试用假 fetch 真跑 callOpenAICompatibleChat。

// 4. 思考参数的网关兼容：实现已搬到 Go（chat.go 的 rejectedChatParam / removeChatParam / 记忆表），
// 这里断言契约存在；行为用例在 chat_test.go 的 TestChat400ParamStripping。
async function caseThinkingCompat(c) {
    const goChat = readFileSync(path.join(ROOT, 'server', 'internal', 'relay', 'chat.go'), 'utf8');
    c.ok(/known := map\[string\]bool\{"thinking": true, "reasoning_effort": true, "tools": true, "temperature": true, "top_p": true\}/.test(goChat),
        '★ 只认这五个参数名（认不出元凶时原样抛错，不瞎剥）');
    c.ok(/func removeChatParam/.test(goChat), '剥参数按名字精确处理');
    c.ok(/delete\(body, "thinking"\)[\s\S]{0,120}delete\(body, "reasoning_effort"\)/.test(goChat),
        'thinking 被拒时一并剥 reasoning_effort（省一次往返）');
    c.ok(/chatRejectedThinking/.test(goChat) && /chatRejectedTools/.test(goChat),
        '按「地址|参数」记忆拒收，后续不再首发');
    c.ok(/attempted\[param\]/.test(goChat), '同一次调用里不重复剥同一个参数');
    c.ok(/format != "openai-compatible"/.test(goChat),
        '只对 openai-compatible 剥参数（Anthropic / Responses 字段固定）');
}

// 5. 发给服务商之前，开头连续的 system 消息必须被合并成一条
// 某些网关只接受一条 system：多条时回 400 "System message must be at the beginning."。
// 本应用的 layered-v2 提示词一次发 4~10 条 system，在这类网关上一个字都发不出去。
// 做法：抠出真实函数体跑，不复制逻辑、不联网。

async function caseMessageShape(c) {
    // 装 core.js 的整个顶层函数环境（extractTextContent 等 helper 自动在场），不只抠一个函数。
    const coreMsgSrc = readFileSync(path.join(ROOT, 'web', 'js', 'core-chat.js'), 'utf8')
        + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'core.js'), 'utf8');
    const msgSandbox = makeVmSandbox({});
    vm.runInContext(extractTopLevelFunctions(coreMsgSrc), msgSandbox, { filename: 'core.js#messages-env' });
    const mergeLeadingSystemMessages = msgSandbox.mergeLeadingSystemMessages;

    function check(label, actual, expected) {
        const a = JSON.stringify(actual);
        const b = JSON.stringify(expected);
        const same = a === b;
        c.ok(same, label, same ? '' : `got=${a} want=${b}`);
    }

    const S = (s) => ({ role: 'system', content: s });
    const U = (s) => ({ role: 'user', content: s });
    const A = (s) => ({ role: 'assistant', content: s });
    const roles = (ms) => ms.map((m) => m.role);

    check('空数组原样返回', mergeLeadingSystemMessages([]), []);
    check('单条 system 不合并', roles(mergeLeadingSystemMessages([S('a'), U('x')])), ['system', 'user']);
    check('没有 system 时不动', roles(mergeLeadingSystemMessages([U('x'), A('y')])), ['user', 'assistant']);
    check('只有 user 时不动', roles(mergeLeadingSystemMessages([U('x')])), ['user']);
    check('非数组入参不炸', mergeLeadingSystemMessages(null), []);

    const many = [S('核心协议'), S('# 世界观\n魔法世界'), S('# 角色卡\n伊蕾娜'), S('# Live2D 标签'), U('你好'), A('你好呀'), U('只回复OK')];
    const merged = mergeLeadingSystemMessages(many);
    check('8 条 system + 历史 → 只剩 1 条 system', roles(merged), ['system', 'user', 'assistant', 'user']);
    check('system 仍在位置 0', merged[0].role, 'system');
    check('内容一条不少（空行分隔）', merged[0].content, '核心协议\n\n# 世界观\n魔法世界\n\n# 角色卡\n伊蕾娜\n\n# Live2D 标签');
    check('历史消息未被改动', merged.slice(1), [U('你好'), A('你好呀'), U('只回复OK')]);

    const withEmpty = mergeLeadingSystemMessages([S('a'), S('   '), S('b'), U('x')]);
    check('空白的 system 被过滤掉', withEmpty[0].content, 'a\n\nb');
    check('全是空白 system → 合成空串仍占一条（不产生 0 条 system 的怪状态）', roles(mergeLeadingSystemMessages([S(''), S(''), U('x')])), ['system', 'user']);

    const arrayContent = mergeLeadingSystemMessages([S([{ type: 'text', text: '甲' }, { type: 'text', text: '乙' }]), S('丙'), U('x')]);
    check('数组形式的 system 内容也能拍平', arrayContent[0].content, '甲乙\n\n丙');

    const middleSystem = [U('x'), S('s'), U('y')];
    check('system 在中间时不动它（不掩盖别的错误）', roles(mergeLeadingSystemMessages(middleSystem)), ['user', 'system', 'user']);

    const layered = [
        S('核心协议'), S('世界观'), S('角色卡'), S('Live2D 标签指南'), S('会话专属设定'), S('记忆规则'),
        S('图片一致性'), S('配音格式'), S('回合锚点'), S('模型可用表现'), S('水印提示'), S('Agent 权限'),
        U('你好'), A('你好呀'), U('只回复OK'),
    ];
    const layeredMerged = mergeLeadingSystemMessages(layered);
    check('真实分层结构：12 条 system → 1 条', layeredMerged.filter((m) => m.role === 'system').length, 1);
    check('真实分层结构：总条数 15 → 4', layeredMerged.length, 4);
    check('真实分层结构：位置 0 是 system', layeredMerged[0].role, 'system');
    check('真实分层结构：每段内容都还在', layered.every((m) => m.role !== 'system' || layeredMerged[0].content.includes(m.content)), true);
}

// 6. 授权策略三档 + 聊天停止按钮：覆盖手机操作授权的默认值与发送按钮二态（回复中变红色停止）+ 请求可中断；
// TTS 默认走 MiMo（见前端 DOM 引用检查与前端源码）。

async function caseStopAndAuth(c) {
    const html = readFrontend();

    console.log('=== 1. 授权策略：三档 agentAccess ===');
    {
        for (const v of ['strict', 'auto', 'full']) {
            c.ok(new RegExp('name="agentAccess" value="' + v + '"').test(html), `UI 有 ${v} 档`);
        }
        c.ok(/agentAccess: 'strict'/.test(html), '默认设置是最严的 strict');
        c.ok(!/name="agentApproval"/.test(html), '★ 旧的四档 agentApproval UI 已彻底移除');
        c.ok(!/name="agentPermission"/.test(html), '★ 旧的 agentPermission UI 已彻底移除');
        c.ok(/\['strict', 'auto', 'full'\]\.includes\(state\.settings\.agentAccess\)/.test(html)
            || /\['strict', 'auto', 'full'\]/.test(html)
            // 判据放宽为"三档都在合法性清单里"，而不是钉死字面量数组（档位可能增加）。
            || /\['off',\s*'strict',\s*'auto',\s*'full'\]/.test(html)
            || /AGENT_ACCESS_LEVELS\s*=\s*\[[^\]]*'strict'[^\]]*'auto'[^\]]*'full'/.test(html),
            '合法性校验包含三档');
        // off 也是合法档位（关闭电脑操作），但三档校验不能因此缩水成"非空即可"。
        c.ok(/\['off',\s*'strict',\s*'auto',\s*'full'\]/.test(html)
            || /AGENT_ACCESS_LEVELS\s*=\s*\[[^\]]*'off'/.test(html),
            '★ off 也是合法档位（整体关闭电脑操作）');
        // 迁移：computer → full
        c.ok(/legacyPermission === 'computer'\) \? 'full' : 'strict'/.test(html),
            '★ 迁移：旧 computer → full（用户选择的向宽松倒）');
        c.ok(/delete state\.settings\.agentPermission/.test(html)
            && /delete state\.settings\.agentApproval/.test(html),
            '迁移后删掉两个旧字段（否则"哪个才是权威"会含糊）');
        // 切到 full 时必须有一次性后果确认（不能静默开启）
        c.ok(/nextAccess === 'full' && currentAgentAccess\(\) !== 'full'/.test(html),
            '★ 切到「完全访问」时弹一次后果确认');
        c.ok(/不会询问你|都不会再问你/.test(html), '★ 后果说明里点明"这些操作都不会再询问你"');
    }

    console.log('\n=== 2. 聊天停止按钮 ===');
    {
        c.ok(/onclick="handleComposerButtonClick\(\)"/.test(html), '发送按钮走统一入口（不再直连 handleTextSubmit）');
        c.ok(/function handleComposerButtonClick\(\)/.test(html), '有统一入口函数');
        c.ok(/function stopAiReply\(\)/.test(html), '有 stopAiReply');
        c.ok(html.includes('activeReplyAborts'), '有本轮回复的中断器表');
        c.ok(/replyAbort = new AbortController\(\)/.test(html), '每轮回复创建 AbortController');
        c.ok(/signal: replyAbort\.signal/.test(html), 'signal 传给 callAI');
        c.ok(/signal: options\.signal/.test(html), 'callAI 透传给 callChatAPI');
        // 对话出口已换成网关：超时预算与中止信号都由 postProviderChat 承担。
        c.ok(/async function postProviderChat\(body, timeoutMs, onDelta, signal\)/.test(html),
            'postProviderChat 收 timeoutMs / onDelta / signal');
        // 中止信号的合成在 postProviderChat：这里断言外部中止仍被接收，
        // 且计时器语义是「空闲续期」——每读到一块就重置，长回复持续推进不会被整请求上限掐掉。
        c.ok(/signal\.addEventListener\('abort', abortFromExternal/.test(html),
            'postProviderChat 响应外部中止（停止按钮）');
        c.ok(/armIdleTimer\(\);\s*\/\/ 空闲续期/.test(html)
            && /const armIdleTimer = \(\) =>/.test(html),
            '★ 流式读循环逐块续期（空闲超时，不是整请求上限）');
        const requestLayer = readFileSync(path.join(ROOT, 'web', 'js', 'request-json.js'), 'utf8');
        c.ok(/if \(externalSignal\.aborted\) abortFromExternal\(\)/.test(requestLayer),
            'abort 立即生效（已中止时同步触发，不等下一次请求）');
        // 图标二态（DSH 式：同一位置一个图标槽，箭头↔暂停）
        c.ok(/composer-state-icon/.test(html), '有统一的图标槽（不是两个图标叠着切 hidden）');
        c.ok(/COMPOSER_ARROW_SVG/.test(html) && /COMPOSER_PAUSE_SVG/.test(html), '箭头与暂停两套 SVG');
        c.ok(/function swapStopIcons/.test(html), 'swapStopIcons 切换图标');
        c.ok(/is-stopping/.test(html), '有 is-stopping 样式类');
        c.ok(!/#ef4444 !important/.test(html), '停止态不做红色突跳（颜色统一，DSH 式）');
        // 设置迁移：两套旧设置（agentPermission / agentApproval）已合并成三档 agentAccess。
        c.ok(/settingsVersion/.test(html), '有 settingsVersion 迁移标记');
        c.ok(/legacyPermission === 'computer'\) \? 'full' : 'strict'/.test(html),
            '迁移逻辑：旧 computer → full，其余 → strict');
        c.ok(/busy \|\| Boolean\(elements\.initialTextInput\.value\.trim\(\)\)/.test(html), 'busy 时按钮强制可见');
        c.ok(/回复已被用户停止，安静收尾/.test(html), '停止后不弹错误框');
        c.ok(/stopActiveVoicePlayback\(\)/.test(html.replace(/async function stopActiveVoicePlayback[\s\S]*?\n        \}/, '')) ||
           /void stopActiveVoicePlayback\(\);/.test(html), '停止时同步停掉语音');
        // 中断信号现在一路传到网关出口（postProviderChat 的 signal 形参），不再由三套协议各传一次。
        c.ok(/postProviderChat\(proxyBody, resolvedOpts\.timeoutMs, resolvedOpts\.onDelta, resolvedOpts\.signal\)/.test(html),
            '★ 停止信号透传到对话网关');
        c.ok(/signal\.addEventListener\('abort', abortFromExternal/.test(html), '网关请求响应外部 abort（停止按钮）');
    }
}

// 6. 模型级参数：只存覆盖、算法优先模型、思考强度与图片转述模型按模型覆盖、归一化与移除清理。
async function caseModelParams(c) {
    const configSrc = readFileSync(path.join(ROOT, 'web', 'js', 'core-config.js'), 'utf8');
    const chatSrc = readFileSync(path.join(ROOT, 'web', 'js', 'chat.js'), 'utf8');
    const coreChatSrc = readFileSync(path.join(ROOT, 'web', 'js', 'core-chat.js'), 'utf8');
    const capSrc = readWebFile(path.join('js', 'providers-capability.js'));
    const provSrc = readProviders();
    const persistSrc = readFileSync(path.join(ROOT, 'web', 'js', 'persistence.js'), 'utf8');
    const html = readFrontend();

    console.log('\n=== 模型级参数 ===');
    {
        // 行为：chatSamplingOpts 先看请求 settings 上的 modelSampling，再回落全局。
        const sb = makeVmSandbox({ state: { settings: { optTemperature: '0.8', optTopP: '' } } });
        vm.runInContext([
            extractVariable(configSrc, 'CHAT_SAMPLING_FIELDS'),
            extractFnFrom(configSrc, 'normalizeSamplingInput'),
            extractFnFrom(chatSrc, 'chatSamplingOpts'),
        ].join('\n'), sb, { filename: 'chat.js#model-sampling' });
        const sample = (settings) => JSON.stringify(sb.chatSamplingOpts(settings));
        c.ok(sample(null) === JSON.stringify({ temperature: 0.8 }), '★ 无模型覆盖时用全局值');
        const override = { modelSampling: { enabled: true, temperature: { enabled: true, value: 0.3 }, topP: { enabled: false, value: 0.9 } } };
        c.ok(sample(override) === JSON.stringify({ temperature: 0.3 }), '★ 模型覆盖优先，字段关闭 = 不发送');
        const allOff = { modelSampling: { enabled: true, temperature: { enabled: false, value: 1 }, topP: { enabled: false, value: 1 } } };
        c.ok(sample(allOff) === '{}', '★ 模型覆盖打开但字段全关 = 一个都不发');
        const disabled = { modelSampling: { enabled: false, temperature: { enabled: true, value: 0.3 } } };
        c.ok(sample(disabled) === JSON.stringify({ temperature: 0.8 }), '★ 模型覆盖总开关关闭 = 回落全局');
    }
    {
        // 行为：思考强度先看模型覆盖档位，再回落全局；thinking 布尔量由档位派生。
        const sb = makeVmSandbox({ state: { settings: { thinkingEffort: 'high' } } });
        vm.runInContext([
            extractVariable(coreChatSrc, 'THINKING_EFFORTS'),
            extractFnFrom(chatSrc, 'chatThinkingOpts'),
        ].join('\n'), sb, { filename: 'chat.js#model-thinking' });
        const thinking = (settings) => JSON.stringify(sb.chatThinkingOpts(settings));
        c.ok(thinking(null) === JSON.stringify({ thinking: true, thinkingEffort: 'high' }), '★ 无模型覆盖时用全局思考档位');
        c.ok(thinking({ modelThinkingEffort: 'off' }) === JSON.stringify({ thinking: false, thinkingEffort: 'off' }), '★ 模型覆盖 off = 这个模型不思考');
        c.ok(thinking({ modelThinkingEffort: 'max' }) === JSON.stringify({ thinking: true, thinkingEffort: 'max' }), '★ 模型覆盖 max 优先于全局');
    }
    {
        // 行为：归一化收敛脏值；空对表示「明确不使用图片转述」，半截对回落跟随全局。
        const sb = makeVmSandbox({});
        vm.runInContext([
            extractVariable(configSrc, 'CHAT_SAMPLING_FIELDS'),
            extractVariable(coreChatSrc, 'THINKING_EFFORTS'),
            extractFnFrom(configSrc, 'normalizeSamplingInput'),
            extractFnFrom(configSrc, 'normalizeModelSamplingEntry'),
            extractFnFrom(configSrc, 'normalizeModelThinkingEffort'),
            extractFnFrom(configSrc, 'normalizeModelVisionPair'),
            extractFnFrom(configSrc, 'normalizeProviderModelSettings'),
        ].join('\n'), sb, { filename: 'core-config.js#model-params-normalize' });
        const p = { modelSettings: {
            m: { sampling: { enabled: true, temperature: { enabled: true, value: 9 }, topP: { enabled: true, value: 0.5 } }, thinkingEffort: 'max', visionModelPair: { providerId: 'p2', model: 'vl' } },
            empty: { sampling: { enabled: false } },
            bad: 'x',
            half: { visionModelPair: { providerId: 'p2', model: '' } },
            off: { visionModelPair: { providerId: '', model: '' } },
            badEffort: { thinkingEffort: 'ultra' },
        } };
        sb.normalizeProviderModelSettings(p);
        c.ok(Boolean(p.modelSettings && p.modelSettings.m) && p.modelSettings.m.thinkingEffort === 'max', '★ 合法思考档位保留');
        c.ok(Boolean(p.modelSettings && p.modelSettings.m && p.modelSettings.m.visionModelPair)
            && p.modelSettings.m.visionModelPair.providerId === 'p2', '★ 合法转述模型对保留');
        c.ok(Boolean(p.modelSettings && p.modelSettings.off && p.modelSettings.off.visionModelPair)
            && p.modelSettings.off.visionModelPair.providerId === '', '★ 空对保留为「明确不使用」');
        c.ok(!p.modelSettings || !p.modelSettings.half, '★ 半截转述对按无效覆盖丢弃');
        c.ok(!p.modelSettings || !p.modelSettings.badEffort, '★ 非法思考档位丢弃');
        c.ok(Boolean(p.modelSettings && p.modelSettings.m && p.modelSettings.m.sampling)
            && p.modelSettings.m.sampling.temperature.enabled === false, '★ 超范围采样值被禁用');
        c.ok(!p.modelSettings || !p.modelSettings.empty, '★ 未启用的空采样记录不落盘');
        c.ok(!p.modelSettings || !p.modelSettings.bad, '★ 非对象记录被丢弃');
    }
    {
        // 行为：resolveVisionConfig 按当前对话模型取覆盖；空对 = 停用；无覆盖 = 全局。
        const sb = makeVmSandbox({
            state: { settings: {
                chatProviders: [
                    { id: 'p1', baseUrl: 'https://chat.example/v1' },
                    { id: 'p2', baseUrl: 'https://vision.example/v1' },
                ],
                visionEnabled: false, visionProviderId: '', visionModel: '', visionBaseUrl: '', visionApiKey: '',
            } },
            providerSecretConfigured: () => true,
            settingSecretConfigured: () => true,
        });
        vm.runInContext([
            extractFnFrom(coreChatSrc, 'modelSettingsEntry'),
            extractFnFrom(coreChatSrc, 'modelVisionPairOverride'),
            extractFnFrom(coreChatSrc, 'chatProviderById'),
            extractFnFrom(capSrc, 'chatVisionOverride'),
            extractFnFrom(capSrc, 'resolveVisionConfig'),
        ].join('\n'), sb, { filename: 'providers-capability.js#vision-override' });
        const resolve = (settings) => JSON.parse(JSON.stringify(sb.resolveVisionConfig(settings)));
        sb.state.settings.chatProviders[0].modelSettings = { m1: { visionModelPair: { providerId: 'p2', model: 'vl-model' } } };
        let cfg = resolve({ providerId: 'p1', model: 'm1' });
        c.ok(cfg.enabled === true && cfg.model === 'vl-model' && /vision\.example/.test(cfg.baseUrl),
            '★ 模型指定的转述模型优先生效');
        sb.state.settings.chatProviders[0].modelSettings.m1.visionModelPair = { providerId: '', model: '' };
        cfg = resolve({ providerId: 'p1', model: 'm1' });
        c.ok(cfg.enabled === false, '★ 「不使用图片转述」= 停用');
        delete sb.state.settings.chatProviders[0].modelSettings.m1.visionModelPair;
        cfg = resolve({ providerId: 'p1', model: 'm1' });
        c.ok(cfg.enabled === false, '★ 无覆盖且全局未启用 = 停用');
    }
    {
        // 无 Key 的视觉提供商：请求体不再带占位 Key，服务端因此不会发 Authorization。
        const sb = makeVmSandbox({
            state: { settings: {
                chatProviders: [{ id: 'p1', baseUrl: 'http://127.0.0.1:11434/v1' }],
                visionEnabled: true, visionProviderId: 'p1', visionModel: 'm', visionBaseUrl: '', visionApiKey: '',
            } },
            providerSecretConfigured: () => false,
            settingSecretConfigured: () => false,
        });
        vm.runInContext([
            extractFnFrom(coreChatSrc, 'modelSettingsEntry'),
            extractFnFrom(coreChatSrc, 'modelVisionPairOverride'),
            extractFnFrom(coreChatSrc, 'chatProviderById'),
            extractFnFrom(capSrc, 'chatVisionOverride'),
            extractFnFrom(capSrc, 'resolveVisionConfig'),
        ].join('\n'), sb, { filename: 'providers-capability.js#vision-keyless' });
        const cfg = JSON.parse(JSON.stringify(sb.resolveVisionConfig()));
        c.ok(cfg.enabled === true && cfg.key === '' && cfg.keyRef === '',
            '★ 无 Key 的视觉提供商不再发送 sk-no-key 占位凭据');
    }
    {
        // 行为：移除模型同步清掉该模型的参数，以及其它模型把它当转述模型的覆盖。
        const sb = makeVmSandbox({ state: { settings: {} } });
        vm.runInContext([
            extractFnFrom(provSrc, 'clearModelVisionPairRefs'),
            extractFnFrom(provSrc, 'removeChatProviderModelById'),
        ].join('\n'), sb, { filename: 'providers-chat.js#remove-model-params' });
        sb.state.settings = {
            chatProviders: [
                { id: 'p1', models: [], selectedModels: ['m1', 'm2'], modelSettings: { m1: { sampling: { enabled: true } }, m2: { thinkingEffort: 'high' } } },
                { id: 'p2', models: [], selectedModels: ['x1', 'x2'], modelSettings: { x1: { visionModelPair: { providerId: 'p1', model: 'm1' } }, x2: { thinkingEffort: 'high' } } },
            ],
            fallbackChatModels: [],
        };
        sb.removeChatProviderModelById('p1', 'm1');
        const left = sb.state.settings.chatProviders[0].modelSettings;
        const other = sb.state.settings.chatProviders[1].modelSettings;
        c.ok(Boolean(left && !left.m1 && left.m2), '★ 移除模型同步清掉该模型的参数');
        c.ok(Boolean(other && !other.x1 && other.x2), '★ 其它模型指向被删模型的转述绑定一并清掉');
        sb.removeChatProviderModelById('p1', 'm2');
        c.ok(!sb.state.settings.chatProviders[0].modelSettings, '★ 最后一条参数清空后连空表一起删');
        // 删除提供商：清掉所有指向它的转述绑定；同一模型的其它参数保留。
        sb.state.settings.chatProviders = [
            { id: 'p2', modelSettings: {
                x1: { visionModelPair: { providerId: 'p1', model: 'm1' } },
                x2: { thinkingEffort: 'high', visionModelPair: { providerId: 'p3', model: 'y' } },
            } },
            { id: 'p3' },
        ];
        sb.clearModelVisionPairRefs('p1', '');
        const afterProvider = sb.state.settings.chatProviders[0].modelSettings;
        c.ok(Boolean(afterProvider && !afterProvider.x1 && afterProvider.x2), '★ 删除提供商清掉指向它的转述绑定');
        c.ok(Boolean(afterProvider && afterProvider.x2.thinkingEffort === 'high'
            && afterProvider.x2.visionModelPair && afterProvider.x2.visionModelPair.providerId === 'p3'),
        '★ 指向其它提供商的转述绑定与同模型其它参数保留');
    }
    {
        const toSettings = extractFnFrom(coreChatSrc, 'chatProviderToSettings');
        c.ok(/modelSampling/.test(toSettings) && /modelThinkingEffort/.test(toSettings),
            '★ chatProviderToSettings 把模型级采样与思考档位带进请求 settings');
        c.ok(/modelVisionPairOverride/.test(extractFnFrom(capSrc, 'chatVisionOverride')),
            '★ 图片转述配置从模型参数表取');
        c.ok(!/chatSamplingOpts\(\)/.test(chatSrc) && !/chatThinkingOpts\(\)/.test(chatSrc),
            '★ 采样 / 思考调用都传入当前生效的模型 settings');
        c.ok(/normalizeProviderModelSettings\(p\)/.test(persistSrc), '★ 加载设置时归一化模型参数表');
        c.ok(/id="modelParamsOverlay"/.test(html) && /cpc-model-params/.test(html), '★ 我的模型行有「参数」入口，浮层已就位');
        c.ok(/data-mps-thinking-effort/.test(provSrc) && /data-mps-vision-pair/.test(provSrc),
            '★ 浮层含思考强度与图片转述模型两组控件');
        c.ok(/modelParamsOverlay/.test(readWebFile(path.join('css', 'settings.css'))), '浮层样式在 settings.css');
    }
}

// 按命令行参数过滤用例（便于只跑其中一段）
const only = process.argv[2];
const allCases = [
    { name: '对话 API 格式适配器', fn: caseProviders },
    { name: 'Anthropic 请求形状', fn: caseAnthropicRequest },
    { name: '模型列表', fn: caseModelList },
    { name: '思考参数网关兼容', fn: caseThinkingCompat },
    { name: '消息形状合并', fn: caseMessageShape },
    { name: '授权策略与停止按钮', fn: caseStopAndAuth },
    { name: '模型级参数', fn: caseModelParams },
];
const cases = only ? allCases.filter((x) => x.name.includes(only)) : allCases;

await runChecks({
    title: '对话与模型（格式适配 / 请求形状 / 模型列表 / 思考兼容 / 消息合并 / 授权与停止）',
    usage: 'node scripts/check-chat.mjs [用例名子串]',
    cases,
});

void wait; void freePort;
