/* 模型区：五分类导航（对话 / 语音转文字 / 文字转语音 / 嵌入 / 重排序）、概览、
 * 默认模型 / 失败回退 / 图片转述绑定，以及嵌入 / 重排序供应商页。
 * 添加模型的三步向导在 providers-model-add.js。 */
'use strict';

// ---- 嵌入 / 重排序供应商页（原 providers.js 第 841-1025 行） ----
// 嵌入 / 重排序（共用一套单协议列表：接口地址 / Key / 模型 + 获取模型 + 测试）

function renderSimpleProviderPage(kind, resetView) {
    const isEmbedding = kind === 'embedding';
    const listId = isEmbedding ? 'embeddingProviderList' : 'rerankProviderList';
    if (resetView) {
        if (isEmbedding) { embeddingProviderEditingId = ''; embeddingProviderDetailOpen = false; }
        else { rerankProviderEditingId = ''; rerankProviderDetailOpen = false; }
    }
    const editingId = isEmbedding ? embeddingProviderEditingId : rerankProviderEditingId;
    const defaultId = String(isEmbedding ? state.settings.defaultEmbeddingProviderId : state.settings.defaultRerankProviderId || '');
    renderProviderListPage(listId,
        Array.isArray(state.settings[kind + 'Providers']) ? state.settings[kind + 'Providers'] : [],
        defaultId,
        {
            protocolName: (p) => String(p.model || '').trim() + ' · ' + (isEmbedding ? 'OpenAI 兼容 /embeddings' : '通用 /rerank'),
            activeId: editingId,
            onPick: (id) => openSimpleProviderDetail(kind, id),
            onDelete: (id) => { void deleteSimpleProvider(kind, id); }
        });
    if (editingId) {
        const prov = (isEmbedding ? findEmbeddingProviderById(editingId) : findRerankProviderById(editingId));
        if (!prov) {
            if (isEmbedding) { embeddingProviderEditingId = ''; embeddingProviderDetailOpen = false; }
            else { rerankProviderEditingId = ''; rerankProviderDetailOpen = false; }
        } else {
            const title = document.getElementById(isEmbedding ? 'embeddingProviderDetailTitle' : 'rerankProviderDetailTitle');
            if (title) title.textContent = prov.name || (isEmbedding ? '嵌入' : '重排序');
            fillSimpleProviderDetail(kind, prov);
        }
    }
}

function fillSimpleProviderDetail(kind, prov) {
    const isEmbedding = kind === 'embedding';
    const val = (id, v) => { const el = document.getElementById(id); if (el) el.value = v; };
    val(isEmbedding ? 'settingEmbeddingProviderName' : 'settingRerankProviderName', prov.name || '');
    val(isEmbedding ? 'settingEmbeddingBaseUrl' : 'settingRerankBaseUrl', String(prov.baseUrl || ''));
    val(isEmbedding ? 'settingEmbeddingProviderKey' : 'settingRerankProviderKey', getProviderSecret(prov.id));
    val(isEmbedding ? 'settingEmbeddingModel' : 'settingRerankModel', String(prov.model || ''));
    const badge = document.getElementById(isEmbedding ? 'embeddingDefaultBadge' : 'rerankDefaultBadge');
    const currentDefault = String(isEmbedding ? state.settings.defaultEmbeddingProviderId : state.settings.defaultRerankProviderId || '');
    if (badge) badge.textContent = prov.id === currentDefault ? '✓ 当前默认' : '';
}

function commitSimpleProviderDetail(kind) {
    const isEmbedding = kind === 'embedding';
    const detailOpen = isEmbedding ? embeddingProviderDetailOpen : rerankProviderDetailOpen;
    const editingId = isEmbedding ? embeddingProviderEditingId : rerankProviderEditingId;
    if (!detailOpen || !editingId) return;
    const prov = isEmbedding ? findEmbeddingProviderById(editingId) : findRerankProviderById(editingId);
    if (!prov) return;
    const nameId = isEmbedding ? 'settingEmbeddingProviderName' : 'settingRerankProviderName';
    const baseId = isEmbedding ? 'settingEmbeddingBaseUrl' : 'settingRerankBaseUrl';
    const keyId = isEmbedding ? 'settingEmbeddingProviderKey' : 'settingRerankProviderKey';
    const modelId = isEmbedding ? 'settingEmbeddingModel' : 'settingRerankModel';
    const nameInput = document.getElementById(nameId);
    prov.name = (nameInput && nameInput.value.trim()) || '未命名';
    prov.baseUrl = document.getElementById(baseId)?.value.trim() || '';
    const keyInput = document.getElementById(keyId);
    if (keyInput) setProviderSecret(prov.id, keyInput.value);
    prov.model = document.getElementById(modelId)?.value.trim() || '';
}

function openSimpleProviderDetail(kind, id) {
    commitSimpleProviderDetail(kind);
    modelSectionPage = kind;
    if (kind === 'embedding') { embeddingProviderEditingId = id; embeddingProviderDetailOpen = true; }
    else { rerankProviderEditingId = id; rerankProviderDetailOpen = true; }
    renderSimpleProviderPage(kind, false);
    syncModelPageVisibility();
}

function backToSimpleProviderList(kind) {
    commitSimpleProviderDetail(kind);
    if (kind === 'embedding') { embeddingProviderEditingId = ''; embeddingProviderDetailOpen = false; }
    else { rerankProviderEditingId = ''; rerankProviderDetailOpen = false; }
    renderSimpleProviderPage(kind, false);
    syncModelPageVisibility();
}

