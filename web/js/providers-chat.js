/* 对话供应商设置：模型键 / 下拉、提供商卡片与列表、默认绑定、详情编辑、增删改与连接测试。
 * 提供商列表的共享 UI（图标 / 行 / 列表填充）与模型键工具也在这里，语音与模型区直接复用。
 * 原 providers.js 的对话部分（2026-11 拆分，避免把 3000 行塞在一个文件里）。 */
'use strict';

// ---- 对话提供商：编辑态 / 模型键 / 卡片 / 列表 / 绑定 / 共享列表 UI ----
// 对话提供商的编辑态：'' = 右栏显示「默认模型与回退」；某 id = 右栏显示该提供商的卡片。
let chatProviderEditingId = '';

function resetChatProviderEditing() {
    chatProviderEditingId = '';
}

function chatModelKey(pair) {
    return String(pair && pair.providerId || '') + '|' + String(pair && pair.model || '');
}

function parseChatModelKey(key) {
    const raw = String(key || '');
    const i = raw.indexOf('|');
    if (i < 0) return { providerId: '', model: '' };
    return { providerId: raw.slice(0, i), model: raw.slice(i + 1) };
}

function chatModelLabel(provider, model) {
    return ((provider && (provider.name || '').trim()) || '未命名') + ' · ' + modelDisplayName(provider, model || '未选模型');
}

/** 一级两个下拉的选项清单：每个提供商 × 其勾选的模型。同一对只出现一次（数据里重复勾选过也不重复列出）。 */
function chatModelPairOptions(providers) {
    const out = [];
    const seen = new Set();
    providers.forEach((p) => {
        const selected = Array.isArray(p.selectedModels) ? p.selectedModels : [];
        selected.forEach((raw) => {
            const model = String(raw == null ? '' : raw).trim();
            if (!model) return;
            const key = chatModelKey({ providerId: p.id, model });
            if (seen.has(key)) return;
            seen.add(key);
            out.push({ key, providerId: p.id, model, label: chatModelLabel(p, model) });
        });
    });
    return out;
}

function fillChatProviderSelect(select, pairs, currentKey, emptyLabel) {
    if (!select) return;
    select.innerHTML = '';
    const option = (value, text) => {
        const o = document.createElement('option');
        o.value = value;
        o.textContent = text;
        select.appendChild(o);
    };
    const seen = new Set();
    const unique = (Array.isArray(pairs) ? pairs : []).filter((p) => {
        if (seen.has(p.key)) return false;
        seen.add(p.key);
        return true;
    });
    if (emptyLabel) option('', emptyLabel);
    if (!unique.length && !emptyLabel) option('', '尚无可选模型（点「编辑」添加提供商并勾选模型）');
    unique.forEach((p) => option(p.key, p.label));
    select.value = unique.some((p) => p.key === currentKey) ? currentKey : '';
    if (select.selectedIndex < 0 && select.options.length) select.selectedIndex = 0;
    return select.value;
}

function buildChatProviderBlock(p) {
    const preset = CHAT_API_FORMATS[p.apiFormat] || CHAT_API_FORMATS['openai-compatible'];
    const block = document.createElement('div');
    block.className = 'chat-provider-card';
    block.setAttribute('data-provider-id', p.id || '');
    const formatLabel = preset.label || 'OpenAI 兼容';
    const selectedCount = Array.isArray(p.selectedModels) ? p.selectedModels.length : 0;
    const keyPlaceholder = secretInputPlaceholder(providerSecretConfigured(p.id));
    block.innerHTML = `
        <div class="model-provider-head">
            ${provIconHtml(p.id, p.name)}
            <div class="model-provider-head-copy">
                <div class="model-provider-name">${escapeHtml(p.name || '未命名')}</div>
                <div class="model-provider-chips">
                    <span class="model-provider-chip is-accent">对话</span>
                    <span class="model-provider-chip">${escapeHtml(formatLabel)}</span>
                    <span class="model-provider-chip">${selectedCount} 个模型</span>
                </div>
            </div>
        </div>
        <div class="cpc-grid">
            <div class="is-full">
                <label class="text-xs text-dim mb-1 block">名称</label>
                <input class="cpc-name modal-input text-sm" value="${escapeHtml(p.name || '')}" placeholder="提供商名称（如 DeepSeek / 硅基流动）">
            </div>
            <input class="cpc-format" type="hidden" value="${escapeHtml(p.apiFormat || 'openai-compatible')}">
            <div class="is-full">
                <label class="text-xs text-dim mb-1 block">API Base URL</label>
                <input class="cpc-baseurl modal-input text-sm" type="url" inputmode="url" autocomplete="off" value="${escapeHtml(p.baseUrl || '')}" placeholder="${escapeHtml(preset.defaultBaseUrl)}">
            </div>
            <div class="is-full">
                <label class="text-xs text-dim mb-1 block">API Key（本地服务可留空）</label>
                <input class="cpc-key modal-input text-sm secret-input" type="text" autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" value="" placeholder="${escapeHtml(keyPlaceholder)}" data-secret-ref="provider:${escapeHtml(p.id)}" data-secret-hint="sk-...（只保存在本机）">
            </div>
        </div>
        <div class="cpc-models">
            <div class="cpc-models-head">
                <div>
                    <b class="cpc-models-title">已配置模型</b>
                    <span class="cpc-models-sub">加入后会出现在默认模型与失败回退的选择里</span>
                </div>
            </div>
            <div class="cpc-configured-list"></div>
            <div class="cpc-available-head">
                <b class="cpc-available-title">可选模型</b>
                <div class="cpc-model-tools">
                    <button type="button" class="cpc-fetch btn-secondary text-xs flex-none" title="从该提供商的 API 地址拉取可用模型列表">获取模型</button>
                    <input class="cpc-manual-model modal-input text-sm flex-1 min-w-0" type="text" autocomplete="off" placeholder="输入即筛选模型；完整模型名可点「添加」加入">
                    <button type="button" class="cpc-add-model btn-secondary text-xs flex-none">＋ 添加</button>
                </div>
            </div>
            <div class="cpc-available-list"></div>
        </div>
        <div class="cpc-danger-zone">
            <button type="button" class="cpc-delete btn-secondary text-xs">删除此提供商</button>
        </div>`;
    renderChatProviderModels(block, p);
    // 手动输入框兼当搜索：输入就过滤下面的勾选列表，不必等"获取模型"后自己找。
    const manual = block.querySelector('.cpc-manual-model');
    if (manual) manual.addEventListener('input', () => filterChatProviderModels(block, manual.value));
    const nameInput = block.querySelector('.cpc-name');
    if (nameInput) nameInput.addEventListener('input', () => {
        const label = block.querySelector('.model-provider-name');
        if (label) label.textContent = nameInput.value.trim() || '未命名';
    });
    return block;
}

