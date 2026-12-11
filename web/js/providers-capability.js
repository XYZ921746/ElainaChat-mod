/* 能力设置表单：视觉（图片转述）、记忆整理模型、联网搜索（Tavily / 自定义源）的回填、
 * 保存与连接测试；设置二级页的节点搬移（桌面分栏 ↔ 手机整页）也在这里。 */
'use strict';

// ---- 图片转述的模型判定与提示 ----
/** 只按名字做一个弱判断，用于把提示说具体；真正结论仍以模型实测缓存为准。 */
function visionModelLooksMultimodal(model) {
    const name = String(model || '').toLowerCase();
    if (!name) return false;
    return /(gpt-4o|gpt-4\.1|gpt-5|\bo[34]\b|gemini|claude-3|claude-4|qwen[^\s]*vl|qwen2\.5-vl|qwen3-vl|glm-4v|glm-4\.5v|pixtral|llava|internvl|minicpm-v|vision|multimodal)/.test(name);
}

/** 提示条跟着「默认模型」走：只有已知能识图时才提醒（平时不占卡片高度）。 */
function updateVisionMainModelHint(modelOverride) {
    const el = document.getElementById('visionMainModelHint');
    if (!el) return;
    let model = modelOverride == null ? '' : String(modelOverride);
    if (modelOverride == null) {
        try { model = String(activeChatSettings().model || ''); } catch (e) { /* 模型层未就绪时按未知处理 */ }
    }
    let verdict = null;
    try { if (typeof cachedModelImageVerdict === 'function') verdict = cachedModelImageVerdict(); } catch (e) { /* 缓存不可读时按未知处理 */ }
    const strong = verdict === true || visionModelLooksMultimodal(model);
    el.classList.toggle('set-note-warn', strong);
    el.innerHTML = strong
        ? '当前默认模型「' + escapeHtml(model || '默认模型') + '」本来就支持查看图片，建议保持「不使用」。'
        : '';
}

// ---- 设置二级页：整块替换分栏内容 ----
// 设置二级页：整块替换分栏内容
// 供应商配置放到 #settingsSubpage 占满内容区，不在卡片里原地展开；
// 返回时把节点移回它原来的位置，卡片恢复成列表。
let settingsSubpageNode = null;
let settingsSubpageOrigin = null;
// 当前二级页是不是「分区二级页」（手机「我的」把同一分栏的分区拆开用）：分区还原后必须保持可见，
// 不能像详情页那样补 hidden —— 否则分区会从分栏里消失。
let settingsSectionSubpageOpen = false;
// 分区二级页里跟在主分区后面的其余分区（如「人设与世界观」同页）：各记原位，关闭时按序还原。
let settingsSectionExtras = [];

function openSettingsSubpage(node) {
    const host = document.getElementById('settingsSubpage');
    const content = document.getElementById('settingsContent');
    if (!host || !content || !node) return;
    if (settingsSubpageNode && settingsSubpageNode !== node) closeSettingsSubpage();
    if (!settingsSubpageNode) {
        settingsSubpageOrigin = { parent: node.parentNode, next: node.nextSibling };
        settingsSubpageNode = node;
    }
    host.appendChild(node);
    node.classList.remove('hidden');
    host.classList.remove('hidden');
    content.classList.add('subpage-open');
    content.scrollTop = 0;
}

// 手机「我的」页把分栏分区装进独立二级页：只显示传入的分区（可多个，人设与世界观本是一起编辑的，同页），
// 返回时原位还原；桌面分区本来就铺开，不走这条。
function openSectionSubpage(sectionIds, title) {
    const ids = Array.isArray(sectionIds) ? sectionIds : [sectionIds];
    const nodes = ids.map((id) => document.getElementById(id)).filter(Boolean);
    if (!nodes.length) return false;
    openSettingsSubpage(nodes[0]);
    if (settingsSubpageNode !== nodes[0]) return false;
    settingsSectionExtras = nodes.slice(1).map((node) => ({
        node,
        parent: node.parentNode,
        next: node.nextSibling,
    }));
    const host = document.getElementById('settingsSubpage');
    settingsSectionExtras.forEach(({ node }) => host.appendChild(node));
    settingsSectionSubpageOpen = true;
    const titleEl = document.getElementById('settingsSubpageTitle');
    if (titleEl) titleEl.textContent = title || '';
    const head = document.getElementById('settingsSubpageHead');
    if (head) head.classList.remove('hidden');
    return true;
}

