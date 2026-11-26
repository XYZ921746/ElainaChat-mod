// 数据持久化：会话 / 分类 / 收藏 / 金句 / 设置 / API 密钥 / 角色卡的读写与迁移。
'use strict';

// 统一走 window.Store（见 web/js/store.js）：data/ 是唯一权威存储，内存缓存只是它的投影。
// 不能用 localStorage：用户删掉 data/ 后数据会从 localStorage 被同步回去。

// 会话按 id 增量写入：只提交改动过的会话，服务端并集合并。
// 不能整表写 —— 两台设备并发写时，后写的一方会把自己缓存里没有的条目覆盖掉
// （实测会把对方新建的对话移进回收站）。
//
// 这里记「上一次保存时的快照」，靠与当前状态的差集推断本次改了哪几条：
// 新增与改动的按 id 提交，消失的显式声明删除。这样既不用改动所有调用点
// （它们只调 saveConversations），又能得到正确的增量。
let convSavedSnapshot = null;   // Map<id, JSON 串>

function saveConversations() {
    const list = Array.isArray(state.conversations) ? state.conversations : [];
    const now = new Map();
    for (const conv of list) {
        if (!conv || !conv.id) continue;
        now.set(String(conv.id), JSON.stringify(conv));
    }

    const order = list.filter(c => c && c.id).map(c => String(c.id));

    // 首次保存（或远端合并/导入后基线被清空）：把当前全部当作新增提交。
    // 服务端按 id 合并，重复提交同一份内容不会产生重复条目。
    const prev = convSavedSnapshot;
    if (!prev) {
        for (const conv of list) {
            if (conv && conv.id) Store.stageConversation(conv);
        }
        Store.setConversationOrder(order);
        convSavedSnapshot = now;
        return;
    }

    for (const conv of list) {
        if (!conv || !conv.id) continue;
        const id = String(conv.id);
        if (prev.get(id) !== now.get(id)) Store.stageConversation(conv);
    }
    // 消失的会话显式声明删除：不能靠「数组里没有它」让服务端推断 ——
    // 本机没同步到的别人新建的会话同样不在数组里，那样会把它删掉。
    for (const id of prev.keys()) {
        if (!now.has(id)) Store.deleteConversation(id);
    }
    Store.setConversationOrder(order);
    convSavedSnapshot = now;
}

/** 丢掉增量基线：远端合并 / 导入之后本地状态整体换了，下一次保存要把全部条目重交一遍。 */
function resetConversationSaveBaseline() {
    convSavedSnapshot = null;
}

/* 会话删除墓碑：{ id: 删除时间(ms) }。
   服务端对会话做按 id 合并（多端/多标签不再互相整表覆盖），合并语义下「不在本次提交里」
   已经不能表达「删掉了」—— 它同样表示「这台设备还没见过那条」。所以删除必须显式留痕：
   写一条墓碑，服务端据此删；保留 30 天，够覆盖任何设备的离线期。 */
const CONV_TOMBSTONE_KEY = 'elaina_open_conv_tombstones';
const CONV_TOMBSTONE_TTL_MS = 30 * 24 * 60 * 60 * 1000;

function readConversationTombstones() {
    try {
        const raw = JSON.parse(Store.getItem(CONV_TOMBSTONE_KEY) || '{}');
        if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {};
        const now = Date.now();
        const out = {};
        for (const id of Object.keys(raw)) {
            const at = Number(raw[id]);
            if (id && Number.isFinite(at) && now - at < CONV_TOMBSTONE_TTL_MS) out[id] = at;
        }
        return out;
    } catch (e) { return {}; }
}

function markConversationsDeleted(ids) {
    const list = (Array.isArray(ids) ? ids : [ids]).map((v) => String(v || '')).filter(Boolean);
    if (!list.length) return;
    const map = readConversationTombstones();
    const now = Date.now();
    list.forEach((id) => { map[id] = now; });
    try { Store.setItem(CONV_TOMBSTONE_KEY, JSON.stringify(map)); } catch (e) { /* 存不下时仍会整表写回，删除不丢 */ }
}

function clearConversationTombstones(ids) {
    const list = (Array.isArray(ids) ? ids : [ids]).map((v) => String(v || '')).filter(Boolean);
    if (!list.length) return;
    const map = readConversationTombstones();
    let changed = false;
    list.forEach((id) => { if (id in map) { delete map[id]; changed = true; } });
    if (!changed) return;
    try { Store.setItem(CONV_TOMBSTONE_KEY, JSON.stringify(map)); } catch (e) { /* 忽略 */ }
}

/** 本地应用墓碑：把「已被删、但服务端还没同步到本机」的会话从内存状态里剔除。
    离线删除后重启时，服务端的会话列表仍带着那条 —— 只发墓碑不本地过滤，它会在界面上复活。 */