/** 按子串过滤可选模型列表；已配置模型不受搜索影响。 */
function filterChatProviderModels(block, query) {
    const box = block && block.querySelector('.cpc-available-list');
    if (!box) return;
    const q = String(query || '').trim().toLowerCase();
    let shown = 0;
    box.querySelectorAll('.cpc-available-row').forEach((row) => {
        const name = String(row.getAttribute('data-model-name') || '').toLowerCase();
        const hit = !q || name.includes(q);
        row.style.display = hit ? '' : 'none';
        if (hit) shown += 1;
    });
    const empty = box.querySelector('.cpc-filter-empty');
    if (empty) empty.style.display = (q && shown === 0) ? '' : 'none';
}

// 已配置与可选分两段：候选模型在下面点「＋」搬到上面、点「移除」搬回去；不在同一串 chip 里既勾选又取消。
function renderChatProviderModels(block, p) {
    const configuredBox = block.querySelector('.cpc-configured-list');
    const availableBox = block.querySelector('.cpc-available-list');
    if (!configuredBox || !availableBox) return;
    const selected = Array.isArray(p.selectedModels) ? p.selectedModels.slice() : [];
    const candidates = Array.isArray(p.models) ? p.models : [];
    // 已配置但不在候选清单里的模型也要保留（迁移来的老勾选没有候选清单）。
    const models = Array.from(new Set([...candidates, ...selected]));
    const displayTitle = (m) => {
        const label = modelDisplayName(p, m);
        return label === m ? m : label + ' (' + m + ')';
    };
    configuredBox.innerHTML = selected.length ? selected.map((m) => {
        const entry = modelSettingsEntry(p, m);
        const custom = Boolean(entry && (
            (entry.sampling && entry.sampling.enabled === true)
            || entry.thinkingEffort
            || Object.prototype.hasOwnProperty.call(entry, 'visionModelPair')
        ));
        return '<div class="cpc-configured-row" data-model="' + escapeHtml(m) + '">'
            + '<span class="cpc-configured-name" title="' + escapeHtml(displayTitle(m)) + '">' + escapeHtml(modelDisplayName(p, m)) + '</span>'
            + '<div class="cpc-configured-actions">'
            + '<button type="button" class="btn-secondary text-xs cpc-model-params" data-cpc-model="' + escapeHtml(m) + '" title="单独设置该模型的生成参数与图片转述参数">参数'
            + (custom ? '<span class="cpc-param-dot" aria-hidden="true"></span>' : '') + '</button>'
            + '<button type="button" class="btn-secondary text-xs cpc-test-model" data-cpc-model="' + escapeHtml(m) + '">检测</button>'
            + '<button type="button" class="btn-secondary text-xs cpc-remove-model" data-cpc-model="' + escapeHtml(m) + '" title="移出已配置模型；来自候选清单的模型会回到下方可选模型">移除</button>'
            + '</div></div>';
    }).join('') : '<p class="cpc-models-empty">还没有已配置模型，从下方可选模型里点「＋」加入。</p>';

    const available = models.filter((m) => selected.indexOf(m) === -1);
    // 可选段只负责「加入」：候选清单属于服务商返回的清单，不在这里逐条删除。
    availableBox.innerHTML = available.length ? available.map((m) => '<div class="cpc-available-row" data-model-name="' + escapeHtml(String(m + ' ' + modelDisplayName(p, m)).toLowerCase()) + '">'
        + '<span class="cpc-available-name" title="' + escapeHtml(displayTitle(m)) + '">' + escapeHtml(modelDisplayName(p, m)) + '</span>'
        + '<button type="button" class="cpc-enable-model" data-cpc-model="' + escapeHtml(m) + '" title="加入已配置模型" aria-label="加入已配置模型">＋</button>'
        + '</div>').join('')
        : '<p class="cpc-models-empty">' + (candidates.length ? '所有模型都已加入。' : '还没有候选模型：点「获取模型」拉取，或手动输入添加。') + '</p>';
    // 「输入即筛选」筛空时的说明；平时不占位。
    const none = document.createElement('p');
    none.className = 'cpc-filter-empty cpc-models-empty';
    none.textContent = '没有匹配的模型';
    none.style.display = 'none';
    availableBox.appendChild(none);
}