function addSimpleProvider(kind, initial = {}) {
    commitSimpleProviderDetail(kind);
    const s = state.settings;
    const preset = kind === 'embedding' ? EMBEDDING_PROTOCOL_PRESETS[0] : RERANK_PROTOCOL_PRESETS[0];
    if (!preset) return;
    if (!Array.isArray(s[kind + 'Providers'])) s[kind + 'Providers'] = [];
    const id = newProviderId(kind === 'embedding' ? 'emb' : 'rrk');
    s[kind + 'Providers'].push({
        id,
        name: String(initial.name || '').trim() || preset.name,
        apiFormat: preset.id,
        baseUrl: String(initial.baseUrl || '').trim() || preset.baseUrl || '',
        model: String(initial.model || '').trim() || preset.model || ''
    });
    if (String(initial.apiKey || '').trim()) setProviderSecret(id, initial.apiKey);
    if (!(kind === 'embedding' ? s.defaultEmbeddingProviderId : s.defaultRerankProviderId)) {
        if (kind === 'embedding') s.defaultEmbeddingProviderId = id;
        else s.defaultRerankProviderId = id;
    }
    if (kind === 'embedding') { embeddingProviderEditingId = id; embeddingProviderDetailOpen = true; }
    else { rerankProviderEditingId = id; rerankProviderDetailOpen = true; }
    renderSimpleProviderPage(kind, false);
    syncModelPageVisibility();
    void saveSettings({ silent: true });
}

async function deleteSimpleProvider(kind, id) {
    const s = state.settings;
    const isEmbedding = kind === 'embedding';
    const prov = isEmbedding ? findEmbeddingProviderById(id) : findRerankProviderById(id);
    const ok = await showCustomConfirm('删除「' + ((prov && prov.name) || '未命名') + '」？\n\n它的 API Key 也会一并清掉。');
    if (!ok) return;
    s[kind + 'Providers'] = (s[kind + 'Providers'] || []).filter((p) => p.id !== id);
    if (s.chatProviderKeys && typeof s.chatProviderKeys === 'object') delete s.chatProviderKeys[id];
    if (isEmbedding && s.defaultEmbeddingProviderId === id) s.defaultEmbeddingProviderId = (s.embeddingProviders[0] || {}).id || '';
    if (!isEmbedding && s.defaultRerankProviderId === id) s.defaultRerankProviderId = (s.rerankProviders[0] || {}).id || '';
    if (isEmbedding) { embeddingProviderEditingId = ''; embeddingProviderDetailOpen = false; }
    else { rerankProviderEditingId = ''; rerankProviderDetailOpen = false; }
    renderSimpleProviderPage(kind, false);
    syncModelPageVisibility();
    await saveSettings({ silent: true });
}

function renderEmbeddingProviderPage(resetView) { renderSimpleProviderPage('embedding', resetView); }
function renderRerankProviderPage(resetView) { renderSimpleProviderPage('rerank', resetView); }

/** 「获取模型」：拉 OpenAI 兼容 /models；当前模型名为空时自动落第一个，否则弹列表让用户自己抄。 */
async function fetchSimpleProviderModels(kind) {
    const btn = document.getElementById(kind === 'embedding' ? 'embeddingFetchModelsBtn' : 'rerankFetchModelsBtn');
    commitSimpleProviderDetail(kind);
    const editingId = kind === 'embedding' ? embeddingProviderEditingId : rerankProviderEditingId;
    const prov = kind === 'embedding' ? findEmbeddingProviderById(editingId) : findRerankProviderById(editingId);
    if (!prov || !btn) return;
    const old = btn.textContent;
    btn.disabled = true;
    btn.textContent = '⏳ 获取中…';
    try {
        const models = await fetchModelList(prov.baseUrl, getProviderSecret(prov.id), 'openai-compatible');
        if (!models.length) throw new Error('接口未返回模型列表（data 为空），可能该服务不支持 /models');
        const modelInput = document.getElementById(kind === 'embedding' ? 'settingEmbeddingModel' : 'settingRerankModel');
        if (modelInput && !String(modelInput.value || '').trim()) modelInput.value = models[0];
        showCustomAlert('可用模型（前 30 个）：\n' + models.slice(0, 30).join('\n')
            + (models.length > 30 ? '\n… 共 ' + models.length + ' 个' : ''), '获取模型');
    } catch (err) {
        const detail = String(err?.message || err);
        const isNetwork = /Failed to fetch|NetworkError|Load failed/i.test(detail);
        showCustomAlert('获取模型列表失败：' + detail
            + (isNetwork ? '\n\n（浏览器直连被跨域拦截且本机中转不可用）' : '')
            + '\n\n拉不到列表也可以直接手动填模型名。', '获取模型');
    } finally {
        btn.disabled = false;
        btn.textContent = old;
    }
}

async function testEmbeddingProviderDraft() {
    const btn = document.getElementById('embeddingProviderTest');
    if (!embeddingProviderDetailOpen || !embeddingProviderEditingId) return;
    const prov = findEmbeddingProviderById(embeddingProviderEditingId);
    if (!prov) return;
    await withSettingsTestButton(btn, '测试中…', async () => {
        commitSimpleProviderDetail('embedding');
        const res = await callEmbeddingAPI(['连接测试'], { providerId: prov.id });
        showCustomAlert('嵌入可用：返回 ' + res.embeddings.length + ' 条向量，维度 ' + res.dims + '（模型 ' + res.model + '）。', '嵌入连接正常');
    });
}

async function testRerankProviderDraft() {
    const btn = document.getElementById('rerankProviderTest');
    if (!rerankProviderDetailOpen || !rerankProviderEditingId) return;
    const prov = findRerankProviderById(rerankProviderEditingId);
    if (!prov) return;
    await withSettingsTestButton(btn, '测试中…', async () => {
        commitSimpleProviderDetail('rerank');
        const res = await callRerankAPI('魔女的旅行', [
            '伊蕾娜是《魔女之旅》中的灰之魔女。',
            '今天天气很好，适合出门散步。',
            '扫帚是魔女的常用交通工具。'
        ], { providerId: prov.id });
        showCustomAlert('重排序可用：返回 ' + res.results.length + ' 条结果，最高相关度 '
            + res.results[0].relevanceScore.toFixed(3) + '（模型 ' + res.model + '）。', '重排序连接正常');
    });
}

// ---- 模型区导航 / 概览 / 绑定与回退（原 providers.js 第 1050-1733 行） ----
/** 进模型页时把全部二级编辑态清掉（编辑状态不跨访问、不跨分类保留）。 */
function resetModelProviderPages() {
    clearModelEditingState();
    renderTtsProviderPage(false);
    renderAsrProviderPage(false);
    renderEmbeddingProviderPage(false);
    renderRerankProviderPage(false);
}