function applyConversationTombstonesToState() {
    const map = readConversationTombstones();
    const ids = Object.keys(map);
    if (!ids.length) return;
    const removed = [];
    state.conversations = state.conversations.filter((c) => {
        if (!c || !c.id) return true;
        const deletedAt = map[String(c.id)];
        if (!deletedAt) return true;
        // 墓碑不早于会话的 updatedAt 才认为该删（之后又被编辑过的保留，与服务端同口径）。
        const updatedAt = Date.parse(c.updatedAt || '') || 0;
        if (deletedAt < updatedAt) return true;
        removed.push(String(c.id));
        return false;
    });
    // 只对「本次真的剔掉了」的会话补发增量删除：墓碑会留 30 天，
    // 对早已不在列表里的 id 反复发删除只是白占带宽。
    removed.forEach((id) => Store.deleteConversation(id));
}
function saveCategories() {
    Store.setItem('elaina_open_categories', JSON.stringify(state.categories));
}
function saveFavorites() {
    Store.setItem('elaina_open_favorites', JSON.stringify(state.favorites));
}
function persistSettings() {
    // API Key 一律不进 data/，只存密钥库（APK 走 Android Keystore，Web 走 store 里的密钥表）。
    // 按 API_SECRET_NAMES 全量剔除：写死键名会漏掉后加的密钥名，明文写进设置还会随同步外发。
    const safeSettings = { ...state.settings };
    API_SECRET_NAMES.forEach((name) => { delete safeSettings[name]; });
    Store.setItem('elaina_open_settings', JSON.stringify(safeSettings));
}
function getNativeSecretsPlugin() {
    // 原生密钥插件只在 APK 的 Capacitor 里注册；Web 上自然为 undefined，不需再判断平台（D5）。
    return window.Capacitor?.Plugins?.ByokSecrets || null;
}
/** Web 密钥表原文（对象）：服务端/页面迁移可能把旧设置包里的 Key 转存在这里，
    APK 原生通道读不到的名字要从这里补。 */
function readWebSecretsObject() {
    try {
        const parsed = JSON.parse(Store.getItem('elainachat_open_api_secrets') || '{}');
        return (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) ? parsed : {};
    } catch {
        return {};
    }
}
/** Web 密钥表 → 内存（只读） */
function readWebApiSecretsIntoState() {
    const parsed = readWebSecretsObject();
    API_SECRET_NAMES.forEach(name => { state.settings[name] = String(parsed?.[name] || ''); });
}
/** 多设备同步只重读密钥，不跑迁移：迁移会 persistSettings，同步时重跑会把本地刚排进队列的设置包冲掉。 */
function reloadApiSecretsFromStore() {
    if (getNativeSecretsPlugin()) {
        void loadApiSecrets().then(syncNativeSecretsWithStore).catch(() => { /* 读不到就保留现值，下次同步再试 */ });
        return;
    }
    readWebApiSecretsIntoState();
    restoreObjectSecrets();
}

/* 把密钥值归一成可比对的文本：chatProviderKeys 在磁盘上是 JSON 串、在内存里是对象，
   且两端写入方（页面 JSON.stringify 与 Go marshalCompact）的键序不同，
   直接比字符串会把"键序不同、内容相同"误判成有变化。顶层键排序后比较消除键序差异。 */
function canonicalSecretText(value) {
    if (value && typeof value === 'object') {
        return JSON.stringify(value, Object.keys(value).sort());
    }
    const text = String(value ?? '').trim();
    try {
        const parsed = JSON.parse(text);
        if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
            return JSON.stringify(parsed, Object.keys(parsed).sort());
        }
    } catch (e) { /* 非 JSON：按普通字符串比 */ }
    return text;
}

/* 多设备同步只落到磁盘密钥表，APK 的 Keystore 不会自己跟上（回填只补空）：
   远端换过的 Key 在本机 Keystore 里还是旧值，下一次快照同步又把旧值推回服务端
   —— 表现为"桌面换了 Key，手机还在用旧的、还继续计费"。
   同步落地是一个明确的用户动作，此刻磁盘表就是远端权威，这里做差量写透：
   - 值不同（含显式空值 ''）→ setSecret 写进 Keystore，换 Key 与删 Key 都随同步生效；
   - 磁盘表里"没提及"的名字不动（远端没配过的 Key 不会清掉本机的）。
   非 inline：等启动回填结束后再比对，拿到的是回填后的最新值。 */