/** 对话类渲染入口：提供商列表（左栏）+ 提供商卡片（右栏编辑态）。
 *  默认模型/回退/图片转述的绑定在「模型 → 总览」卡片里，这里只做 state 归一与卡片刷新。 */
function renderChatProviderSettings() {
    renderChatProviderList();
    renderChatProviderCard();
    renderChatBindings();
}

function renderChatProviderList() {
    const providers = Array.isArray(state.settings.chatProviders) ? state.settings.chatProviders : [];
    fillProvList(
        document.getElementById('chatProviderList'),
        providers.map((p) => {
            const format = CHAT_API_FORMATS[p.apiFormat] || CHAT_API_FORMATS['openai-compatible'];
            const rawFirstModel = (Array.isArray(p.selectedModels) && p.selectedModels[0])
                || (Array.isArray(p.models) && p.models[0]) || '';
            const firstModel = rawFirstModel ? modelDisplayName(p, rawFirstModel) : '未选模型';
            const isDefault = (state.settings.defaultChatModel || {}).providerId === p.id;
            return {
                id: p.id,
                name: p.name || '未命名',
                desc: (isDefault ? '● 默认 · ' : '') + firstModel + ' · ' + (format.label || 'OpenAI 兼容'),
                active: p.id === chatProviderEditingId,
                onDelete: (id2) => { void deleteChatProviderById(id2); }
            };
        }),
        (id) => openChatProviderDetail(id)
    );
}

/** 对话绑定的状态归一：默认模型 / 回退链里失效的对清掉，再刷新总览的图片转述提示。
 *  控件本体在总览卡片里（自绘下拉 + 回退 chips），这里只负责把 state 收敛到当前提供商库。 */
function renderChatBindings() {
    const s = state.settings;
    const providers = Array.isArray(s.chatProviders) ? s.chatProviders : [];
    if (!Array.isArray(s.fallbackChatModels)) s.fallbackChatModels = [];
    const pairs = chatModelPairOptions(providers);
    const defaultKeyStr = chatModelKey(s.defaultChatModel);
    // 只在"有候选但对不上"时清掉：一家都没配时保留原值，避免设置尚未加载完就把绑定写成空。
    if (pairs.length && !pairs.some((p) => p.key === defaultKeyStr)) {
        s.defaultChatModel = { providerId: '', model: '' };
    }
    const seenFallback = new Set();
    s.fallbackChatModels = (Array.isArray(s.fallbackChatModels) ? s.fallbackChatModels : [])
        .filter((pair) => {
            const key = chatModelKey(pair);
            if (!pairs.some((p) => p.key === key)) return false;
            if (seenFallback.has(key)) return false;
            seenFallback.add(key);
            return true;
        });
    updateVisionMainModelHint();
}

/** 右栏编辑视图：当前编辑中的提供商卡片；没在编辑时保持容器为空（节点显隐由 syncModelPageVisibility 决定）。 */
function renderChatProviderCard() {
    const box = document.getElementById('chatProviderCard');
    const title = document.getElementById('chatCardTitle');
    if (!box) return;
    const prov = chatProviderEditingId ? findChatProviderById(chatProviderEditingId) : null;
    box.innerHTML = '';
    if (!prov) return;
    if (title) title.textContent = prov.name || '未命名';
    box.appendChild(buildChatProviderBlock(prov));
}

// 「列表 → 详情」通用外壳
// 对话 / 语音输出 / 语音输入 / 图片转述都是"先选一个服务商、再配置它"，
//   共用同一套列表行与详情页，免得每个分栏各长一套长得不一样的控件。

const PROV_TONES = ['tone-a', 'tone-b', 'tone-c', 'tone-d', 'tone-e', 'tone-f'];

/** 服务商图标：名称首字 + 按 id 稳定取一个色（没有品牌素材，用首字方块当图标）。 */
function provIconHtml(id, name) {
    const raw = String(name || '').trim();
    const m = raw.match(/[\p{L}\p{N}]/u);
    const ch = m ? m[0].toUpperCase() : '＋';
    const seed = String(id || raw || '?');
    let h = 0;
    for (let i = 0; i < seed.length; i++) h = (h * 31 + seed.charCodeAt(i)) % 997;
    return '<span class="prov-icon ' + PROV_TONES[h % PROV_TONES.length] + '">' + escapeHtml(ch) + '</span>';
}

/** 提供商详情顶部：五类共用同一套「图标 + 名称 + 类别/协议/模型徽标」结构。 */
function modelProviderHeadHtml(provider, opts = {}) {
    const name = String(provider && provider.name || '').trim() || '未命名';
    const chips = [opts.kindLabel, opts.protocolLabel, opts.model].map((text) => String(text || '').trim()).filter(Boolean);
    return '<div class="model-provider-head">'
        + provIconHtml(provider && provider.id, name)
        + '<div class="model-provider-head-copy">'
        + '<div class="model-provider-name">' + escapeHtml(name) + '</div>'
        + '<div class="model-provider-chips">'
        + chips.map((text, index) => '<span class="model-provider-chip' + (index === 0 ? ' is-accent' : '') + '">' + escapeHtml(text) + '</span>').join('')
        + '</div></div></div>';
}