// 模型页：五分类常驻导航 + 左列表右详情双栏
// 「模型」是设置面板之外的顶层页面（与记忆页同级）：顶部分类胶囊常驻（对话 / 语音转文字 /
// 文字转语音 / 嵌入 / 重排序）；宽屏左栏列表、右栏详情 —— 未选中时给占位符，
// 对话类的右栏默认是默认模型与回退设置。窄屏上下堆叠。

const MODEL_SECTION_ENTRIES = Object.freeze([
    { key: 'chat', name: '对话', desc: '默认模型、失败回退、图片转述与多套提供商' },
    { key: 'asr', name: '语音转文字', desc: '把说的话转成文字' },
    { key: 'tts', name: '文字转语音', desc: '朗读用哪家服务、什么音色' },
    { key: 'embedding', name: '嵌入', desc: '文本 → 向量（检索与记忆用）' },
    { key: 'rerank', name: '重排序', desc: '按相关度给候选文档排序' }
]);

const MODEL_SECTION_LIST_PANE = Object.freeze({
    chat: 'modelChatListPane',
    asr: 'modelAsrListPane',
    tts: 'modelTtsListPane',
    embedding: 'modelEmbeddingListPane',
    rerank: 'modelRerankListPane'
});

let modelSectionPage = 'chat';

function clearModelEditingState() {
    chatProviderEditingId = '';
    ttsProviderEditingId = '';
    ttsProviderDetailOpen = false;
    asrProviderEditingId = '';
    asrProviderDetailOpen = false;
    embeddingProviderEditingId = '';
    embeddingProviderDetailOpen = false;
    rerankProviderEditingId = '';
    rerankProviderDetailOpen = false;
}

/** 当前分类右栏该显示哪个节点：编辑中 → 它的详情；否则对话 → 默认与回退，其余 → 占位符。 */
function modelDetailNodeId() {
    switch (modelSectionPage) {
        case 'chat': return chatProviderEditingId ? 'chatCardPane' : 'modelDetailPlaceholder';
        case 'tts': return ttsProviderEditingId ? 'ttsProviderDetail' : 'modelDetailPlaceholder';
        case 'asr': return asrProviderEditingId ? 'asrProviderDetail' : 'modelDetailPlaceholder';
        case 'embedding': return embeddingProviderEditingId ? 'embeddingProviderDetail' : 'modelDetailPlaceholder';
        case 'rerank': return rerankProviderEditingId ? 'rerankProviderDetail' : 'modelDetailPlaceholder';
        default: return 'modelDetailPlaceholder';
    }
}

let lastModelDetailId = '';

function syncModelPageVisibility() {
    MODEL_SECTION_ENTRIES.forEach((entry) => {
        const pane = document.getElementById(MODEL_SECTION_LIST_PANE[entry.key]);
        if (!pane) return;
        const visible = modelSectionView === 'providers' && modelFilter === entry.key;
        pane.classList.toggle('hidden', !visible);
        const title = pane.querySelector('.model-pane-title');
        if (title) title.textContent = entry.name;
    });
    const modelTab = document.getElementById('tab-model');
    if (modelSectionView === 'providers') {
        const showId = modelDetailNodeId();
        ['modelDetailPlaceholder', 'chatCardPane', 'ttsProviderDetail', 'asrProviderDetail',
            'embeddingProviderDetail', 'rerankProviderDetail'].forEach((id) => {
            const el = document.getElementById(id);
            if (el) el.classList.toggle('hidden', id !== showId);
        });
        // 换一家提供商时右栏重新入场；同一家重复渲染（输入、保存）不重播，避免打字时整块表单闪。
        if (showId !== lastModelDetailId) {
            lastModelDetailId = showId;
            const detail = document.getElementById('modelPaneDetail');
            if (detail && detail.classList) {
                detail.classList.remove('model-detail-in');
                void detail.offsetWidth;
                detail.classList.add('model-detail-in');
            }
        }
        // 手机窄屏靠这个标记在「列表」与「详情」之间整屏切换：只占位符时不算进了详情，列表必须留原样。
        const body = document.getElementById('modelPageBody');
        if (body) {
            const detailShown = showId !== 'modelDetailPlaceholder';
            const wasDetail = body.classList.contains('is-detail');
            body.classList.toggle('is-detail', detailShown);
            if (modelTab) modelTab.classList.toggle('is-detail', detailShown);
            // 从列表下钻时把内容滚回顶部，否则详情会停在上一次列表的滚动位置。
            if (detailShown && !wasDetail && isMobile()) {
                const content = document.getElementById('settingsContent');
                if (content) content.scrollTop = 0;
            }
        }
    } else {
        document.getElementById('modelPageBody')?.classList.remove('is-detail');
        if (modelTab) modelTab.classList.remove('is-detail');
    }
    renderModelFilterNav();
    renderModelSectionTabs();
    if (modelSectionView === 'overview') renderModelOverview();
}

function renderModelPage() {
    renderModelSectionTabs();
    syncModelViewPanes();
    if (modelSectionView === 'overview') {
        renderModelOverview();
        return;
    }
    if (modelSectionView === 'add') {
        renderModelAddPage();
        return;
    }
    ensureModelProviderSelection();
    // 五类一起渲染：函数本身幂等，详情只填当前编辑中的那一家；“全部”视图要靠它一次铺开五段列表。
    renderChatProviderList();
    renderChatProviderCard();
    renderTtsProviderPage(false);
    renderAsrProviderPage(false);
    renderEmbeddingProviderPage(false);
    renderRerankProviderPage(false);
    syncModelPageVisibility();
    syncModelAddButtons();
}

/** 切到某个分类：先提交当前草稿，再清编辑态 —— 编辑状态不跨分类保留。 */
function showModelPage(key) {
    commitChatProviderDetail();
    commitTtsProviderDetail();
    commitAsrProviderDetail();
    commitSimpleProviderDetail('embedding');
    commitSimpleProviderDetail('rerank');
    clearModelEditingState();
    modelSectionView = 'providers';
    modelFilter = MODEL_SECTION_LIST_PANE[key] ? key : 'chat';
    modelSectionPage = modelFilter;
    renderModelPage();
}