async function syncNativeSecretsWithStore() {
    const stored = readWebSecretsObject();
    const changed = {};
    API_SECRET_NAMES.forEach((name) => {
        if (!Object.prototype.hasOwnProperty.call(stored, name)) return;
        const incoming = stored[name];
        if (canonicalSecretText(incoming) !== canonicalSecretText(state.settings[name])) {
            changed[name] = incoming;
        }
    });
    if (Object.keys(changed).length) {
        try {
            await saveApiSecrets(changed);
            console.info('[BYOK] 已把多设备同步的密钥写透进 Keystore（' + Object.keys(changed).length + ' 项）');
        } catch (e) {
            console.warn('[BYOK] 同步密钥写透 Keystore 失败（下次同步重试）', e);
        }
    }
}
/* 原生密钥库的回填是异步的：回填没落地时 state.settings 里还是空值，
   这中间任何一次「保存模型设置」都会把空值写回密钥库（等于清空 Key）。
   写入方必须等最近一次回填结束再取值；迁移函数在回填流程内部调用自己，
   带 inline 标记绕开等待，否则就是自己等自己。 */
let nativeSecretsBackfill = Promise.resolve();

/* Keystore 解不开（SECRET_UNREADABLE）的名字：读取失败 ≠ Key 为空，
   同步给服务端时必须跳过 —— 把它当空值发出去会把磁盘表里还存在的 Key 清掉。 */
const unreadableSecretNames = new Set();

/* 一个密钥名是否有「真实的值」。不能只看字符串非空：chatProviderKeys 是 JSON 串，
   空壳 `{"prov_x":""}` / `{}` 都是非空字符串，但它不承载任何 Key。
   把它当"有值"会让回填永久跳过 —— 表现为「只有 provider keys 丢了，apiKey 反而正常」，
   因为 apiKey 是空串、回填能进，而 chatProviderKeys 的旧空壳挡住了它自己。 */
function secretHasValue(name, value) {
    if (value === undefined || value === null) return false;
    const text = String(value).trim();
    if (!text) return false;
    if (name !== 'chatProviderKeys') return true;
    try {
        const parsed = JSON.parse(text);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return false;
        return Object.values(parsed).some((v) => String(v === undefined || v === null ? '' : v).trim() !== '');
    } catch (e) {
        return false;
    }
}

async function loadApiSecrets() {
    const run = doLoadApiSecrets();
    nativeSecretsBackfill = run;
    return run;
}

async function doLoadApiSecrets() {
    const nativePlugin = getNativeSecretsPlugin();
    if (nativePlugin?.getSecret) {
        const unreadable = [];
        const values = await Promise.all(API_SECRET_NAMES.map(async name => {
            try { return [name, String((await nativePlugin.getSecret({ name }))?.value || '')]; }
            catch (error) {
                // 读取失败 ≠ Key 为空：返回空串会让启动流程用空值覆盖用户填好的 Key（如白名单漏配）。
                // 返回 null 表示"这项读不到"，下面按名字过滤，设置里已有的值不会被冲掉。
                // 密钥库解不开（Keystore 密钥失效）是用户必须知道的事：不提示的话，
                // 用户只会看到"某个服务的 Key 空了"，不知道是自己没填还是程序丢了。
                if (String(error?.code || '') === 'SECRET_UNREADABLE') {
                    unreadable.push(name);
                    unreadableSecretNames.add(name);
                }
                else console.warn(`[BYOK] 无法读取 ${name}，保留现有值`, error);
                return null;
            }
        }));
        const resolved = Object.fromEntries(values.filter(Boolean));
        // 服务端 / 页面迁移会把旧设置包里内嵌的 Key 转进 Store 密钥表；Keystore 还没有的名字
        // 从这里补，并回填进 Keystore。Store 那份不删：它仍是 Web 端与多设备同步的权威。
        const stored = readWebSecretsObject();
        const backfill = {};
        API_SECRET_NAMES.forEach((name) => {
            if (secretHasValue(name, resolved[name])) return;
            const value = stored[name];
            if (secretHasValue(name, value)) backfill[name] = String(value);
        });
        if (Object.keys(backfill).length) {
            try {
                await saveApiSecrets(backfill, { inline: true });
                console.info('[BYOK] 已把 Store 密钥表里的 Key 回填进 Keystore（' + Object.keys(backfill).length + ' 项）');
            } catch (error) {
                console.warn('[BYOK] 密钥回填 Keystore 失败（下次启动重试，Store 那份仍在）', error);
            }
        }
        Object.assign(state.settings, resolved);
        Object.assign(state.settings, backfill);
        // 有名字解不开时必须说清是哪几个：用户只看到「Key 变空」无从判断是自己没填还是程序丢了。
        // 密文已被原生层隔离保留，重填会覆盖它，所以提示的下一步就是重填。
        if (unreadable.length) {
            const names = unreadable.join('、');
            console.warn('[BYOK] 以下密钥无法解密，需要重新填写：' + names);
            try {
                if (typeof showToast === 'function') {
                    showToast('有 ' + unreadable.length + ' 项 API Key 无法解密（' + names + '），请到设置里重新填写',
                        { kind: 'danger', duration: 15000 });
                }
            } catch (e) { /* 提示失败不影响启动 */ }
        }
    } else {
        // Web 版：API Key 按用户选择存进 data/（store.js 持久化到 data/store.json）。
        readWebApiSecretsIntoState();
    }
    restoreObjectSecrets();
    // 密钥读完后再跑老配置共用凭据迁移：上面的赋值会把新键覆盖成空值。
    // 只在 loadApiSecrets 末尾调用一次：loadSettings 会被多设备同步反复调用，放那里会重复落盘。
    await migrateLegacySharedMimoCredentials();
    await migrateLegacySharedAsrKey();
    migrateLegacyChatProviderSettings();
    await migrateLegacyTtsAsrProviders();
    // 迁移可能补出了新 Key：同步给服务端，代理侧 keyRef 才拿得到。
    await syncSecretsToServer(true);
}