function buildProvRow(opts) {
    const row = document.createElement('button');
    row.type = 'button';
    row.className = 'prov-row'
        + (opts.active ? ' is-active' : '')
        + (opts.disabled ? ' is-disabled' : '')
        + (opts.isNew ? ' is-new' : '');
    row.disabled = !!opts.disabled;
    if (opts.id) row.setAttribute('data-provider-id', opts.id);
    row.innerHTML = provIconHtml(opts.id, opts.isNew ? '' : opts.name)
        + '<span class="prov-copy"><span class="prov-name">' + escapeHtml(opts.name) + '</span>'
        + (opts.desc ? '<span class="prov-desc">' + escapeHtml(opts.desc) + '</span>' : '')
        + '</span>'
        + '<span class="prov-chev" aria-hidden="true">›</span>'
        + (opts.onDelete
            ? '<span class="prov-del" role="button" tabindex="-1" title="删除这个提供商" aria-label="删除这个提供商">'
                + '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 7h16M10 11v6M14 11v6M6 7l1 13a2 2 0 002 2h6a2 2 0 002-2l1-13M9 7V5a2 2 0 012-2h2a2 2 0 012 2v2"/></svg>'
                + '</span>'
            : '');
    if (!opts.disabled && typeof opts.onPick === 'function') {
        row.addEventListener('click', () => opts.onPick(opts.id));
    }
    if (opts.onDelete) {
        // 行内删除不触发行选中：与 AstrBot 的 @click.stop 同一约定
        row.querySelector('.prov-del')?.addEventListener('click', (ev) => {
            ev.stopPropagation();
            opts.onDelete(opts.id);
        });
    }
    return row;
}

/** items: [{ id, name, active, disabled }]；newLabel 有值时在最后追加「新建」一行。 */
function fillProvList(box, items, onPick, newLabel, onNew) {
    if (!box) return;
    box.innerHTML = '';
    if (!items.length && !newLabel) {
        const empty = document.createElement('p');
        empty.className = 'prov-empty';
        empty.textContent = '还没有添加';
        box.appendChild(empty);
    }
    items.forEach((it) => box.appendChild(buildProvRow({ ...it, onPick })));
    if (newLabel) {
        box.appendChild(buildProvRow({ isNew: true, name: newLabel, onPick: () => onNew() }));
    }
}

// 文字转语音 / 语音转文字 / 嵌入 / 重排序：动态提供商「列表 → 详情」
// 与对话模型同一套契约：每类一个提供商数组 + 默认指向；预设协议只在「添加模型」时作为模板出现，
// 列表本身只显示已添加的实例。Key 统一走 getProviderSecret / setProviderSecret（chatProviderKeys 通道）。

let ttsProviderDetailOpen = false;
let ttsProviderEditingId = '';
let asrProviderDetailOpen = false;
let asrProviderEditingId = '';
let embeddingProviderDetailOpen = false;
let embeddingProviderEditingId = '';
let rerankProviderDetailOpen = false;
let rerankProviderEditingId = '';

function findTtsProviderById(id) {
    return (Array.isArray(state.settings.ttsProviders) ? state.settings.ttsProviders : [])
        .find((p) => p.id === id) || null;
}

function findAsrProviderById(id) {
    return (Array.isArray(state.settings.asrProviders) ? state.settings.asrProviders : [])
        .find((p) => p.id === id) || null;
}

function findEmbeddingProviderById(id) {
    return (Array.isArray(state.settings.embeddingProviders) ? state.settings.embeddingProviders : [])
        .find((p) => p.id === id) || null;
}

function findRerankProviderById(id) {
    return (Array.isArray(state.settings.rerankProviders) ? state.settings.rerankProviders : [])
        .find((p) => p.id === id) || null;
}

function ttsPresetFor(provider) {
    const presetId = provider ? String(provider.presetId || '') : '';
    if (presetId) {
        const exact = TTS_PROTOCOL_PRESETS.find((x) => x.id === presetId);
        if (exact) return exact;
    }
    const apiFormat = provider ? String(provider.apiFormat || '') : '';
    return TTS_PROTOCOL_PRESETS.find((x) => (x.protocol || x.id) === apiFormat) || null;
}

function asrPresetFor(provider) {
    const presetId = provider ? String(provider.presetId || '') : '';
    if (presetId) {
        const exact = ASR_PROTOCOL_PRESETS.find((x) => x.id === presetId);
        if (exact) return exact;
    }
    const apiFormat = provider ? String(provider.apiFormat || '') : '';
    return ASR_PROTOCOL_PRESETS.find((x) => (x.protocol || x.id) === apiFormat) || null;
}

function newProviderId(prefix) {
    return 'prov_' + prefix + '_' + Date.now().toString(36) + '_' + Math.random().toString(36).slice(2, 6);
}

// ---- 所有供应商列表共用的渲染与按钮同步 ----
/** 每类列表的公共渲染：● 标默认。详情节点的显隐不在这里做 —— 右栏显示什么由 syncModelPageVisibility 统一决定。 */
function renderProviderListPage(listBoxId, providers, defaultId, opts) {
    const listBox = document.getElementById(listBoxId);
    if (!listBox) return;
    const items = providers.map((p) => ({
        id: p.id,
        name: p.name || '未命名',
        desc: (p.id === defaultId ? '● 默认 · ' : '') + (opts.protocolName(p) || ''),
        active: p.id === (opts.activeId || ''),
        onDelete: opts.onDelete || null
    }));
    fillProvList(listBox, items, opts.onPick);
}

// ---- 对话提供商详情：写回、打开、返回 ----
function findChatProviderById(id) {
    return (Array.isArray(state.settings.chatProviders) ? state.settings.chatProviders : [])
        .find((p) => p.id === id) || null;
}