function closeSectionSubpageHead() {
    settingsSectionSubpageOpen = false;
    settingsSectionExtras.forEach(({ node, parent, next }) => {
        if (parent) parent.insertBefore(node, next && next.parentNode === parent ? next : null);
    });
    settingsSectionExtras = [];
    const head = document.getElementById('settingsSubpageHead');
    if (head) head.classList.add('hidden');
}

function closeSettingsSubpage() {
    const host = document.getElementById('settingsSubpage');
    const content = document.getElementById('settingsContent');
    const node = settingsSubpageNode;
    const isSectionPage = settingsSectionSubpageOpen;
    // 附加分区先还原：主分区的原位锚点可能就指向它（人设的下一个兄弟就是世界观），顺序反了主分区会被追加到分栏末尾。
    closeSectionSubpageHead();
    if (node) {
        const id = node.id;
        const origin = settingsSubpageOrigin;
        if (!isSectionPage) node.classList.add('hidden');
        if (origin && origin.parent) {
            origin.parent.insertBefore(node, origin.next && origin.next.parentNode === origin.parent ? origin.next : null);
        }
        settingsSubpageNode = null;
        settingsSubpageOrigin = null;

    }
    if (host) host.classList.add('hidden');
    if (content) content.classList.remove('subpage-open');
}

// ---- 保存设置时读取所有供应商表单 ----
function readProviderSettingsForm() {
    // 旧的单模型三件套（apiFormat/baseUrl/model/apiKey）已不是表单字段，只作迁移源，原样带过。
    const chat = readChatProvidersFromDom();
    const memoryModelSelect = document.getElementById('settingMemoryModel');
    // 默认模型 / 回退 / 图片转述的控件在总览卡片里，选中即写 state（不经过原生表单），这里直接读 state。
    // 语音四类的详情页正开着时，先把 DOM 草稿写回提供商对象；数组本体随下面的 ...state.settings 带过。
    commitTtsProviderDetail();
    commitAsrProviderDetail();
    commitSimpleProviderDetail('embedding');
    commitSimpleProviderDetail('rerank');
    return {
        ...state.settings,
        apiProvider: DEFAULT_SETTINGS.apiProvider,
        chatProviders: chat.providers,
        chatProviderKeys: chat.keys,
        defaultChatModel: state.settings.defaultChatModel || { providerId: '', model: '' },
        fallbackChatModels: Array.isArray(state.settings.fallbackChatModels) ? state.settings.fallbackChatModels : [],
        // 开关由下拉表达：选了模型 = 开，选「不使用」= 关（显式清绑定）。
        // 「独立地址」是下拉里的保留项：它没有 providerId，不能按"空 = 不使用"处理，否则升级后第一次保存就把它静默关掉。
        visionEnabled: state.settings.visionEnabled === true,
        visionProviderId: String(state.settings.visionProviderId || ''),
        visionModel: String(state.settings.visionModel || ''),
        visionBaseUrl: String(state.settings.visionBaseUrl || ''),
        visionApiKey: String(state.settings.visionApiKey || ''),
        // 记忆整理三态：off = 关闭；'' = 沿用当前对话模型；具体键 = 单独指定的整理模型。控件缺失时保留 state，不误关记忆。
        autoMemory: memoryModelSelect ? memoryModelSelect.value !== 'off' : Boolean(state.settings.autoMemory),
        memoryModelPair: (memoryModelSelect && memoryModelSelect.value && memoryModelSelect.value !== 'off')
            ? parseChatModelKey(memoryModelSelect.value)
            : (memoryModelSelect ? null : (state.settings.memoryModelPair || null))
    };
}