// 密钥表里唯一的对象值条目 chatProviderKeys：落盘时是 JSON 串，赋回 settings 后解析成对象。
function restoreObjectSecrets() {
    try {
        const raw = state.settings.chatProviderKeys;
        state.settings.chatProviderKeys = (raw && typeof raw === 'object')
            ? raw
            : (JSON.parse(String(raw || '{}') || '{}') || {});
    } catch {
        state.settings.chatProviderKeys = {};
    }
    if (!state.settings.chatProviderKeys || typeof state.settings.chatProviderKeys !== 'object') {
        state.settings.chatProviderKeys = {};
    }
}

// 老的「单模型配置」（baseUrl/apiKey/model 三个平铺字段）合成第一张提供商卡。
// 必须在 loadApiSecrets 末尾：apiKey 是密钥通道回填的，早了拿到的是空值；且只在列表为空时跑一次。
function migrateLegacyChatProviderSettings() {
    const s = state.settings;
    if (!Array.isArray(s.chatProviders)) s.chatProviders = [];
    if (!s.chatProviders.length) {
        const baseUrl = String(s.baseUrl || '').trim();
        const model = String(s.model || '').trim();
        if (baseUrl || model) {
            const id = 'prov_' + Date.now().toString(36) + '_' + Math.random().toString(36).slice(2, 6);
            s.chatProviders = [{
                id,
                name: '默认',
                apiFormat: CHAT_API_FORMATS[s.apiFormat] ? s.apiFormat : 'openai-compatible',
                baseUrl,
                model,
                models: [],
                selectedModels: model ? [model] : []
            }];
            s.chatProviderKeys = { [id]: String(s.apiKey || '') };
        }
    }
    // 单一「调用模型」→ 可勾选模型列表（selectedModels）；旧字段 model 只作迁移源。
    s.chatProviders.forEach((p) => {
        if (!p) return;
        if (!Array.isArray(p.selectedModels)) {
            p.selectedModels = String(p.model || '').trim() ? [String(p.model).trim()] : [];
        }
        // 模型名去空白、去重：同一对重复勾选会让所有「提供商 × 模型」下拉出现两个一样的选项。
        p.selectedModels = Array.from(new Set(p.selectedModels.map((m) => String(m || '').trim()).filter(Boolean)));
        if (!Array.isArray(p.models)) p.models = [];
        p.models = Array.from(new Set(p.models.map((m) => String(m || '').trim()).filter(Boolean)));
    });
    // 默认模型按「提供商×模型」对指向；旧的卡级 id 迁移成对。
    const validPair = (pair) => {
        if (!pair || !pair.providerId) return null;
        const prov = s.chatProviders.find((p) => p.id === pair.providerId);
        if (!prov) return null;
        const model = String(pair.model || '').trim();
        return model ? { providerId: pair.providerId, model } : null;
    };
    let def = validPair(s.defaultChatModel);
    if (!def) {
        const pid = String(s.defaultChatProviderId || '');
        const prov = s.chatProviders.find((p) => p.id === pid) || s.chatProviders[0] || null;
        def = prov
            ? { providerId: prov.id, model: (prov.selectedModels && prov.selectedModels[0]) || String(prov.model || '') }
            : { providerId: '', model: '' };
        if (!def.model) def = { providerId: '', model: '' };
    }
    s.defaultChatModel = def;
    s.defaultChatProviderId = def.providerId;
    // 回退链：旧的卡级有序 id → 有序「提供商×模型」对（各取该卡的第一个勾选模型）。
    if (!Array.isArray(s.fallbackChatModels)) {
        const ids = Array.isArray(s.fallbackChatProviderIds) ? s.fallbackChatProviderIds : [];
        s.fallbackChatModels = ids
            .map((id) => {
                const prov = s.chatProviders.find((p) => p.id === id);
                if (!prov) return null;
                const model = (prov.selectedModels && prov.selectedModels[0]) || String(prov.model || '');
                return model ? { providerId: id, model } : null;
            })
            .filter(Boolean);
    }
    delete s.fallbackChatProviderIds;
    // 链里失效/未勾选的模型在读取侧剔除，这里只保证形态正确。
    if (!s.chatProviderKeys || typeof s.chatProviderKeys !== 'object') s.chatProviderKeys = {};
}