/** 切进「模型」分栏时回到对话分类（与各分类"编辑状态不跨开关保留"一致）。 */
function resetModelSectionPage() {
    // 每次切进「模型」都回到总览：先看当前用谁，再决定去我的模型或使用偏好。
    modelAddState = null;
    document.getElementById('tab-model')?.classList.remove('is-add');
    // 先把详情草稿写回 state，再清编辑态 —— 否则切走再回来，刚填的地址/Key 会丢。
    commitChatProviderDetail();
    commitTtsProviderDetail();
    commitAsrProviderDetail();
    commitSimpleProviderDetail('embedding');
    commitSimpleProviderDetail('rerank');
    clearModelEditingState();
    modelSectionView = 'overview';
    modelFilter = 'chat';
    modelSectionPage = 'chat';
    renderModelPage();
}

/** 手机「我的」深链落到某个设置项时，先把模型页切到它所在的分类。 */
function openModelPageForAnchor(anchorId) {
    const map = {
        chatProviderList: ['providers', 'chat'],
        ttsProviderHome: ['providers', 'tts'],
        asrProviderHome: ['providers', 'asr'],
        embeddingProviderHome: ['providers', 'embedding'],
        rerankProviderHome: ['providers', 'rerank'],
        settingThinkingEffort: ['overview', ''],
        modelGenerationSection: ['overview', ''],
        conversationTuningSection: ['overview', ''],
        memoryRecallSection: ['overview', ''],
        modelOverviewCards: ['overview', '']
    };
    const target = map[anchorId];
    if (!target) return;
    if (target[0] === 'providers') {
        showModelPage(target[1]);
        return;
    }
    modelSectionView = target[0];
    modelFilter = 'chat';
    modelSectionPage = 'chat';
    renderModelPage();
}

/**
 * 某类模型「当前用谁」的一句话摘要。手机「我的」每行直接显示它 ——
 * 不点进去就能知道全家现在用的是什么，这是入口不收起来的前提（收起来反而更难找）。
 */
function describeModelBinding(kind) {
    const s = state.settings;
    const listOf = (k) => (Array.isArray(s[k + 'Providers']) ? s[k + 'Providers'] : []);
    const providerName = (k, id) => {
        const p = listOf(k).find((x) => x.id === String(id || ''));
        return p ? String(p.name || '未命名') : '';
    };
    if (kind === 'chat') {
        const pair = s.defaultChatModel || {};
        const prov = listOf('chat').find((p) => p.id === pair.providerId);
        const n = listOf('chat').length;
        if (!n) return '还没有供应商';
        if (!prov || !pair.model) return n + ' 家供应商 · 未选默认模型';
        return pair.model + ' · ' + n + ' 家供应商';
    }
    if (kind === 'tts') {
        const p = typeof activeTtsProvider === 'function' ? activeTtsProvider() : null;
        return p ? String(p.name || '未命名') : '还没有供应商';
    }
    if (kind === 'asr') {
        const p = typeof activeAsrProvider === 'function' ? activeAsrProvider() : null;
        if (!p) return '不使用云端识别';
        return String(p.name || '未命名');
    }
    if (kind === 'embedding') {
        const raw = String(s.defaultEmbeddingProviderId || '');
        if (typeof isChatModelBinding === 'function' && isChatModelBinding(raw)) {
            const pair = typeof resolveCurrentChatPair === 'function' ? resolveCurrentChatPair() : null;
            return pair ? ('对话模型 · ' + pair.model) : '未启用 · 只按关键词召回';
        }
        const name = providerName('embedding', raw);
        return name || '未启用 · 只按关键词召回';
    }
    if (kind === 'rerank') {
        const raw = String(s.defaultRerankProviderId || '');
        if (typeof isChatModelBinding === 'function' && isChatModelBinding(raw)) {
            const pair = typeof resolveCurrentChatPair === 'function' ? resolveCurrentChatPair() : null;
            return pair ? ('对话模型 · ' + pair.model) : '未启用 · 保持召回顺序';
        }
        const name = providerName('rerank', raw);
        return name || '未启用 · 保持召回顺序';
    }
    return '';
}

/** 手机「我的」模型一行的摘要：与总览同一个口径，避免两处数字对不上。 */
function describeModelOverview() {
    const total = MODEL_SECTION_ENTRIES.reduce((n, entry) => n + modelProviderList(entry.key).length, 0);
    if (!total) return '还没有添加模型';
    const configured = MODEL_SECTION_ENTRIES.filter((entry) => modelCurrentProvider(entry.key)).length;
    return total + ' 个提供商 · ' + configured + ' / 5 类已配置';
}

// 模型两段式：总览 / 我的模型
// 总览负责“用谁”与“怎么用”（绑定卡片 + 生成参数 + 对话与联网），我的模型负责“连接与编辑”，添加是独立弹窗；
// 两段共用一份 state，避免同一绑定出现两套入口各自为政。
let modelSectionView = 'overview';
let modelFilter = 'chat';
const MODEL_VIEW_PANES = Object.freeze({
    overview: 'modelOverviewPane',
    providers: 'modelProvidersPane',
    add: 'modelAddPane'
});

function modelProviderList(kind) {
    const key = kind === 'chat' ? 'chatProviders' : kind + 'Providers';
    return Array.isArray(state.settings[key]) ? state.settings[key] : [];
}

function modelProtocolLabel(kind, provider) {
    if (!provider) return '';
    if (provider._chatFallback) return '对话模型 · 不建议';
    if (kind === 'chat') return (CHAT_API_FORMATS[provider.apiFormat] || {}).label || 'OpenAI 兼容';
    if (kind === 'tts') return (ttsPresetFor(provider) || {}).name || 'TTS';
    if (kind === 'asr') return (asrPresetFor(provider) || {}).name || 'ASR';
    if (kind === 'embedding') return 'OpenAI 兼容 /embeddings';
    return '通用 /rerank';
}