/** 把详情页里那一个提供商的字段写回 state（切列表 / 返回 / 保存前都要先调它）。 */
function commitChatProviderDetail() {
    if (!chatProviderEditingId) return;
    const block = document.querySelector('#chatProviderCard .chat-provider-card');
    const prov = findChatProviderById(chatProviderEditingId);
    if (!block || !prov) return;
    prov.name = block.querySelector('.cpc-name')?.value.trim() || '未命名';
    prov.apiFormat = block.querySelector('.cpc-format')?.value || prov.apiFormat || 'openai-compatible';
    prov.baseUrl = block.querySelector('.cpc-baseurl')?.value.trim() || '';
    // 候选清单只由「获取模型」和预设写入。把已配置模型反向并进来，会让手工输入、
    // 又从未被服务商返回过的模型在被移除后永远留在可选列表里。
    if (!state.settings.chatProviderKeys || typeof state.settings.chatProviderKeys !== 'object') {
        state.settings.chatProviderKeys = {};
    }
    // 已保存的 Key 不回填；输入框空着 = 不修改，只有编辑过再清空才删。
    commitProviderSecretInput(prov.id, block.querySelector('.cpc-key'));
}

function openChatProviderDetail(id) {
    commitChatProviderDetail();
    chatProviderEditingId = id || '';
    modelSectionPage = 'chat';
    renderChatProviderCard();
    syncModelPageVisibility();
}

function backToChatProviderList() {
    commitChatProviderDetail();
    chatProviderEditingId = '';
    renderChatProviderCard();
    syncModelPageVisibility();
}

// ---- 新建对话提供商 / 从 DOM 读回 ----
function addChatProvider(formatId, initial = {}) {
    commitChatProviderDetail();
    const s = state.settings;
    if (!Array.isArray(s.chatProviders)) s.chatProviders = [];
    formatId = CHAT_API_FORMATS[formatId] ? formatId : 'openai-compatible';
    const preset = CHAT_API_FORMATS[formatId];
    const id = 'prov_' + Date.now().toString(36) + '_' + Math.random().toString(36).slice(2, 6);
    const model = String(initial.model || '').trim();
    const knownModels = Array.isArray(initial.models)
        ? Array.from(new Set(initial.models.map((m) => String(m || '').trim()).filter(Boolean)))
        : [];
    const provider = {
        id,
        name: String(initial.name || '').trim() || ('新供应商 ' + (s.chatProviders.length + 1)),
        apiFormat: formatId,
        baseUrl: String(initial.baseUrl || '').trim() || preset.defaultBaseUrl,
        models: knownModels,
        selectedModels: model ? [model] : []
    };
    const modelNames = normalizeModelNames(initial.modelNames);
    if (Object.keys(modelNames).length) provider.modelNames = modelNames;
    s.chatProviders.push(provider);
    if (String(initial.apiKey || '').trim()) setProviderSecret(id, initial.apiKey);
    if (!s.chatProviderKeys || typeof s.chatProviderKeys !== 'object') s.chatProviderKeys = {};
    chatProviderEditingId = id;
    renderChatProviderCard();
    syncModelPageVisibility();
    void saveSettings({ silent: true });
    // 新供应商直接进卡片：焦点落到名称上，改完就能往下填地址 / Key。
    window.setTimeout(() => {
        const input = document.querySelector('#chatProviderCard .chat-provider-card .cpc-name');
        if (!input) return;
        try { input.focus({ preventScroll: true }); } catch (e) { input.focus(); }
    }, 40);
}

function readChatProvidersFromDom() {
    // 右栏正显示某家的卡片时把它写回 state，再整体读出来。
    //   （刻意不做"逐个 DOM 块合并"：每多开一个页面就得同步一条，正是漏字段的来源。）
    commitChatProviderDetail();
    const s = state.settings;
    return {
        providers: (Array.isArray(s.chatProviders) ? s.chatProviders : []).map((p) => ({ ...p })),
        keys: { ...(s.chatProviderKeys && typeof s.chatProviderKeys === 'object' ? s.chatProviderKeys : {}) }
    };
}

// ---- 连接测试 / 删除 / 编辑态写回 / 事件绑定 ----
async function withSettingsTestButton(button, runningText, callback) {
    if (!button || button.disabled) return;
    const originalText = button.textContent;
    button.disabled = true;
    button.textContent = runningText;
    try { await callback(); }
    catch (error) { showClientApiError(error); }
    finally { button.disabled = false; button.textContent = originalText; }
}

// 块内「测试」：按块内当前值拼草稿发一条极小消息（未保存也能测），maxTokens 给 256 ——
// 思考型模型给太少会全花在 reasoning 上，思考完还能留下可见的 "OK"，测试不会假红。
// 已保存的 Key 不在页面里：框里空着就走 providerId 的 keyRef；
// 只有用户刚输入、还没落盘的草稿 Key 才随请求体直发。
async function testChatProviderBlock(block, btn, model, providerId) {
    const target = String(model || '').trim();
    const keyInput = block.querySelector('.cpc-key');
    const draft = {
        ...state.settings,
        providerId: String(providerId || ''),
        forceInlineKey: secretInputDirty(keyInput),
        apiFormat: block.querySelector('.cpc-format')?.value || 'openai-compatible',
        baseUrl: block.querySelector('.cpc-baseurl')?.value.trim() || '',
        model: target,
        apiKey: String(keyInput && keyInput.value || '').trim()
    };
    await withSettingsTestButton(btn, '测试中…', async () => {
        if (!draft.baseUrl) throw new ClientApiError('APP_BAD_URL', '请先填写 API Base URL');
        if (!draft.model) throw new ClientApiError('APP_BAD_URL', '没有可检测的模型');
        const reply = await callChatAPI([
            { role: 'system', content: '这是连接测试。' },
            { role: 'user', content: '只回复 OK' }
        ], { maxTokens: 256, temperature: 0 }, draft);
        if (!reply.trim()) throw new ClientApiError('UPSTREAM_UNAVAILABLE', '对话接口返回了空内容');
        showCustomAlert(`模型「${target}」连接成功，返回：${reply.trim()}`, '对话连接正常');
    });
}