// 老平铺的语音配置（每家协议一组平铺字段 + 单选 ttsProvider / asrProvider）合成动态提供商列表里的条目：
// 有 Key 的协议各合成一条（Key 挪进 chatProviderKeys 统一通道），老单选指向的那条设为默认。
// 必须在 loadApiSecrets 末尾跑：平铺 Key 是密钥通道回填的，早了拿到的是空值；合成出的 Key 也要立刻写回密钥库，否则设置标记已置位、Key 却只留在内存。
async function migrateLegacyTtsAsrProviders() {
    const s = state.settings;
    if (!s.chatProviderKeys || typeof s.chatProviderKeys !== 'object') s.chatProviderKeys = {};
    if (s.ttsProviderMigrated !== true) {
        const list = Array.isArray(s.ttsProviders) ? s.ttsProviders : [];
        const legacy = {
            mimo: { baseUrl: s.mimoTtsBaseUrl, model: s.mimoTtsModel, voice: s.mimoTtsVoice, voiceDesignPrompt: s.mimoTtsVoiceDesignPrompt, key: s.mimoTtsApiKey },
            'openai-tts': { baseUrl: s.openaiTtsBaseUrl, model: s.openaiTtsModel, voice: s.openaiTtsVoice, key: s.openaiTtsApiKey },
            minimax: { baseUrl: '', model: s.minimaxModel, voice: s.minimaxVoice, key: s.minimaxApiKey },
            dashscope: { baseUrl: '', model: s.dashscopeTtsModel, voice: s.dashscopeTtsVoice, key: s.dashscopeApiKey }
        };
        TTS_PROTOCOL_PRESETS.forEach((preset) => {
            const old = legacy[preset.id] || {};
            const key = String(old.key || '').trim();
            if (!key) return;
            const id = 'prov_tts_' + preset.id;
            if (list.some((p) => p.id === id)) return;
            list.push({
                id,
                name: preset.name,
                apiFormat: preset.id,
                baseUrl: String(old.baseUrl || preset.baseUrl || '').trim(),
                model: String(old.model || preset.model || '').trim(),
                voice: String(old.voice || preset.voice || '').trim(),
                voiceDesignPrompt: String(old.voiceDesignPrompt || '').trim()
            });
            s.chatProviderKeys[id] = key;
        });
        s.ttsProviders = list;
        const active = String(s.ttsProvider || '');
        s.defaultTtsProviderId = (list.find((p) => p.apiFormat === active) || list[0] || {}).id || '';
        s.ttsProviderMigrated = true;
    }
    if (s.asrProviderMigrated !== true) {
        const list = Array.isArray(s.asrProviders) ? s.asrProviders : [];
        const active = String(s.asrProvider || '');
        const preset = ASR_PROTOCOL_PRESETS.find((p) => p.id === active);
        const key = active === 'aliyun' ? String(s.asrApiKey || '').trim() : (active === 'mimo' ? String(s.mimoApiKey || '').trim() : '');
        if (preset && key) {
            const id = 'prov_asr_' + preset.id;
            if (!list.some((p) => p.id === id)) {
                list.push({
                    id,
                    name: preset.name,
                    apiFormat: preset.id,
                    baseUrl: String((active === 'aliyun' ? s.dashscopeAsrBaseUrl : s.mimoBaseUrl) || preset.baseUrl || '').trim(),
                    model: String((active === 'aliyun' ? s.dashscopeAsrModel : s.mimoAsrModel) || preset.model || '').trim()
                });
                s.chatProviderKeys[id] = key;
            }
            s.defaultAsrProviderId = id;
        }
        s.asrProviders = list;
        s.asrProviderMigrated = true;
    }
    // 上面的迁移只认「有旧 API Key」的配置：没填 Key 时 ttsProviders 一直是空，
    // 模型页据此把文字转语音显示为「去我的模型添加」，MiMo 的模型 / 参考音频字段整块隐藏，用户点不到。
    // 空列表自愈：按当前 ttsProvider 指向的协议合成一个可编辑条目（Key 稍后在详情页填）。
    // 独立标记只跑一次：用户之后主动删掉这个条目想禁用 TTS 时，不该每次启动又被建回来。
    if (s.ttsProviderRepaired !== true) {
        if (!Array.isArray(s.ttsProviders)) s.ttsProviders = [];
        if (!s.ttsProviders.length) {
            const active = String(s.ttsProvider || '').trim();
            const presetId = active === 'openai' ? 'openai-tts' : active;
            const preset = TTS_PROTOCOL_PRESETS.find((p) => p.id === presetId);
            if (preset) {
                const id = 'prov_tts_' + preset.id;
                s.ttsProviders.push({
                    id,
                    name: preset.name,
                    apiFormat: preset.id,
                    baseUrl: String(preset.baseUrl || ''),
                    model: String(preset.model || ''),
                    voice: String(preset.voice || ''),
                    voiceDesignPrompt: ''
                });
                s.defaultTtsProviderId = id;
            }
        }
        s.ttsProviderRepaired = true;
    }
    // 合成结果只在这一刻完整：立刻把 Key 写进密钥库、设置（含迁移标记）写进设置包，之后不再重迁。
    // inline：本函数跑在回填流程内部，等待回填会变成自己等自己。
    try { await saveApiSecrets(s, { inline: true }); } catch (e) { console.warn('[BYOK] 语音提供商迁移写入密钥库失败', e); }
    try { persistSettings(); } catch (e) { /* 落盘失败不阻断启动 */ }
}