function modelCurrentProvider(kind) {
    const s = state.settings;
    const list = modelProviderList(kind);
    if (kind === 'chat') {
        const pair = s.defaultChatModel || {};
        return list.find((p) => p.id === pair.providerId) || null;
    }
    if (kind === 'tts') {
        // TTS 没有“关闭”语义：默认悬空时和 activeTtsProvider 一样回落第一家。
        return list.find((p) => p.id === String(s.defaultTtsProviderId || '')) || list[0] || null;
    }
    if (kind === 'asr') return list.find((p) => p.id === String(s.defaultAsrProviderId || '')) || null;
    if (kind === 'embedding' || kind === 'rerank') {
        const raw = String((kind === 'embedding' ? s.defaultEmbeddingProviderId : s.defaultRerankProviderId) || '');
        if (isChatCurrentBinding(raw)) {
            const pair = typeof resolveCurrentChatPair === 'function' ? resolveCurrentChatPair() : null;
            return pair ? { id: raw, name: pair.provider.name || '未命名', model: pair.model, _chatFallback: true } : null;
        }
        if (isChatModelBinding(raw)) {
            const pair = parseChatModelBinding(raw);
            if (!pair) return null;
            const cp = (Array.isArray(s.chatProviders) ? s.chatProviders : []).find((p) => p.id === pair.providerId);
            if (cp && pair.model) return { id: raw, name: cp.name || '未命名', model: pair.model, _chatFallback: true };
            return null;
        }
        return list.find((p) => p.id === raw) || null;
    }
    return list.find((p) => p.id === String(s.defaultRerankProviderId || '')) || null;
}

function modelBindingCurrentId(kind) {
    const s = state.settings;
    if (kind === 'chat') return chatModelKey(s.defaultChatModel);
    if (kind === 'tts') return String(s.defaultTtsProviderId || '') || (modelProviderList('tts')[0] || {}).id || '';
    if (kind === 'asr') return String(s.defaultAsrProviderId || '');
    if (kind === 'embedding') return String(s.defaultEmbeddingProviderId || '');
    return String(s.defaultRerankProviderId || '');
}

function renderModelSectionTabs() {
    const tabs = document.getElementById('modelSectionTabs');
    if (tabs) {
        tabs.querySelectorAll('[data-model-view]').forEach((btn) => {
            const on = btn.getAttribute('data-model-view') === modelSectionView;
            btn.classList.toggle('is-active', on);
            btn.setAttribute('aria-selected', on ? 'true' : 'false');
        });
    }
    const count = MODEL_SECTION_ENTRIES.reduce((n, entry) => n + modelProviderList(entry.key).length, 0);
    const countEl = document.getElementById('modelProviderCount');
    if (countEl) countEl.textContent = String(count);
}

function syncModelViewPanes() {
    Object.keys(MODEL_VIEW_PANES).forEach((view) => {
        const pane = document.getElementById(MODEL_VIEW_PANES[view]);
        if (pane) {
            const on = view === modelSectionView;
            pane.classList.toggle('hidden', !on);
            pane.setAttribute('aria-hidden', on ? 'false' : 'true');
        }
    });
    // 添加只属于「我的模型」：总览只做绑定与偏好，页头不放添加入口。
    const addBtn = document.getElementById('modelAddModelBtn');
    if (addBtn) addBtn.classList.toggle('hidden', modelSectionView !== 'providers');
    // 手机顶栏要跟着当前子页写标题；属性变化同时触发 mobile-shell 的观察者。
    const tab = document.getElementById('tab-model');
    if (tab) tab.setAttribute('data-model-view', modelSectionView);
}

function renderModelFilterNav() {
    const box = document.getElementById('modelFilterNav');
    if (!box) return;
    // 五类在同一张卡里各占一段会越加越长；一次只看一类更清楚，故不设聚合视图。
    box.innerHTML = MODEL_SECTION_ENTRIES.map((entry) => {
        const count = modelProviderList(entry.key).length;
        return '<button type="button" class="model-filter-btn' + (modelFilter === entry.key ? ' is-active' : '') + '"'
            + ' data-model-filter="' + entry.key + '" role="tab" aria-selected="' + (modelFilter === entry.key ? 'true' : 'false') + '">'
            + escapeHtml(entry.name) + '<span class="model-filter-count">' + count + '</span></button>';
    }).join('');
}

function closeModelPickers() {
    document.querySelectorAll('.mo-picker-menu').forEach((m) => m.classList.add('hidden'));
    document.querySelectorAll('.mo-picker-btn[aria-expanded="true"]').forEach((b) => b.setAttribute('aria-expanded', 'false'));
}

/** 总览里的下拉：不用原生 select 弹层（它在深色主题里会掉回白底蓝高亮），用同主题的浮层列表。 */
function modelPickerHtml(kind, currentLabel, options, ariaLabel) {
    let lastGroup = '';
    const menu = options.map((o) => {
        const group = o.group || '';
        const head = group && group !== lastGroup
            ? '<div class="mo-picker-group-label">' + escapeHtml(o.groupLabel || group) + '</div>'
            : '';
        lastGroup = group;
        return head + '<button type="button" class="mo-picker-option' + (o.selected ? ' is-selected' : '') + '"'
            + ' role="option" aria-selected="' + (o.selected ? 'true' : 'false') + '" data-mo-value="' + escapeHtml(o.value) + '">'
            + '<span class="mo-picker-option-label">' + escapeHtml(o.label) + '</span>'
            + (o.selected ? '<span class="mo-picker-check" aria-hidden="true">✓</span>' : '')
            + '</button>';
    }).join('');
    return '<div class="mo-picker" data-mo-picker="' + kind + '">'
        + '<button type="button" class="mo-picker-btn" aria-haspopup="listbox" aria-expanded="false" aria-label="' + escapeHtml(ariaLabel) + '">'
        + '<span class="mo-picker-value">' + escapeHtml(currentLabel) + '</span>'
        + '<span class="mo-picker-chev" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 9l6 6 6-6"/></svg></span>'
        + '</button>'
        + '<div class="mo-picker-menu hidden" role="listbox">' + menu + '</div>'
        + '</div>';
}