// ---- 视觉 / 记忆模型 / 联网搜索设置与测试 ----
// 联网搜索回填：漏回填的表现是"用户填的 Key 打开设置页就变成空的"，下一次保存就把空值写回去。
function fillTavilySettings() {
    const enabled = state.settings.tavilySearchEnabled === true;
    if (elements.settingTavilyEnabled) elements.settingTavilyEnabled.checked = enabled;
    if (elements.settingSearchProvider) {
        const sel = elements.settingSearchProvider;
        const current = SEARCH_PROVIDERS[state.settings.searchProvider] ? state.settings.searchProvider : DEFAULT_SEARCH_PROVIDER;
        const wanted = Object.keys(SEARCH_PROVIDERS).map((id) => [id, SEARCH_PROVIDERS[id].label]);
        const same = sel.options.length === wanted.length
            && wanted.every(([id, label], i) => sel.options[i] && sel.options[i].value === id && sel.options[i].textContent === label);
        if (!same) {
            sel.innerHTML = '';
            for (const [id, label] of wanted) {
                const opt = document.createElement('option');
                opt.value = id;
                opt.textContent = label;
                sel.appendChild(opt);
            }
        }
        sel.value = current;
    }
    if (elements.settingTavilyMaxResults) {
        elements.settingTavilyMaxResults.value = String(state.settings.tavilyMaxResults || 5);
    }
    if (elements.settingTavilySearchDepth) {
        elements.settingTavilySearchDepth.value = state.settings.tavilySearchDepth === 'advanced' ? 'advanced' : 'basic';
    }
    fillSearchProviderFields();
    if (elements.tavilyFields) elements.tavilyFields.classList.toggle('hidden', !enabled);
    updateTavilyHint();
}

/** 直接填「独立地址 + Key」的视觉配置在提供商池里没有对应项（visionProviderId 为空），
    下拉里用一个保留键代表它，否则升级后它既显示不出来、又会在保存时被当成"不使用"关掉。 */
const LEGACY_VISION_PROVIDER = '__legacy_vision__';

function legacyVisionModel() {
    const s = state.settings;
    if (!String(s.visionBaseUrl || '').trim() || !settingSecretConfigured('visionApiKey')) return '';
    return String(s.visionModel || '').trim();
}

/** 视觉模型下拉：候选与一级「默认模型」同一份（提供商 × 已勾选模型），不另配一套模型名。 */
function visionModelPairOptions() {
    const out = chatModelPairOptions(Array.isArray(state.settings.chatProviders) ? state.settings.chatProviders : []);
    const legacy = legacyVisionModel();
    if (legacy) {
        out.push({
            key: chatModelKey({ providerId: LEGACY_VISION_PROVIDER, model: '' }),
            providerId: LEGACY_VISION_PROVIDER,
            model: '',
            label: '独立地址 · ' + legacy
        });
    }
    return out;
}

/** 当前视觉配置对应的下拉键；只存了模型名（旧数据）时按模型名在库里反查一家。 */
function currentVisionPairKey() {
    const s = state.settings;
    const model = String(s.visionModel || '').trim();
    if (!model) return '';
    const providerId = String(s.visionProviderId || '');
    if (providerId) return chatModelKey({ providerId, model });
    // 没有 providerId 但独立地址可用：只有开关确实开着才算"选中旧配置"，关着时仍显示「不使用」。
    if (legacyVisionModel() && s.visionEnabled === true) {
        return chatModelKey({ providerId: LEGACY_VISION_PROVIDER, model: '' });
    }
    const hit = visionModelPairOptions().find((o) => o.model === model);
    return hit ? hit.key : '';
}

/** 记忆整理模型下拉：off = 关闭；'' = 沿用当前对话模型；其余 = 「对话模型」已勾选的提供商 × 模型。
 *  与「沿用当前对话模型」等价的那一对不单列 —— 同一个模型在同一只下拉里出现两次会被当成重复项。 */