// 兼容老配置「TTS / ASR 共用 MiMo 凭据」：把 mimoApiKey / mimoBaseUrl 搬到 TTS 专用键（仅当 TTS 侧为空）。
// 门控用版本号而非布尔：能重跑修好"迁移只写了一部分"，也尊重用户故意清空。
const MIMO_CREDS_MIGRATION_VERSION = 2;

// 必须在 loadApiSecrets 末尾调用：密钥表里的空值会覆盖 TTS 键。
async function migrateLegacySharedMimoCredentials() {
    if (state.settings.mimoCredsSplitMigrated === MIMO_CREDS_MIGRATION_VERSION) return;
    if (!String(state.settings.mimoTtsApiKey || '').trim() && String(state.settings.mimoApiKey || '').trim()) {
        state.settings.mimoTtsApiKey = state.settings.mimoApiKey;
    }
    if (!String(state.settings.mimoTtsBaseUrl || '').trim() && String(state.settings.mimoBaseUrl || '').trim()) {
        state.settings.mimoTtsBaseUrl = state.settings.mimoBaseUrl;
    }
    state.settings.mimoCredsSplitMigrated = MIMO_CREDS_MIGRATION_VERSION;
    // 版本标记写进普通设置，不在 API_SECRET_NAMES 里，不会被密钥库覆盖。
    try { persistSettings(); } catch (e) { /* 落盘失败不阻断启动 */ }
    // 迁移出的 TTS Key 必须同时写进密钥库，否则下次启动会被空值覆盖，而版本标记已置位不再重迁。
    // 传整个 state.settings：迁移同时可能改到多个密钥名，少传一个那条迁移就白写。
    // inline：跑在回填流程内部，等待回填会变成自己等自己。
    try { await saveApiSecrets(state.settings, { inline: true }); }
    catch (e) { console.warn('[BYOK] MiMo 凭据迁移写入密钥库失败', e); }
}

// 兼容老配置「ASR 复用 DashScope Key」：把 dashscopeApiKey 搬到 asrApiKey（仅当 ASR 侧为空）。
// asrApiKey 是密钥名，必须在 loadApiSecrets 之后执行并写进密钥库，否则会被空值冲掉。
const ASR_KEY_MIGRATION_VERSION = 1;
async function migrateLegacySharedAsrKey() {
    if (state.settings.asrKeySplitMigrated === ASR_KEY_MIGRATION_VERSION) return;
    if (!String(state.settings.asrApiKey || '').trim() && String(state.settings.dashscopeApiKey || '').trim()) {
        state.settings.asrApiKey = state.settings.dashscopeApiKey;
    }
    state.settings.asrKeySplitMigrated = ASR_KEY_MIGRATION_VERSION;
    try { persistSettings(); } catch (e) { /* 落盘失败不阻断启动 */ }
    try { await saveApiSecrets(state.settings, { inline: true }); }
    catch (e) { console.warn('[BYOK] 阿里百炼 ASR Key 迁移写入密钥库失败', e); }
}

/* 只落盘调用方明确给出的密钥名，并与已存密钥表合并。
   不能按 API_SECRET_NAMES 全量归一化再整体替换：state.settings 可能因为别处的合并（多设备同步只重载设置包、
   密钥还没回填）少了某个名字，全量写回会把"缺失"当成"用户清空"，把密钥库连同其它设备的 Key 一起冲掉。
   原生通道的写入先等回填结束（inline=true 的是回填流程内部的迁移调用，不等待），
   等待后再从 state.settings 取值 —— 它是活引用，拿到的是回填 + 用户改动之后的最新值。 */