function renderModelOverview() {
    const box = document.getElementById('modelOverviewCards');
    if (!box) return;
    const s = state.settings;
    const chatProviders = modelProviderList('chat');
    const pairs = chatModelPairOptions(chatProviders);
    const currentKey = chatModelKey(s.defaultChatModel);
    const chatPair = pairs.find((pair) => pair.key === currentKey) || null;
    const chatProvider = chatPair ? chatProviders.find((p) => p.id === chatPair.providerId) : null;

    const chatPickerOptions = pairs.length
        ? pairs.map((pair) => ({ value: pair.key, label: pair.label, selected: pair.key === currentKey }))
        : [{ value: '', label: '未启用', selected: true }];
    // 库里已有模型但默认对已失效（提供商被删 / 模型取消勾选）时给一条显式的「未指定」，
    // 不能让下拉标签悄悄显示第一家 —— 那会让人以为已经在用它。
    if (pairs.length && !chatPair) chatPickerOptions.unshift({ value: '', label: '未指定', selected: true });
    const chatPickerLabel = (chatPickerOptions.find((o) => o.selected) || chatPickerOptions[0]).label;

    const chain = (Array.isArray(s.fallbackChatModels) ? s.fallbackChatModels : [])
        .filter((pair) => pairs.some((p) => p.key === chatModelKey(pair)));
    const fallbackChips = chain.map((pair, index) => {
        const key = chatModelKey(pair);
        const provider = chatProviders.find((p) => p.id === pair.providerId);
        // 顺序即回退优先级：两枚小箭头直接改顺序，比"删掉再添加"少一步，也不把编辑器再开一份。
        const moveBtns = chain.length > 1
            ? '<button type="button" class="mo-fb-move" data-mo-fallback-up="' + escapeHtml(key) + '" aria-label="上移回退模型"' + (index === 0 ? ' disabled' : '') + '>↑</button>'
                + '<button type="button" class="mo-fb-move" data-mo-fallback-down="' + escapeHtml(key) + '" aria-label="下移回退模型"' + (index === chain.length - 1 ? ' disabled' : '') + '>↓</button>'
            : '';
        return '<span class="mo-fb-chip"><span class="mo-fb-num">' + (index + 1) + '</span>'
            + escapeHtml(chatModelLabel(provider, pair.model))
            + moveBtns
            + '<button type="button" class="mo-fb-x" data-mo-fallback-remove="' + escapeHtml(key) + '" aria-label="移除回退模型">×</button></span>';
    }).join('');
    const fallbackCandidates = pairs.filter((pair) => pair.key !== currentKey && !chain.some((c) => chatModelKey(c) === pair.key));
    const fallbackAdd = fallbackCandidates.length
        ? '<div class="mo-picker mo-picker-fb" data-mo-picker="fallback">'
            + '<button type="button" class="mo-picker-btn mo-picker-btn-sm" aria-haspopup="listbox" aria-expanded="false" aria-label="添加回退模型">'
            + '<span class="mo-picker-value">＋ 添加回退</span>'
            + '<span class="mo-picker-chev" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 9l6 6 6-6"/></svg></span>'
            + '</button>'
            + '<div class="mo-picker-menu hidden" role="listbox">'
            + fallbackCandidates.map((pair) => '<button type="button" class="mo-picker-option" role="option" data-mo-value="' + escapeHtml(pair.key) + '">'
                + '<span class="mo-picker-option-label">' + escapeHtml(pair.label) + '</span></button>').join('')
            + '</div></div>'
        : '';

    const cards = MODEL_SECTION_ENTRIES.filter((entry) => entry.key !== 'chat').map((entry) => {
        const kind = entry.key;
        const list = modelProviderList(kind);
        const current = modelCurrentProvider(kind);
        const currentId = modelBindingCurrentId(kind);
        const emptyLabel = kind === 'asr' ? '不使用云端识别'
            : kind === 'embedding' ? '未启用（只按关键词召回）'
                : kind === 'rerank' ? '未启用（保持召回顺序）' : '';
        // 嵌入 / 重排序允许拿对话模型兜底：专用服务不是人人都有，但这条路的成本和效果都不如专用模型。
        // 只给一个「沿用当前对话使用的模型」：逐一列出全家对话模型会让选择器变成第二张模型表，还会在换默认模型后立刻过期。
        const hasChatModels = chatModelPairOptions(chatProviders).length > 0;
        const chatFallbackOptions = (kind === 'embedding' || kind === 'rerank') && hasChatModels
            ? [{
                value: chatCurrentBindingValue(),
                label: '沿用当前对话使用的模型',
                selected: currentId === chatCurrentBindingValue(),
                group: 'chat',
                groupLabel: ''
            }]
            : [];
        const pickerOptions = [];
        if (list.length) {
            if (emptyLabel) pickerOptions.push({ value: '', label: emptyLabel, selected: !currentId });
            list.forEach((p) => pickerOptions.push({
                value: p.id,
                label: (p.name || '未命名') + (p.model ? ' · ' + p.model : ''),
                selected: p.id === currentId
            }));
        } else if (chatFallbackOptions.length) {
            if (emptyLabel) pickerOptions.push({ value: '', label: emptyLabel, selected: !currentId });
        } else {
            pickerOptions.push({ value: '', label: '未启用', selected: true });
        }
        pickerOptions.push(...chatFallbackOptions);
        const pickerLabel = (pickerOptions.find((o) => o.selected) || pickerOptions[0]).label;
        // 不管有没有可选提供商，这一格都保留：空的时候它就是一条「未启用」，仍可点开。
        const control = modelPickerHtml(kind, pickerLabel, pickerOptions, '切换' + entry.name);
        // 一家都没有时状态交给下拉里的「未启用」，不额外挂「未配置」角标。
        const status = current ? '已配置' : (list.length || chatFallbackOptions.length ? '未启用' : '');
        const modelText = current ? escapeHtml(current.model || current.name || '未命名') : (list.length || chatFallbackOptions.length ? '未启用' : '');
        return '<div class="mo-card">'
            + '<div class="mo-card-head"><span class="mo-kind-dot" aria-hidden="true">' + escapeHtml(modelAddKindAvatar(kind)) + '</span><span class="mo-kind-label">' + escapeHtml(entry.name) + '</span>'
            + (status ? '<span class="mo-status' + (current ? '' : ' is-empty') + '">' + status + '</span>' : '')
            + '</div>'
            + '<div class="mo-card-body"><div class="mo-main">'
            + (modelText ? '<div class="mo-model">' + modelText + '</div>' : '')
            + '<div class="mo-sub">' + (current
                ? escapeHtml((current.name || '未命名') + ' · ' + modelProtocolLabel(kind, current))
                : ((list.length || chatFallbackOptions.length) ? '选择要使用的提供商' : '去「我的模型」添加')) + '</div>'
            + '</div><div class="mo-control">' + control + '</div></div></div>';
    }).join('');

    const configured = MODEL_SECTION_ENTRIES.filter((entry) => modelCurrentProvider(entry.key)).length;
    const total = MODEL_SECTION_ENTRIES.reduce((n, entry) => n + modelProviderList(entry.key).length, 0);

    // 图片转述：候选与「默认模型」同一份（提供商 × 已勾选模型），选中即用、选空即停，不单独造开关。
    // 停用时即使还留着 providerId / 模型也不显示成已配置 —— 生效判据是 visionEnabled（visionConfigured）。
    const visionKey = s.visionEnabled === true ? currentVisionPairKey() : '';
    const visionPairs = visionModelPairOptions();
    const visionOptions = [{ value: '', label: '不使用图片转述', selected: !visionKey }]
        .concat(visionPairs.map((o) => ({ value: o.key, label: o.label, selected: o.key === visionKey })));
    const visionPickerLabel = (visionOptions.find((o) => o.selected) || visionOptions[0]).label;
    const visionPair = visionPairs.find((o) => o.key === visionKey) || null;
    const visionProvider = visionPair && visionPair.providerId !== LEGACY_VISION_PROVIDER
        ? chatProviders.find((p) => p.id === visionPair.providerId) : null;
    const visionCard = '<div class="mo-card">'
        + '<div class="mo-card-head"><span class="mo-kind-dot" aria-hidden="true">视</span><span class="mo-kind-label">图片转述</span>'
        + '<span class="mo-status' + (visionPair ? '' : ' is-empty') + '">' + (visionPair ? '已配置' : '未启用') + '</span></div>'
        + '<div class="mo-card-body"><div class="mo-main">'
        + '<div class="mo-model">' + (visionPair ? escapeHtml(visionPair.model || visionPair.label) : '不使用') + '</div>'
        + '<div class="mo-sub">' + (visionPair
            ? escapeHtml((visionProvider ? (visionProvider.name || '未命名') : '独立地址') + ' · 主模型不能识图时替它看图')
            : '纯文本主模型才需要接一个视觉模型') + '</div>'
        + '</div><div class="mo-control">' + modelPickerHtml('vision', visionPickerLabel, visionOptions, '切换图片转述模型') + '</div></div>'
        + '<div id="visionMainModelHint" class="mo-vision-hint"></div></div>';

    box.innerHTML = '<div class="mo-overview-head"><span class="mo-overview-title">当前使用</span>'
        + '<span class="mo-overview-meta">' + total + ' 个提供商 · ' + configured + ' / 5 类已配置</span></div>'
        + '<div class="mo-grid">'
        + '<div class="mo-card">'
        + '<div class="mo-card-head"><span class="mo-kind-dot" aria-hidden="true">' + escapeHtml(modelAddKindAvatar('chat')) + '</span><span class="mo-kind-label">对话</span>'
        + (chatPair ? '<span class="mo-status">已配置</span>' : (pairs.length ? '<span class="mo-status is-empty">未指定</span>' : '')) + '</div>'
        + '<div class="mo-card-body"><div class="mo-main">'
        + (chatPair ? '<div class="mo-model">' + escapeHtml(chatPair.model) + '</div>' : '')
        + '<div class="mo-sub">' + (chatProvider
            ? escapeHtml((chatProvider.name || '未命名') + ' · ' + modelProtocolLabel('chat', chatProvider) + ' · ' + (Array.isArray(chatProvider.selectedModels) ? chatProvider.selectedModels.length : 0) + ' 个可用模型')
            : '先到「我的模型」添加一家对话服务') + '</div>'
        + '</div><div class="mo-control">' + modelPickerHtml('chat', chatPickerLabel, chatPickerOptions, '切换对话模型') + '</div></div>'
        + '<div class="mo-fallback"><span class="mo-fb-label">失败回退</span>'
        + (fallbackChips || '<span class="mo-fb-empty">未设置，默认模型失败时不会自动切换</span>')
        + fallbackAdd + '</div></div>'
        + visionCard
        + cards + '</div>';
    updateVisionMainModelHint();
    renderModelSectionTabs();
}