function fillMemoryModelSelect() {
    const select = document.getElementById('settingMemoryModel');
    if (!select) return;
    select.innerHTML = '';
    const seen = new Set();
    const option = (value, text) => {
        const v = String(value == null ? '' : value);
        if (seen.has(v)) return;
        seen.add(v);
        const o = document.createElement('option');
        o.value = v;
        o.textContent = text;
        select.appendChild(o);
    };
    option('off', '关闭');
    option('', '沿用当前对话模型');
    const s = state.settings;
    const defaultKey = chatModelKey(s.defaultChatModel);
    chatModelPairOptions(Array.isArray(s.chatProviders) ? s.chatProviders : []).forEach((p) => {
        if (defaultKey !== '|' && p.key === defaultKey) return;
        option(p.key, p.label);
    });
    if (!s.autoMemory) {
        select.value = 'off';
        return;
    }
    // 存的对失效（提供商被删/模型取消勾选）时不强行选中：显示回落到「沿用当前对话模型」，
    // 请求侧 memoryChatSettings 也按同一口径回落，下次保存顺手把失效对清掉。
    const key = s.memoryModelPair ? chatModelKey(s.memoryModelPair) : '';
    select.value = Array.from(select.options).some((o) => o.value === key) ? key : '';
}

/** 当前对话模型指定的图片转述覆盖：null = 没设置；空对 = 明确不用；有效对 = 用这一对。 */
function chatVisionOverride(chatSettings) {
    const providerId = String(chatSettings && chatSettings.providerId || '');
    const model = String(chatSettings && chatSettings.model || '').trim();
    if (!providerId || !model) return null;
    return modelVisionPairOverride(chatProviderById(providerId), model);
}

/**
 * 图片转述实际用的地址 / Key / 模型：
 * 当前对话模型在「参数」里指定了转述模型时优先用它；明确「不使用」时停用；
 * 没覆盖才回落全局绑定（选中的对话模型提供商，或单独填写的地址与 Key）。
 */
function resolveVisionConfig(chatSettings) {
    const s = state.settings;
    const settings = chatSettings || (typeof effectiveChatSettings === 'function' ? effectiveChatSettings() : null);
    const providers = Array.isArray(s.chatProviders) ? s.chatProviders : [];
    const override = chatVisionOverride(settings);
    if (override && typeof override === 'object') {
        const overrideProviderId = String(override.providerId || '');
        const overrideModel = String(override.model || '').trim();
        if (!overrideProviderId && !overrideModel) {
            return { baseUrl: '', model: '', keyRef: '', key: '', enabled: false, perModel: true };
        }
        const overrideProvider = providers.find((p) => p.id === overrideProviderId);
        const overrideBaseUrl = String(overrideProvider && overrideProvider.baseUrl || '').trim();
        if (overrideProvider && overrideModel && overrideBaseUrl) {
            const hasKey = providerSecretConfigured(overrideProvider.id);
            return {
                baseUrl: overrideBaseUrl,
                model: overrideModel,
                keyRef: hasKey ? 'provider:' + overrideProvider.id : '',
                // 空 Key 是合法配置：服务端只在 Key 非空时发 Authorization，本地 / 免鉴权网关因此可用。
                key: '',
                enabled: true,
                perModel: true
            };
        }
        // 覆盖项失效（提供商被删 / 地址为空 / 模型名为空）：回落全局，不把这个模型静默变成「不可看图」。
    }
    const model = String(s.visionModel || '').trim();
    const providerId = String(s.visionProviderId || '');
    const prov = providerId ? providers.find((p) => p.id === providerId) : null;
    if (prov && model) {
        const hasKey = providerSecretConfigured(prov.id);
        const baseUrl = String(prov.baseUrl || '').trim();
        return {
            baseUrl,
            model,
            // 已保存的 Key 只给 keyRef，页面不取值；没有 Key 的本地服务留空，服务端不会发 Authorization。
            keyRef: hasKey ? 'provider:' + prov.id : '',
            key: '',
            enabled: s.visionEnabled === true && Boolean(baseUrl),
            perModel: false
        };
    }
    const hasKey = settingSecretConfigured('visionApiKey');
    const baseUrl = String(s.visionBaseUrl || '').trim();
    return {
        baseUrl,
        model,
        keyRef: hasKey ? 'setting:visionApiKey' : '',
        key: '',
        enabled: s.visionEnabled === true && Boolean(baseUrl && model),
        perModel: false
    };
}

function visionReady(chatSettings) {
    return resolveVisionConfig(chatSettings).enabled === true;
}

function visionConfigured(chatSettings) {
    return resolveVisionConfig(chatSettings).enabled === true;
}

function fillVisionSettings() {
    updateVisionMainModelHint();
}