/** 从这家提供商里移除一个模型：只撤出已配置，默认指向 / 回退链 / 视觉与记忆绑定同步让位。
 *  候选清单归「获取模型」与预设所有：候选里的模型移除后回到下方可选列表；
 *  手工加入的模型不在候选清单里，移除后即从卡片上消失。 */
function removeChatProviderModelById(id, model) {
    const s = state.settings;
    const prov = (s.chatProviders || []).find((p) => p.id === id);
    if (!prov) return;
    prov.selectedModels = (Array.isArray(prov.selectedModels) ? prov.selectedModels : []).filter((m) => m !== model);
    // 模型级参数跟着这一对走：不清掉的话，重新加入同名模型会悄悄继承上次的覆盖值。
    if (prov.modelSettings && typeof prov.modelSettings === 'object') {
        delete prov.modelSettings[model];
        if (!Object.keys(prov.modelSettings).length) delete prov.modelSettings;
    }
    if (s.defaultChatModel && s.defaultChatModel.providerId === id && s.defaultChatModel.model === model) {
        const next = prov.selectedModels[0] || '';
        s.defaultChatModel = next ? { providerId: id, model: next } : { providerId: '', model: '' };
    }
    s.fallbackChatModels = (s.fallbackChatModels || []).filter((c) => !(c.providerId === id && c.model === model));
    if (s.visionProviderId === id && s.visionModel === model) { s.visionProviderId = ''; s.visionModel = ''; }
    if (s.memoryModelPair && s.memoryModelPair.providerId === id && s.memoryModelPair.model === model) s.memoryModelPair = null;
    clearModelVisionPairRefs(id, model);
}

/** 某个「提供商 × 模型」被删时，清掉把这一对当作图片转述模型的其它模型覆盖，避免留下永远走不到的绑定。 */
function clearModelVisionPairRefs(providerId, model) {
    const list = Array.isArray(state.settings.chatProviders) ? state.settings.chatProviders : [];
    for (const p of list) {
        if (!p || !p.modelSettings || typeof p.modelSettings !== 'object') continue;
        for (const key of Object.keys(p.modelSettings)) {
            const entry = p.modelSettings[key];
            const pair = entry && entry.visionModelPair;
            if (!pair || pair.providerId !== providerId) continue;
            if (model && pair.model !== model) continue;
            delete entry.visionModelPair;
            if (!Object.keys(entry).length) delete p.modelSettings[key];
        }
        if (!Object.keys(p.modelSettings).length) delete p.modelSettings;
    }
}

/** 行内删除对话提供商：先提交编辑中的卡片草稿，再清这家（Key / 默认指向 / 回退链 / 视觉与记忆绑定一并清）。 */
async function deleteChatProviderById(id) {
    const s = state.settings;
    const prov = (s.chatProviders || []).find((p) => p.id === id);
    const ok = await showCustomConfirm('删除提供商「' + ((prov && prov.name) || '未命名') + '」？\n\n它的 API Key 与勾选的模型也会一并清掉。');
    if (!ok) return;
    commitChatProviderDetail();
    s.chatProviders = (s.chatProviders || []).filter((p) => p.id !== id);
    clearModelVisionPairRefs(id, '');
    // 置空而不是 delete：空值会作为“显式清空”的草稿发给服务端，服务端才会把已删的 Key 从密钥表清掉。
    setProviderSecret(id, '');
    if (s.defaultChatModel && s.defaultChatModel.providerId === id) s.defaultChatModel = { providerId: '', model: '' };
    s.fallbackChatModels = (s.fallbackChatModels || []).filter((c) => c.providerId !== id);
    if (s.visionProviderId === id) { s.visionProviderId = ''; s.visionModel = ''; }
    if (s.memoryModelPair && s.memoryModelPair.providerId === id) s.memoryModelPair = null;
    // 删掉的是正在编辑的那一家：右栏退回默认视图
    if (chatProviderEditingId === id) chatProviderEditingId = '';
    renderChatProviderSettings();
    syncModelPageVisibility();
    await saveSettings({ silent: true });
}

function applyChatProviderEditorToState() {
    const chat = readChatProvidersFromDom();
    state.settings.chatProviders = chat.providers;
    state.settings.chatProviderKeys = chat.keys;
}