function modelEditingId(kind) {
    if (kind === 'chat') return chatProviderEditingId;
    if (kind === 'tts') return ttsProviderEditingId;
    if (kind === 'asr') return asrProviderEditingId;
    if (kind === 'embedding') return embeddingProviderEditingId;
    return rerankProviderEditingId;
}

function setModelEditingId(kind, id) {
    if (kind === 'chat') { chatProviderEditingId = id; return; }
    if (kind === 'tts') { ttsProviderEditingId = id; ttsProviderDetailOpen = Boolean(id); return; }
    if (kind === 'asr') { asrProviderEditingId = id; asrProviderDetailOpen = Boolean(id); return; }
    if (kind === 'embedding') { embeddingProviderEditingId = id; embeddingProviderDetailOpen = Boolean(id); return; }
    rerankProviderEditingId = id;
    rerankProviderDetailOpen = Boolean(id);
}

/** 切进“我的模型”时默认选中一家：右栏空着会像页面坏了，尤其是宽屏。 */
function ensureModelProviderSelection() {
    if (modelSectionView !== 'providers') return;
    // 窄屏是“一步一屏”：进「我的模型」先看列表，右栏详情只在点行之后出现；自动选中会把列表直接顶掉。
    if (isMobile()) return;
    const filterKind = modelFilter;
    if (filterKind) {
        modelSectionPage = filterKind;
        if (modelEditingId(filterKind)) return;
        const first = modelProviderList(filterKind)[0];
        if (first) setModelEditingId(filterKind, first.id);
        return;
    }
    if (modelEditingId(modelSectionPage)) return;
    for (const entry of MODEL_SECTION_ENTRIES) {
        const first = modelProviderList(entry.key)[0];
        if (first) {
            modelSectionPage = entry.key;
            setModelEditingId(entry.key, first.id);
            return;
        }
    }
    modelSectionPage = 'chat';
}