/* 把当前内存里的密钥同步给本机服务端：APK 的 Key 存在 Keystore，服务端读不到，
   同步后服务商代理才能按 keyRef 取值，请求体里就不必再带 Key（Web 端同理，密钥本就在服务端密钥表）。
   必须发 API_SECRET_NAMES 全量快照（含空值）：服务端把空值当「用户删了这个 Key」，
   会同时清掉会话期覆盖层与磁盘密钥表。只发非空值的话，删掉最后一个 Key 时这里什么都不发，
   已删的 Key 会从服务端旧值里复活继续生效（用户以为停用了，实际还在计费）；
   解不开（SECRET_UNREADABLE）的名字整条跳过：读取失败不是清空，发空值会误删磁盘上还存在的 Key。
   失败静默 —— 代理会回退到请求体里的 inline key，功能不受影响。 */
let secretsSyncedOnce = false;
async function syncSecretsToServer(force = false) {
    if (secretsSyncedOnce && !force) return;
    const secrets = {};
    API_SECRET_NAMES.forEach((name) => {
        if (unreadableSecretNames.has(name)) return;
        const value = state.settings ? state.settings[name] : '';
        secrets[name] = (value && typeof value === 'object') ? value : String(value ?? '');
    });
    try {
        // 必须带超时：这条在首屏 init 的 await 链上（loadApiSecrets → syncSecretsToServer）。
        // 服务端「接住连接但不回包」时，没有超时的 fetch 会一直挂着，init 停在原地 ——
        // 事件绑定不执行、markAppReady 不发出（插件永不启动），界面能点但按钮全没反应。
        const init = { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ secrets }) };
        if (typeof AbortSignal !== 'undefined' && typeof AbortSignal.timeout === 'function') {
            init.signal = AbortSignal.timeout(8000);
        }
        const response = await fetch('/api/secrets', init);
        if (response.ok) secretsSyncedOnce = true;
    } catch (e) { /* 服务不可用 / 超时：下次保存或启动再试 */ }
}

async function saveApiSecrets(secrets, { inline = false } = {}) {
    const nativePlugin = getNativeSecretsPlugin();
    if (nativePlugin?.setSecret && !inline) {
        try { await nativeSecretsBackfill; } catch (e) { /* 回填失败不拦保存 */ }
    }
    const source = (secrets && typeof secrets === 'object') ? secrets : {};
    const provided = API_SECRET_NAMES.filter(name => Object.prototype.hasOwnProperty.call(source, name));
    const normalized = {};
    provided.forEach(name => {
        const value = source[name];
        // chatProviderKeys 是唯一的对象值条目，序列化成 JSON 串进密钥库；其余名字保持字符串。
        normalized[name] = (value && typeof value === 'object') ? JSON.stringify(value) : String(value || '').trim();
    });
    if (nativePlugin?.setSecret) {
        await Promise.all(provided.map(name => nativePlugin.setSecret({ name, value: normalized[name] })));
    } else if (provided.length) {
        let stored = {};
        try { stored = JSON.parse(Store.getItem('elainachat_open_api_secrets') || '{}') || {}; } catch (e) { stored = {}; }
        if (!stored || typeof stored !== 'object' || Array.isArray(stored)) stored = {};
        Object.assign(stored, normalized);
        // API Key 随其它数据一起进 data/；代价是拷走 data/ 就等于拷走密钥。
        try { Store.setItem('elainachat_open_api_secrets', JSON.stringify(stored)); }
        catch (e) { console.warn('[BYOK] API Key 保存失败', e); }
    }
    Object.assign(state.settings, normalized);
    restoreObjectSecrets();
    // 保存后立即同步：APK 的 Keystore 变了，服务端的会话期副本要跟上（删除也要反映）。
    void syncSecretsToServer(true);
}
function saveCharacterCard() {
    // 旧单卡镜像不再写：cards 列表与 current_card 才是权威。
    // 旧键的清理放在 loadCharacterCard() 的启动迁移里，读取成功后才删。
}

function normalizeGreeting(greeting) {
    const value = String(greeting || '').trim();
    if (!value || value === LEGACY_DEFAULT_GREETING) return DEFAULT_CHARACTER_CARD.greeting;
    return value;
}

function upgradeDefaultCharacterPrompt(prompt, name, title) {
    const value = String(prompt || '');
    if (!value || value.includes('【伊蕾娜的好恶与偏好】')) return value;

    const oldPreferencesStart = value.indexOf('【好恶与偏好】');
    const oldRoleplayStart = value.indexOf('【角色扮演表现】');
    const conversationStyleStart = value.indexOf('【面对面对话方式】');
    if (oldPreferencesStart >= 0 && oldRoleplayStart > oldPreferencesStart && conversationStyleStart > oldRoleplayStart) {
        return `${value.slice(0, oldPreferencesStart)}${DEFAULT_CHARACTER_PREFERENCES}\n\n${value.slice(conversationStyleStart)}`;
    }

    const isDefaultElaina = String(name || DEFAULT_CHARACTER_CARD.name).trim() === DEFAULT_CHARACTER_CARD.name &&
        String(title || DEFAULT_CHARACTER_CARD.title).trim() === DEFAULT_CHARACTER_CARD.title;
    const defaultSignals = [
        '你正在扮演18岁的伊蕾娜本人',
        '【身份与外貌】',
        '【人格核心】',
        '【面对面对话方式】',
        '【保持角色】'
    ].filter(signal => value.includes(signal)).length;
    if (!isDefaultElaina || defaultSignals < 3) return value;

    const insertionPoint = value.indexOf('【面对面对话方式】');
    return insertionPoint >= 0
        ? `${value.slice(0, insertionPoint)}${DEFAULT_CHARACTER_PREFERENCES}\n\n${value.slice(insertionPoint)}`
        : `${value.trim()}\n\n${DEFAULT_CHARACTER_PREFERENCES}`;
}