function bindChatProviderSettingsUI() {
    if (typeof bindModelFallbackPanel === 'function') bindModelFallbackPanel();
    if (typeof bindModelParamsPanel === 'function') bindModelParamsPanel();
    // 各详情头的名称随输入即时更新，和对话提供商的卡片头保持一致。
    [
        ['ttsProviderHead', 'settingTtsProviderName'],
        ['asrProviderHead', 'settingAsrProviderName'],
        ['embeddingProviderHead', 'settingEmbeddingProviderName'],
        ['rerankProviderHead', 'settingRerankProviderName']
    ].forEach(([headId, inputId]) => {
        const input = document.getElementById(inputId);
        if (!input) return;
        input.addEventListener('input', () => {
            const nameEl = document.querySelector('#' + headId + ' .model-provider-name');
            if (nameEl) nameEl.textContent = input.value.trim() || '未命名';
        });
    });
    // 对话：右栏卡片上的操作（获取模型 / 手动加模型 / 测试 / 删除）。
    const card = document.getElementById('chatProviderCard');
    if (card) {
        card.addEventListener('click', async (ev) => {
            const block = ev.target.closest('.chat-provider-card');
            if (!block) return;
            const id = block.getAttribute('data-provider-id');
            const s = state.settings;
            if (ev.target.closest('.cpc-fetch')) {
                const btn = ev.target.closest('.cpc-fetch');
                const old = btn.textContent;
                btn.disabled = true;
                btn.textContent = '⏳ 获取中…';
                try {
                    const keyInput = block.querySelector('.cpc-key');
                    const { models, modelNames } = await fetchModelList(
                        block.querySelector('.cpc-baseurl').value,
                        // 已保存的 Key 不回填：空框靠 providerId 走 keyRef，只有刚输入的草稿才 inline。
                        String(keyInput && keyInput.value || ''),
                        block.querySelector('.cpc-format').value,
                        { providerId: id, forceInline: secretInputDirty(keyInput) }
                    );
                    if (!models.length) throw new Error('接口未返回模型列表（data 为空），可能该服务不支持 /models');
                    applyChatProviderEditorToState();
                    const prov = s.chatProviders.find((p) => p.id === id);
                    if (prov) {
                        prov.models = Array.from(new Set([...(prov.models || []), ...models]));
                        prov.modelNames = { ...normalizeModelNames(prov.modelNames), ...modelNames };
                    }
                    renderChatProviderSettings();
                    void saveSettings({ silent: true });
                } catch (err) {
                    showCustomAlert(modelFetchFailureText(err), '获取模型');
                } finally {
                    btn.disabled = false;
                    btn.textContent = old;
                }
                return;
            }
            if (ev.target.closest('.cpc-add-model')) {
                const input = block.querySelector('.cpc-manual-model');
                const model = String(input.value || '').trim();
                if (!model) return;
                applyChatProviderEditorToState();
                const prov = s.chatProviders.find((p) => p.id === id);
                if (prov) {
                    // 手工模型只进「已配置」：它不在服务商返回的候选清单里，
                    // 移除时才会彻底消失，而不是退回「可选模型」继续占位。
                    prov.selectedModels = Array.from(new Set([...(prov.selectedModels || []), model]));
                }
                if (input) input.value = '';
                renderChatProviderSettings();
                void saveSettings({ silent: true });
                return;
            }
            if (ev.target.closest('.cpc-enable-model')) {
                const model = ev.target.closest('.cpc-enable-model').getAttribute('data-cpc-model');
                if (!model) return;
                applyChatProviderEditorToState();
                const prov = s.chatProviders.find((p) => p.id === id);
                if (prov) {
                    prov.selectedModels = Array.from(new Set([...(prov.selectedModels || []), model]));
                }
                renderChatProviderSettings();
                await saveSettings({ silent: true });
                return;
            }
            if (ev.target.closest('.cpc-model-params')) {
                const model = ev.target.closest('.cpc-model-params').getAttribute('data-cpc-model');
                if (!model) return;
                applyChatProviderEditorToState();
                if (typeof openModelParamsPanel === 'function') openModelParamsPanel(id, model);
                return;
            }
            if (ev.target.closest('.cpc-remove-model')) {
                const model = ev.target.closest('.cpc-remove-model').getAttribute('data-cpc-model');
                if (!model) return;
                applyChatProviderEditorToState();
                removeChatProviderModelById(id, model);
                renderChatProviderSettings();
                await saveSettings({ silent: true });
                return;
            }
            if (ev.target.closest('.cpc-test-model')) {
                const model = ev.target.closest('.cpc-test-model').getAttribute('data-cpc-model');
                await testChatProviderBlock(block, ev.target.closest('.cpc-test-model'), model, id);
                return;
            }
            if (ev.target.closest('.cpc-delete')) {
                await deleteChatProviderById(id);
                return;
            }

        });
    }
    // 模型三段式：总览 / 我的模型 / 使用偏好。三段共用同一份 state，切段只换显隐，不重做一套读写。
    document.getElementById('modelSectionTabs')?.addEventListener('click', (ev) => {
        const btn = ev.target.closest('[data-model-view]');
        if (btn) setModelSectionView(btn.getAttribute('data-model-view'));
    });
    document.getElementById('modelFilterNav')?.addEventListener('click', (ev) => {
        const btn = ev.target.closest('[data-model-filter]');
        if (btn) setModelFilter(btn.getAttribute('data-model-filter'));
    });
    document.getElementById('modelAddModelBtn')?.addEventListener('click', () => {
        // 唯一入口：先从类型开始，避免用户忘了自己当前在哪个分类。
        openModelAddPage();
    });
    document.getElementById('modelOverviewCards')?.addEventListener('click', (ev) => {
        const openFallback = ev.target.closest('[data-open-fallback]');
        if (openFallback) { openModelFallbackPanel(); return; }
        const toggle = ev.target.closest('.mo-picker-btn');
        if (toggle) {
            const picker = toggle.closest('.mo-picker');
            const menu = picker ? picker.querySelector('.mo-picker-menu') : null;
            if (!menu) return;
            const willOpen = menu.classList.contains('hidden');
            closeModelPickers();
            if (willOpen) {
                menu.classList.remove('hidden');
                toggle.setAttribute('aria-expanded', 'true');
            }
            return;
        }
        const opt = ev.target.closest('.mo-picker-option');
        if (opt) {
            const picker = opt.closest('.mo-picker');
            const kind = picker ? picker.getAttribute('data-mo-picker') : '';
            const value = opt.getAttribute('data-mo-value') || '';
            closeModelPickers();
            if (kind) void applyModelBinding(kind, value);
        }
    });
    // 浮层菜单不是原生 select，点击空白或按 Esc 要自己收。
    document.addEventListener('click', (ev) => {
        if (!ev.target.closest('.mo-picker')) closeModelPickers();
    });
    document.addEventListener('keydown', (ev) => {
        if (ev.key === 'Escape') closeModelPickers();
    });

    // 添加模型页：三步内的点击与表单输入。协议识别复用 detect* 函数，不经弹窗。
    document.getElementById('modelAddBackBtn')?.addEventListener('click', () => closeModelAddPage());
    document.getElementById('modelAddBody')?.addEventListener('click', (ev) => {
        const kindBtn = ev.target.closest('[data-ma-kind]');
        if (kindBtn && modelAddState) {
            modelAddState.kind = kindBtn.getAttribute('data-ma-kind');
            modelAddState.step = 2;
            renderModelAddPage();
            return;
        }
        const presetBtn = ev.target.closest('[data-ma-preset]');
        if (presetBtn) { applyModelAddPreset(presetBtn.getAttribute('data-ma-preset')); return; }
        if (ev.target.closest('[data-ma-custom]')) { openModelAddCustom(); return; }
        if (ev.target.closest('[data-ma-back]')) {
            if (!modelAddState) return;
            if (modelAddState.step > 1) {
                modelAddState.step -= 1;
                renderModelAddPage();
            } else {
                closeModelAddPage();
            }
            return;
        }
        if (ev.target.closest('[data-ma-submit]')) { void createModelFromAdd(); return; }
        if (ev.target.closest('[data-ma-fetch]')) { void fetchModelAddModels(); return; }
        const chip = ev.target.closest('[data-ma-model]');
        if (chip && modelAddState) {
            modelAddState.model = chip.getAttribute('data-ma-model');
            renderModelAddPage();
        }
    });
    document.getElementById('modelAddBody')?.addEventListener('input', (ev) => {
        const t = ev.target;
        if (!t || !t.matches || !modelAddState) return;
        if (t.matches('[data-ma-name]')) modelAddInput('name', t.value, false);
        // 模型名不触发探测：协议靠 GET /models 判定，与模型名无关。
        else if (t.matches('[data-ma-model-input]')) modelAddInput('model', t.value, false);
        else if (t.matches('[data-ma-url]')) modelAddInput('url', t.value, true);
        // Key 变了要重探测：鉴权失败与成功的结果不同。
        else if (t.matches('[data-ma-key]')) modelAddInput('key', t.value, true);
    });
    document.getElementById('modelAddBody')?.addEventListener('change', (ev) => {
        if (ev.target && ev.target.matches && ev.target.matches('[data-ma-default]') && modelAddState) {
            modelAddState.setDefault = ev.target.checked;
        }
    });

    document.getElementById('chatCardBack')?.addEventListener('click', () => backToChatProviderList());

    // 文字转语音 / 语音转文字 / 嵌入 / 重排序：详情的返回与操作按钮。
    document.getElementById('ttsProviderBack')?.addEventListener('click', () => backToTtsProviderList());
    document.getElementById('asrProviderBack')?.addEventListener('click', () => backToAsrProviderList());
    document.getElementById('embeddingProviderBack')?.addEventListener('click', () => backToSimpleProviderList('embedding'));
    document.getElementById('rerankProviderBack')?.addEventListener('click', () => backToSimpleProviderList('rerank'));
    document.getElementById('ttsProviderTest')?.addEventListener('click', () => { void testTtsProviderDraft(); });
    document.getElementById('ttsProviderDelete')?.addEventListener('click', () => { if (ttsProviderEditingId) void deleteTtsProvider(ttsProviderEditingId); });
    document.getElementById('asrProviderTest')?.addEventListener('click', () => { void testAsrProviderDraft(); });
    document.getElementById('asrProviderDelete')?.addEventListener('click', () => { if (asrProviderEditingId) void deleteAsrProvider(asrProviderEditingId); });
    document.getElementById('embeddingProviderTest')?.addEventListener('click', () => { void testEmbeddingProviderDraft(); });
    document.getElementById('embeddingProviderDelete')?.addEventListener('click', () => { if (embeddingProviderEditingId) void deleteSimpleProvider('embedding', embeddingProviderEditingId); });
    document.getElementById('embeddingFetchModelsBtn')?.addEventListener('click', () => { void fetchSimpleProviderModels('embedding'); });
    document.getElementById('rerankProviderTest')?.addEventListener('click', () => { void testRerankProviderDraft(); });
    document.getElementById('rerankProviderDelete')?.addEventListener('click', () => { if (rerankProviderEditingId) void deleteSimpleProvider('rerank', rerankProviderEditingId); });
    document.getElementById('rerankFetchModelsBtn')?.addEventListener('click', () => { void fetchSimpleProviderModels('rerank'); });

    // 视口宽度变化时重跑双栏显隐同步（窄屏由 CSS 堆叠，这里维持分类导航与节点显隐一致）。
    try {
        const modelMq = window.matchMedia('(max-width: ' + MOBILE_BREAKPOINT + 'px)');
        if (modelMq && modelMq.addEventListener) modelMq.addEventListener('change', () => syncModelPageVisibility());
    } catch (e) { /* 老 WebView 没有 addEventListener 时只在切栏时同步 */ }

    // 分区二级页（手机「我的」拆分栏用）的返回：还原分区到原分栏。
    document.getElementById('settingsSubpageBack')?.addEventListener('click', () => closeSettingsSubpage());
}