function setModelSectionView(view) {
    if (!MODEL_VIEW_PANES[view]) view = 'overview';
    if (view !== 'add') {
        modelAddState = null;
        document.getElementById('tab-model')?.classList.remove('is-add');
    }
    if (modelSectionView === 'providers' && view !== 'providers') {
        commitChatProviderDetail();
        commitTtsProviderDetail();
        commitAsrProviderDetail();
        commitSimpleProviderDetail('embedding');
        commitSimpleProviderDetail('rerank');
    }
    modelSectionView = view;
    if (view === 'providers' && isMobile()) {
        clearModelEditingState();
        modelSectionPage = modelFilter;
    }
    syncModelViewPanes();
    renderModelSectionTabs();
    if (view === 'providers') {
        renderModelPage();
    } else {
        renderModelOverview();
        // 生成参数卡在总览页内：进页就同步开关与滑杆的显隐，不等用户滚到那里才刷新。
        if (typeof syncThinkingModeControls === 'function') syncThinkingModeControls();
        if (typeof syncSamplingControls === 'function') syncSamplingControls(null, true);
    }
    const content = document.getElementById('settingsContent');
    if (content) content.scrollTop = 0;
}

function setModelFilter(filter) {
    commitChatProviderDetail();
    commitTtsProviderDetail();
    commitAsrProviderDetail();
    commitSimpleProviderDetail('embedding');
    commitSimpleProviderDetail('rerank');
    clearModelEditingState();
    modelFilter = MODEL_SECTION_LIST_PANE[filter] ? filter : 'chat';
    modelSectionPage = modelFilter;
    modelSectionView = 'providers';
    renderModelPage();
    const content = document.getElementById('settingsContent');
    if (content) content.scrollTop = 0;
}

async function applyModelBinding(kind, value) {
    const s = state.settings;
    if (kind === 'chat') {
        s.defaultChatModel = parseChatModelKey(value);
    } else if (kind === 'tts') {
        s.defaultTtsProviderId = String(value || '');
    } else if (kind === 'asr') {
        s.defaultAsrProviderId = String(value || '');
    } else if (kind === 'embedding') {
        s.defaultEmbeddingProviderId = String(value || '');
    } else if (kind === 'rerank') {
        s.defaultRerankProviderId = String(value || '');
    } else if (kind === 'vision') {
        // 选中即用、选空即停；「独立地址」是 visionModelPairOptions 里的保留键，
        // 它没有 providerId，地址 / Key / 模型沿用单独填写的那份，不能按"空 = 不使用"清掉。
        const pair = parseChatModelKey(value);
        if (pair.providerId === LEGACY_VISION_PROVIDER) {
            // 独立地址那条只带模型名：清掉 providerId 才会走 visionBaseUrl / visionApiKey。
            s.visionEnabled = true;
            s.visionProviderId = '';
        } else if (pair.providerId && pair.model) {
            s.visionEnabled = true;
            s.visionProviderId = pair.providerId;
            s.visionModel = pair.model;
        } else {
            s.visionEnabled = false;
            s.visionProviderId = '';
            s.visionModel = '';
        }
    }
    // 先把旧控件同步到新值，再保存：saveSettings 会从这些 DOM 读回，晚一步就会把旧值写回去。
    renderChatBindings();
    renderModelOverview();
    await saveSettings({ silent: true });
}

async function addModelFallback(key) {
    const pair = parseChatModelKey(key);
    if (!pair.providerId || !pair.model) return;
    const s = state.settings;
    const chain = Array.isArray(s.fallbackChatModels) ? s.fallbackChatModels.slice() : [];
    if (chain.some((c) => chatModelKey(c) === key)) return;
    if (chatModelKey(s.defaultChatModel) === key) return;
    s.fallbackChatModels = chain.concat([pair]);
    renderChatBindings();
    renderModelOverview();
    await saveSettings({ silent: true });
}

async function removeModelFallback(key) {
    const s = state.settings;
    if (!Array.isArray(s.fallbackChatModels)) return;
    s.fallbackChatModels = s.fallbackChatModels.filter((c) => chatModelKey(c) !== key);
    renderChatBindings();
    renderModelOverview();
    await saveSettings({ silent: true });
}

/** 回退顺序 = 数组顺序；delta 为 -1 上移、1 下移。 */
async function moveModelFallback(key, delta) {
    const s = state.settings;
    const chain = Array.isArray(s.fallbackChatModels) ? s.fallbackChatModels.slice() : [];
    const i = chain.findIndex((c) => chatModelKey(c) === key);
    const j = i + delta;
    if (i < 0 || j < 0 || j >= chain.length) return;
    [chain[i], chain[j]] = [chain[j], chain[i]];
    s.fallbackChatModels = chain;
    renderModelOverview();
    await saveSettings({ silent: true });
}

// ---- 手机顶栏返回：按当前分类回到列表（原 providers.js 第 2305-2312 行） ----
/** 手机顶栏返回键与详情内的「← 返回」走同一出口：回到当前类别的列表。 */
function backFromModelDetail() {
    if (modelSectionPage === 'tts') backToTtsProviderList();
    else if (modelSectionPage === 'asr') backToAsrProviderList();
    else if (modelSectionPage === 'embedding') backToSimpleProviderList('embedding');
    else if (modelSectionPage === 'rerank') backToSimpleProviderList('rerank');
    else backToChatProviderList();
}