function normalizeCharacterCard(card) {
    const parsed = card && typeof card === 'object' ? card : {};
    if (parsed.worldSetting || parsed.characterPrompt) {
        const name = String(parsed.name || DEFAULT_CHARACTER_CARD.name);
        const title = String(parsed.title || DEFAULT_CHARACTER_CARD.title);
        return {
            ...DEFAULT_CHARACTER_CARD,
            name,
            title,
            worldSetting: String(parsed.worldSetting || DEFAULT_CHARACTER_CARD.worldSetting),
            characterPrompt: upgradeDefaultCharacterPrompt(parsed.characterPrompt || DEFAULT_CHARACTER_CARD.characterPrompt, name, title),
            greeting: normalizeGreeting(parsed.greeting)
        };
    }

    // 结构化旧卡只在读取时迁移一次。
    const looksLikeOldDefault = String(parsed.world || '').startsWith('《魔女之旅》——一位十五岁便成为正式魔女的少女') &&
        String(parsed.habits || '').includes('〜なのよ') &&
        String(parsed.style || '').includes('自然夹杂少量日语语气词');
    const legacyParts = [];
    if (!looksLikeOldDefault) {
        if (parsed.personality) legacyParts.push(`【性格特点】\n${parsed.personality}`);
        if (parsed.habits) legacyParts.push(`【表达习惯】\n${parsed.habits}`);
        if (parsed.style) legacyParts.push(`【说话风格】\n${parsed.style}`);
        if (parsed.examples) legacyParts.push(`【示例对话】\n${parsed.examples}`);
    }
    return {
        ...DEFAULT_CHARACTER_CARD,
        name: String(parsed.name || DEFAULT_CHARACTER_CARD.name),
        title: String(parsed.title || DEFAULT_CHARACTER_CARD.title),
        worldSetting: looksLikeOldDefault
            ? DEFAULT_CHARACTER_CARD.worldSetting
            : String(parsed.world || DEFAULT_CHARACTER_CARD.worldSetting),
        characterPrompt: legacyParts.length
            ? `${DEFAULT_CHARACTER_CARD.characterPrompt}\n\n# 自定义补充\n${legacyParts.join('\n\n')}`
            : DEFAULT_CHARACTER_CARD.characterPrompt,
        greeting: normalizeGreeting(parsed.greeting)
    };
}

function loadConversations() {
    const convs = Store.getItem('elaina_open_conversations');
    const cats = Store.getItem('elaina_open_categories');
    if (convs) {
        try { state.conversations = JSON.parse(convs); } catch (e) { console.error(e); }
    }
    // 状态被整份换掉了（启动加载 / 别的设备合并 / 导入）：增量基线随之作废，
    // 否则下一次 saveConversations 的差集会拿旧快照比新状态，多算出一批删除。
    resetConversationSaveBaseline();
    if (cats) {
        try { state.categories = JSON.parse(cats); } catch (e) { console.error(e); }
    }
    const savedCurrent = Store.getItem('elaina_open_current_conv');
    if (savedCurrent && state.conversations.some(c => c.id === savedCurrent)) {
        state.currentConversationId = savedCurrent;
    }
}

/** 远端合并后的重载：缓存里已是「服务端 + 本机未提交改动」的合并结果，
    所以只刷新界面状态，**不重置增量基线** —— 重置会让本机未提交的改动被当成
    「新出现的内容」重交一遍（无害但多一次写），更糟的是把它误判成需要删除。 */
function applyRemoteConversationsToState() {
    const convs = Store.getItem('elaina_open_conversations');
    if (convs) {
        try { state.conversations = JSON.parse(convs); } catch (e) { console.error(e); }
    }
    const cats = Store.getItem('elaina_open_categories');
    if (cats) {
        try { state.categories = JSON.parse(cats); } catch (e) { console.error(e); }
    }
}

function loadFavorites() {
    const raw = Store.getItem('elaina_open_favorites');
    if (raw) {
        try { state.favorites = JSON.parse(raw); } catch (e) { state.favorites = []; }
    }
}