// 切服务商前把输入框里尚未保存的 Key 收回它所属那一格，否则切回来时 A 家的 Key 就没了。
let lastSearchProviderId = '';
function stashCurrentSearchKey() {
    const input = elements.settingTavilyApiKey;
    if (!input) return;
    // 必须存到切换前那一家：change 事件触发时 sel.value 已是新服务商，用它会覆盖新家的 Key。
    const id = lastSearchProviderId || DEFAULT_SEARCH_PROVIDER;
    commitSettingSecretInput('searchApiKey_' + id, input);
}

function fillSearchProviderFields() {
    const id = elements.settingSearchProvider?.value || DEFAULT_SEARCH_PROVIDER;
    const def = SEARCH_PROVIDERS[id] || SEARCH_PROVIDERS[DEFAULT_SEARCH_PROVIDER];
    lastSearchProviderId = SEARCH_PROVIDERS[id] ? id : DEFAULT_SEARCH_PROVIDER;
    if (elements.settingTavilyApiKey) {
        const name = 'searchApiKey_' + id;
        elements.settingTavilyApiKey.value = '';
        delete elements.settingTavilyApiKey.dataset.secretDirty;
        elements.settingTavilyApiKey.dataset.secretRef = 'setting:' + name;
        elements.settingTavilyApiKey.dataset.secretHint = def.keyHint || '';
        elements.settingTavilyApiKey.placeholder = secretInputPlaceholder(settingSecretConfigured(name), def.keyHint || '');
    }
    if (elements.searchKeyLabel) elements.searchKeyLabel.textContent = def.label + ' API Key';
    if (elements.searchKeyHint) {
        elements.searchKeyHint.innerHTML = '';
        if (def.keyUrl) {
            elements.searchKeyHint.appendChild(document.createTextNode('在 '));
            const link = document.createElement('code');
            link.className = 'text-dim';
            link.textContent = def.keyUrl;
            elements.searchKeyHint.appendChild(link);
            elements.searchKeyHint.appendChild(document.createTextNode(' 注册后可在控制台拿到 Key。'));
        } else {
            elements.searchKeyHint.appendChild(document.createTextNode('填你自己的搜索服务提供的 Key。'));
        }
        elements.searchKeyHint.appendChild(document.createTextNode((def.freeNote || '') + 'Key 只存在本机。'));
    }
    if (elements.searchProviderHint) {
        elements.searchProviderHint.textContent = def.freeNote || '';
    }
    fillCustomSearchFields(id);
}

function fillCustomSearchFields(id) {
    const isCustom = id === 'custom';
    if (elements.searchCustomFields) elements.searchCustomFields.classList.toggle('hidden', !isCustom);
    if (!isCustom) return;
    if (elements.settingSearchCustomEndpoint) elements.settingSearchCustomEndpoint.value = state.settings.searchCustomEndpoint || '';
    if (elements.settingSearchCustomAuth) elements.settingSearchCustomAuth.value = state.settings.searchCustomAuth || 'bearer';
    if (elements.settingSearchCustomAuthHeader) {
        elements.settingSearchCustomAuthHeader.value = state.settings.searchCustomAuthHeader || 'Authorization';
    }
    if (elements.settingSearchCustomBody) elements.settingSearchCustomBody.value = state.settings.searchCustomBody || '';
    if (elements.settingSearchCustomResultsPath) {
        elements.settingSearchCustomResultsPath.value = state.settings.searchCustomResultsPath || '';
    }
    updateCustomAuthRow();
}

function updateCustomAuthRow() {
    if (!elements.settingSearchCustomHeaderRow || !elements.settingSearchCustomAuth) return;
    elements.settingSearchCustomHeaderRow.classList.toggle('hidden', elements.settingSearchCustomAuth.value !== 'raw');
}

function updateTavilyHint() {
    if (!elements.tavilyHint) return;
    const enabled = elements.settingTavilyEnabled ? elements.settingTavilyEnabled.checked : false;
    // Key 判据看当前服务商那一格的存在表，不看输入框，也不读 Key 原文。
    const id = elements.settingSearchProvider?.value || DEFAULT_SEARCH_PROVIDER;
    const hasKey = settingSecretConfigured('searchApiKey_' + id);
    let text;
    if (!enabled) text = '关着的时候 AI 看不到这个能力，也不会发起任何搜索请求。';
    else if (!hasKey) text = '已打开，但还没填 Key —— 现在 AI 仍然搜不了，填上之后立刻可用。';
    else text = '已就绪：AI 觉得需要查最新信息时会自己搜一次，并把结果当作资料回答（会注明出处）。';
    elements.tavilyHint.textContent = text;
}

// 测一次搜索服务商：必须真发一次查询（没有公开 /health，"Key 有效"与"还有额度"也是两件事）。
// 不抛 ClientApiError：那套文案是给对话模型用的（Base URL / 模型名），搜索既没有也不该去改。
async function testTavilyConnection() {
    await withSettingsTestButton(elements.testTavilyBtn, '测试中…', async () => {
        const id = elements.settingSearchProvider?.value || DEFAULT_SEARCH_PROVIDER;
        const def = SEARCH_PROVIDERS[id] || SEARCH_PROVIDERS[DEFAULT_SEARCH_PROVIDER];
        const key = String(document.getElementById('settingTavilyApiKey')?.value || '').trim();
        // 输入框不回填已保存的 Key：空框 + 已保存 = 用 keyRef 测，不算“没填”。
        if (!key && !settingSecretConfigured('searchApiKey_' + id)) {
            showCustomAlert('请先填写 ' + def.label + ' 的 API Key。', '还没填 Key');
            return;
        }
        const endpoint = resolveSearchEndpoint(def);
        if (!endpoint) {
            showCustomAlert('请先在下面填写自定义搜索源的地址（https:// 开头）。', '还没填地址');
            return;
        }
        if (!/^https:\/\//i.test(endpoint)) {
            showCustomAlert('自定义搜索源的地址必须以 https:// 开头。\n\nKey 会随请求发出去，明文 http 等于把 Key 交给链路上的任何人。', '地址不安全');
            return;
        }
        let result;
        try {
            result = await postProviderProxy('search', {
                provider: id,
                ...providerKeyPayload('setting:searchApiKey_' + id, key, secretInputDirty(document.getElementById('settingTavilyApiKey'))),
                query: '连接测试',
                maxResults: 1,
                depth: 'basic',
                endpoint: id === 'custom' ? endpoint : '',
                auth: state.settings.searchCustomAuth,
                authHeader: state.settings.searchCustomAuthHeader,
                bodyTemplate: state.settings.searchCustomBody,
                resultsPath: state.settings.searchCustomResultsPath
            }, 20000);
        } catch (err) {
            const altId = alternateSearchProviderId(id);
            showCustomAlert(
                def.label + ' 连不上：\n' + String((err && err.message) || err)
                + '\n\n' + (altId
                    ? '可以直接把「搜索服务商」换成 ' + SEARCH_PROVIDERS[altId].label + '（你已经填过它的 Key）。'
                    : '换个网络环境再试，或在下面换一家服务商并填上它的 Key。'),
                def.label + ' 连不上'
            );
            return;
        }
        const status = Number(result.status) || 0;
        if (!result.ok) {
            const detail = String(result.message || ('HTTP ' + result.httpStatus)).slice(0, 300);
            const info = describeSearchFailure(status, detail, def);
            const altId = alternateSearchProviderId(id);
            const advice = info.switchable && altId
                ? '\n\n可以先把「搜索服务商」换成 ' + SEARCH_PROVIDERS[altId].label + '（你已经填过它的 Key），那边还有额度就能继续搜。'
                : (info.switchable ? '\n\n换一家服务商并填上它的 Key 就能继续搜。' : '');
            showCustomAlert(
                def.label + ' 返回 HTTP ' + (status || '?') + (info.hint ? '\n\n' + info.hint : '')
                + (detail ? '\n\n服务商返回：' + detail : '') + advice,
                info.switchable ? '这一家暂时用不了' : '测试失败'
            );
            return;
        }
        const count = (Array.isArray(result.payload?.items) ? result.payload.items : []).length;
        showCustomAlert(def.label + ' 可用，测试查询返回了 ' + count + ' 条结果。', '联网搜索正常');
    });
}
