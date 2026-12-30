/* 语音供应商设置：TTS（文字转语音）/ ASR（语音转文字）的预设、列表、详情、
 * 连接测试与按域名识别协议。原 providers.js 的语音部分。 */
'use strict';

// ---- 详情页协议字段的显隐 ----
// 详情页里协议字段的显隐跟「当前编辑的提供商」的协议走；列表态没有详情，全部隐藏。
function updateAsrProviderUI() {
    const provider = (typeof asrProviderEditingId !== 'undefined' && asrProviderEditingId)
        ? findAsrProviderById(asrProviderEditingId) : null;
    const apiFormat = provider ? provider.apiFormat : '';
    const dashscope = document.getElementById('dashscopeAsrFields');
    const mimoFields = document.getElementById('mimoAsrFields');
    const openaiFields = document.getElementById('openaiAsrFields');
    if (dashscope) dashscope.classList.toggle('hidden', apiFormat !== 'aliyun');
    if (mimoFields) mimoFields.classList.toggle('hidden', apiFormat !== 'mimo');
    if (openaiFields) openaiFields.classList.toggle('hidden', apiFormat !== 'openai-asr');
}

function updateTtsProviderUI() {
    const provider = (typeof ttsProviderEditingId !== 'undefined' && ttsProviderEditingId)
        ? findTtsProviderById(ttsProviderEditingId) : null;
    const apiFormat = provider ? provider.apiFormat : '';
    elements.mimoTtsFields?.classList.toggle('hidden', apiFormat !== 'mimo');
    elements.openaiTtsFields?.classList.toggle('hidden', apiFormat !== 'openai-tts');
    elements.minimaxTtsFields?.classList.toggle('hidden', apiFormat !== 'minimax');
    elements.dashscopeTtsFields?.classList.toggle('hidden', apiFormat !== 'dashscope');
    updateMimoTtsModelUI();
}

// MiMo TTS 三个模型用的字段互斥：预置音色 / 音色描述（必填）/ 参考音频样本（必填）。
function updateMimoTtsModelUI() {
    const model = document.getElementById('settingMimoTtsModel')?.value || 'mimo-v2.5-tts';
    document.getElementById('mimoTtsVoiceFields')?.classList.toggle('hidden', model !== 'mimo-v2.5-tts');
    document.getElementById('mimoTtsVoiceDesignFields')?.classList.toggle('hidden', model !== 'mimo-v2.5-tts-voicedesign');
    document.getElementById('mimoTtsVoiceCloneFields')?.classList.toggle('hidden', model !== 'mimo-v2.5-tts-voiceclone');
    // 切到 voiceclone 且没有样本时自动补上软件自带的日语样本，开箱即用。
    if (model === 'mimo-v2.5-tts-voiceclone') void ensureBuiltinMimoCloneSample();
}

// ---- 按域名识别 TTS / ASR 协议 ----
function detectTtsProtocolByHost(baseUrl) {
    const h = String(baseUrl || '').toLowerCase();
    if (h.includes('xiaomimimo')) return 'mimo';
    if (h.includes('minimax')) return 'minimax';
    if (h.includes('dashscope.aliyuncs')) return 'dashscope';
    return 'openai-tts';
}

function detectAsrProtocolByHost(baseUrl) {
    const h = String(baseUrl || '').toLowerCase();
    if (h.includes('dashscope.aliyuncs')) return 'aliyun';
    if (h.includes('xiaomimimo')) return 'mimo';
    return 'openai-asr';
}

// ---- TTS / ASR 供应商页与连接测试 ----
// 文字转语音

function renderTtsProviderPage(resetView) {
    if (resetView) { ttsProviderEditingId = ''; ttsProviderDetailOpen = false; }
    renderProviderListPage('ttsProviderList',
        Array.isArray(state.settings.ttsProviders) ? state.settings.ttsProviders : [],
        String(state.settings.defaultTtsProviderId || ''),
        {
            protocolName: (p) => String(p.model || '').trim() + ' · ' + ((ttsPresetFor(p) || {}).name || p.apiFormat || 'TTS'),
            activeId: ttsProviderEditingId,
            onPick: (id) => openTtsProviderDetail(id),
            onDelete: (id) => { void deleteTtsProvider(id); }
        });
    if (ttsProviderEditingId) {
        const prov = findTtsProviderById(ttsProviderEditingId);
        // 指向的提供商被删掉时退回列表，别停在一个不存在的 id 上。
        if (!prov) { ttsProviderEditingId = ''; ttsProviderDetailOpen = false; }
        else fillTtsProviderDetail(prov);
    }
}

function fillTtsProviderDetail(prov) {
    const preset = ttsPresetFor(prov);
    const nameInput = document.getElementById('settingTtsProviderName');
    if (nameInput) nameInput.value = prov.name || '';
    const title = document.getElementById('ttsProviderDetailTitle');
    if (title) title.textContent = prov.name || '文字转语音';
    const head = document.getElementById('ttsProviderHead');
    if (head) head.innerHTML = modelProviderHeadHtml(prov, {
        kindLabel: '文字转语音',
        protocolLabel: (preset && preset.name) || prov.apiFormat || 'TTS',
        model: prov.model || ''
    });
    const baseRow = document.getElementById('ttsBaseUrlRow');
    const baseInput = document.getElementById('settingTtsBaseUrl');
    if (baseRow) baseRow.classList.toggle('hidden', !(preset && preset.editableBaseUrl));
    if (baseInput) baseInput.value = String(prov.baseUrl || '');
    if (baseInput && preset) baseInput.placeholder = preset.baseUrl || '';
    const keyInput = document.getElementById('settingTtsProviderKey');
    if (keyInput) {
        keyInput.value = '';
        delete keyInput.dataset.secretDirty;
        keyInput.dataset.secretRef = 'provider:' + prov.id;
        keyInput.dataset.secretHint = 'sk-...（只保存在本机）';
        keyInput.placeholder = secretInputPlaceholder(providerSecretConfigured(prov.id));
    }
    const hint = document.getElementById('ttsProtocolHint');
    if (hint) hint.textContent = preset ? preset.hint : '';
    updateTtsProviderUI();
    // 各协议字段按当前协议回填；非当前协议的字段藏着，值随意（提交时只读当前协议的字段）。
    const val = (id, v) => { const el = document.getElementById(id); if (el) el.value = v; };
    val('settingMimoTtsModel', prov.apiFormat === 'mimo' ? (prov.model || 'mimo-v2.5-tts') : 'mimo-v2.5-tts');
    val('settingMimoTtsVoice', prov.apiFormat === 'mimo' ? (prov.voice || 'mimo_default') : '');
    val('settingMimoVoiceDesignPrompt', prov.apiFormat === 'mimo' ? (prov.voiceDesignPrompt || '') : '');
    val('settingOpenaiTtsModel', prov.apiFormat === 'openai-tts' ? (prov.model || 'tts-1') : '');
    val('settingOpenaiTtsVoice', prov.apiFormat === 'openai-tts' ? (prov.voice || 'alloy') : '');
    val('settingMinimaxModel', prov.apiFormat === 'minimax' ? (prov.model || 'speech-2.8-hd') : 'speech-2.8-hd');
    val('settingMinimaxVoice', prov.apiFormat === 'minimax' ? (prov.voice || '') : '');
    val('settingDashscopeTtsModel', prov.apiFormat === 'dashscope' ? (prov.model || 'qwen3-tts-flash') : '');
    val('settingDashscopeTtsVoice', prov.apiFormat === 'dashscope' ? (prov.voice || 'Cherry') : '');
    updateMimoTtsModelUI();
    const badge = document.getElementById('ttsDefaultBadge');
    if (badge) badge.textContent = prov.id === state.settings.defaultTtsProviderId ? '✓ 当前默认' : '';
}

/** 把详情页里那一个提供商的字段写回 state（切列表 / 返回 / 保存前都要先调它）。 */
function commitTtsProviderDetail() {
    if (!ttsProviderDetailOpen || !ttsProviderEditingId) return;
    const prov = findTtsProviderById(ttsProviderEditingId);
    if (!prov) return;
    const preset = ttsPresetFor(prov);
    const nameInput = document.getElementById('settingTtsProviderName');
    prov.name = (nameInput && nameInput.value.trim()) || (preset ? preset.name : '未命名');
    if (preset && preset.editableBaseUrl) {
        prov.baseUrl = document.getElementById('settingTtsBaseUrl')?.value.trim() || preset.baseUrl || '';
    }
    const keyInput = document.getElementById('settingTtsProviderKey');
    if (keyInput) commitProviderSecretInput(prov.id, keyInput);
    const trim = (id, fallback) => (document.getElementById(id)?.value.trim()) || fallback;
    if (prov.apiFormat === 'mimo') {
        prov.model = trim('settingMimoTtsModel', 'mimo-v2.5-tts');
        prov.voice = trim('settingMimoTtsVoice', 'mimo_default');
        prov.voiceDesignPrompt = trim('settingMimoVoiceDesignPrompt', '');
    } else if (prov.apiFormat === 'openai-tts') {
        prov.model = trim('settingOpenaiTtsModel', 'tts-1');
        prov.voice = trim('settingOpenaiTtsVoice', 'alloy');
    } else if (prov.apiFormat === 'minimax') {
        prov.model = trim('settingMinimaxModel', 'speech-2.8-hd');
        prov.voice = trim('settingMinimaxVoice', '');
    } else if (prov.apiFormat === 'dashscope') {
        prov.model = trim('settingDashscopeTtsModel', 'qwen3-tts-flash');
        prov.voice = trim('settingDashscopeTtsVoice', 'Cherry');
    }
}

function openTtsProviderDetail(id) {
    commitTtsProviderDetail();
    ttsProviderEditingId = id;
    modelSectionPage = 'tts';
    ttsProviderDetailOpen = true;
    renderTtsProviderPage(false);
    syncModelPageVisibility();
}

function backToTtsProviderList() {
    commitTtsProviderDetail();
    ttsProviderEditingId = '';
    ttsProviderDetailOpen = false;
    renderTtsProviderPage(false);
    syncModelPageVisibility();
}

function addTtsProviderFromPreset(presetId, initial = {}) {
    commitTtsProviderDetail();
    const s = state.settings;
    const preset = TTS_PROTOCOL_PRESETS.find((x) => x.id === presetId)
        || TTS_PROTOCOL_PRESETS.find((x) => (x.protocol || x.id) === presetId);
    if (!preset) return;
    if (!Array.isArray(s.ttsProviders)) s.ttsProviders = [];
    const id = newProviderId('tts');
    s.ttsProviders.push({
        id,
        presetId: preset.id,
        name: String(initial.name || '').trim() || preset.name,
        apiFormat: preset.protocol || preset.id,
        baseUrl: String(initial.baseUrl || '').trim() || preset.baseUrl || '',
        model: String(initial.model || '').trim() || preset.model || '',
        voice: String(initial.voice || preset.voice || '').trim(),
        voiceDesignPrompt: ''
    });
    if (String(initial.apiKey || '').trim()) setProviderSecret(id, initial.apiKey);
    // 第一家自动成为默认；之后新增的不抢默认，由用户在总览切换。
    if (!s.defaultTtsProviderId) s.defaultTtsProviderId = id;
    ttsProviderEditingId = id;
    ttsProviderDetailOpen = true;
    renderTtsProviderPage(false);
    syncModelPageVisibility();
    void saveSettings({ silent: true });
}

async function deleteTtsProvider(id) {
    const s = state.settings;
    const prov = findTtsProviderById(id);
    const ok = await showCustomConfirm('删除「' + ((prov && prov.name) || '未命名') + '」？\n\n它的 API Key 也会一并清掉。');
    if (!ok) return;
    s.ttsProviders = (s.ttsProviders || []).filter((p) => p.id !== id);
    // 置空而不是 delete：空值会作为“显式清空”的草稿发给服务端，服务端才会把已删的 Key 从密钥表清掉。
    setProviderSecret(id, '');
    if (s.defaultTtsProviderId === id) s.defaultTtsProviderId = (s.ttsProviders[0] || {}).id || '';
    ttsProviderEditingId = '';
    ttsProviderDetailOpen = false;
    renderTtsProviderPage(false);
    syncModelPageVisibility();
    await saveSettings({ silent: true });
}

/** 详情页「测试连接」：先提交草稿再按这份草稿配置发一条极小请求（与对话提供商的块内测试同一思路）。 */
async function testTtsProviderDraft() {
    const btn = document.getElementById('ttsProviderTest');
    if (!ttsProviderDetailOpen || !ttsProviderEditingId) return;
    const prov = findTtsProviderById(ttsProviderEditingId);
    if (!prov) return;
    await withSettingsTestButton(btn, '测试中…', async () => {
        commitTtsProviderDetail();
        const cfg = ttsProviderSettings(prov);
        // 只有用户刚输入、还没落盘的草稿 Key 才随请求体直发；已保存的 Key 走 keyRef。
        cfg.forceInlineKey = secretInputDirty(document.getElementById('settingTtsProviderKey'));
        const name = prov.name || '这家服务';
        if (prov.apiFormat === 'mimo') {
            const audio = await generateMimoTtsAudio('你好，这是语音连接测试。', cfg);
            if (!audio?.bytes?.byteLength) throw new ClientApiError('UPSTREAM_UNAVAILABLE', 'MiMo 返回了空音频');
            showCustomAlert(name + ' 已成功返回测试音频，Key、模型与音色可以使用。', '语音连接正常');
            return;
        }
        if (prov.apiFormat === 'openai-tts') {
            const audio = await generateOpenaiTtsAudio('你好，这是语音连接测试。', cfg);
            if (!audio?.bytes?.byteLength) throw new ClientApiError('UPSTREAM_UNAVAILABLE', '通用 OpenAI TTS 返回了空音频');
            showCustomAlert(name + ' 已成功返回测试音频，Key、模型与音色可以使用。', '语音连接正常');
            return;
        }
        if (prov.apiFormat === 'dashscope') {
            const audio = await generateDashscopeTtsAudio('你好，这是语音连接测试。', cfg);
            if (!audio?.bytes?.byteLength) throw new ClientApiError('UPSTREAM_UNAVAILABLE', '阿里千问音频文件为空');
            showCustomAlert(name + ' 已成功返回测试音频，Key、模型与音色可以使用。', '语音连接正常');
            return;
        }
        if (!cfg.minimaxApiKey && !providerSecretConfigured(prov.id)) throw new ClientApiError('APP_KEY_MISSING', '请先填写 MiniMax API Key');
        if (!cfg.minimaxVoice) throw new ClientApiError('BAD_REQUEST', '请先填写自己的 MiniMax 音色 ID');
        const result = await postProviderProxyAudio({
            format: 'minimax',
            ...providerKeyPayload('provider:' + prov.id, cfg.minimaxApiKey, Boolean(cfg.forceInlineKey)),
            text: 'こんにちは、接続テストです。',
            model: cfg.minimaxModel,
            voice: cfg.minimaxVoice,
            speed: 1,
            volume: 1
        }, 120000);
        if (!result.ok) throw providerProxyError(result, 'MiniMax 语音连接测试失败');
        if (!result.bytes || !result.bytes.byteLength) throw new ClientApiError('UPSTREAM_UNAVAILABLE', 'MiniMax 返回了空音频');
        showCustomAlert(name + ' 已成功返回测试音频，Key、模型与音色 ID 可以使用。', '语音连接正常');
    });
}

// 语音转文字

function renderAsrProviderPage(resetView) {
    if (resetView) { asrProviderEditingId = ''; asrProviderDetailOpen = false; }
    renderProviderListPage('asrProviderList',
        Array.isArray(state.settings.asrProviders) ? state.settings.asrProviders : [],
        String(state.settings.defaultAsrProviderId || ''),
        {
            protocolName: (p) => String(p.model || '').trim() + ' · ' + ((asrPresetFor(p) || {}).name || p.apiFormat || 'ASR'),
            activeId: asrProviderEditingId,
            onPick: (id) => openAsrProviderDetail(id),
            onDelete: (id) => { void deleteAsrProvider(id); }
        });
    if (asrProviderEditingId) {
        const prov = findAsrProviderById(asrProviderEditingId);
        if (!prov) { asrProviderEditingId = ''; asrProviderDetailOpen = false; }
        else fillAsrProviderDetail(prov);
    }
}

function fillAsrProviderDetail(prov) {
    const preset = asrPresetFor(prov);
    const nameInput = document.getElementById('settingAsrProviderName');
    if (nameInput) nameInput.value = prov.name || '';
    const title = document.getElementById('asrProviderDetailTitle');
    if (title) title.textContent = prov.name || '语音转文字';
    const head = document.getElementById('asrProviderHead');
    if (head) head.innerHTML = modelProviderHeadHtml(prov, {
        kindLabel: '语音转文字',
        protocolLabel: (preset && preset.name) || prov.apiFormat || 'ASR',
        model: prov.model || ''
    });
    const baseInput = document.getElementById('settingAsrBaseUrl');
    if (baseInput) {
        baseInput.value = String(prov.baseUrl || '');
        if (preset) baseInput.placeholder = preset.baseUrl || '';
    }
    const keyInput = document.getElementById('settingAsrProviderKey');
    if (keyInput) {
        keyInput.value = '';
        delete keyInput.dataset.secretDirty;
        keyInput.dataset.secretRef = 'provider:' + prov.id;
        keyInput.dataset.secretHint = 'sk-...（只保存在本机）';
        keyInput.placeholder = secretInputPlaceholder(providerSecretConfigured(prov.id));
    }
    const hint = document.getElementById('asrProtocolHint');
    if (hint) hint.textContent = preset ? preset.hint : '';
    updateAsrProviderUI();
    const val = (id, v) => { const el = document.getElementById(id); if (el) el.value = v; };
    val('settingDashscopeAsrModel', prov.apiFormat === 'aliyun' ? (prov.model || 'qwen3-asr-flash') : '');
    val('settingMimoAsrModel', prov.apiFormat === 'mimo' ? (prov.model || 'mimo-v2.5-asr') : '');
    val('settingOpenaiAsrModel', prov.apiFormat === 'openai-asr' ? (prov.model || 'whisper-1') : '');
    const badge = document.getElementById('asrDefaultBadge');
    if (badge) badge.textContent = prov.id === state.settings.defaultAsrProviderId ? '✓ 当前默认' : '';
}

function commitAsrProviderDetail() {
    if (!asrProviderDetailOpen || !asrProviderEditingId) return;
    const prov = findAsrProviderById(asrProviderEditingId);
    if (!prov) return;
    const preset = asrPresetFor(prov);
    const nameInput = document.getElementById('settingAsrProviderName');
    prov.name = (nameInput && nameInput.value.trim()) || (preset ? preset.name : '未命名');
    prov.baseUrl = document.getElementById('settingAsrBaseUrl')?.value.trim() || (preset ? preset.baseUrl : '');
    const keyInput = document.getElementById('settingAsrProviderKey');
    if (keyInput) commitProviderSecretInput(prov.id, keyInput);
    const trim = (id, fallback) => (document.getElementById(id)?.value.trim()) || fallback;
    if (prov.apiFormat === 'aliyun') {
        prov.model = trim('settingDashscopeAsrModel', 'qwen3-asr-flash');
    } else if (prov.apiFormat === 'mimo') {
        prov.model = trim('settingMimoAsrModel', 'mimo-v2.5-asr');
    } else if (prov.apiFormat === 'openai-asr') {
        prov.model = trim('settingOpenaiAsrModel', 'whisper-1');
    }
}

function openAsrProviderDetail(id) {
    commitAsrProviderDetail();
    asrProviderEditingId = id;
    modelSectionPage = 'asr';
    asrProviderDetailOpen = true;
    renderAsrProviderPage(false);
    syncModelPageVisibility();
}

function backToAsrProviderList() {
    commitAsrProviderDetail();
    asrProviderEditingId = '';
    asrProviderDetailOpen = false;
    renderAsrProviderPage(false);
    syncModelPageVisibility();
}

function addAsrProviderFromPreset(presetId, initial = {}) {
    commitAsrProviderDetail();
    const s = state.settings;
    const preset = ASR_PROTOCOL_PRESETS.find((x) => x.id === presetId)
        || ASR_PROTOCOL_PRESETS.find((x) => (x.protocol || x.id) === presetId);
    if (!preset) return;
    if (!Array.isArray(s.asrProviders)) s.asrProviders = [];
    const id = newProviderId('asr');
    s.asrProviders.push({
        id,
        presetId: preset.id,
        name: String(initial.name || '').trim() || preset.name,
        apiFormat: preset.protocol || preset.id,
        baseUrl: String(initial.baseUrl || '').trim() || preset.baseUrl || '',
        model: String(initial.model || '').trim() || preset.model || ''
    });
    if (String(initial.apiKey || '').trim()) setProviderSecret(id, initial.apiKey);
    if (!s.defaultAsrProviderId) s.defaultAsrProviderId = id;
    asrProviderEditingId = id;
    asrProviderDetailOpen = true;
    renderAsrProviderPage(false);
    syncModelPageVisibility();
    void saveSettings({ silent: true });
}

async function deleteAsrProvider(id) {
    const s = state.settings;
    const prov = findAsrProviderById(id);
    const ok = await showCustomConfirm('删除「' + ((prov && prov.name) || '未命名') + '」？\n\n它的 API Key 也会一并清掉；删除后云端语音转文字随之关闭。');
    if (!ok) return;
    s.asrProviders = (s.asrProviders || []).filter((p) => p.id !== id);
    // 置空而不是 delete：空值会作为“显式清空”的草稿发给服务端，服务端才会把已删的 Key 从密钥表清掉。
    setProviderSecret(id, '');
    if (s.defaultAsrProviderId === id) s.defaultAsrProviderId = '';
    asrProviderEditingId = '';
    asrProviderDetailOpen = false;
    renderAsrProviderPage(false);
    syncModelPageVisibility();
    await saveSettings({ silent: true });
}

/** 详情页「测试」：发 0.5 秒静音走一遍真实识别请求；形状按协议拼（与各自请求层同一套请求体）。 */
async function testAsrProviderDraft() {
    const btn = document.getElementById('asrProviderTest');
    const statusEl = document.getElementById('asrProviderTestStatus');
    if (!asrProviderDetailOpen || !asrProviderEditingId) return;
    const prov = findAsrProviderById(asrProviderEditingId);
    if (!prov) return;
    await withSettingsTestButton(btn, '测试中…', async () => {
        commitAsrProviderDetail();
        const preset = asrPresetFor(prov);
        const key = getProviderSecret(prov.id);
        const baseUrl = String(prov.baseUrl || (preset ? preset.baseUrl : '')).trim();
        const model = String(prov.model || (preset ? preset.model : '')).trim();
        const show = (text, ok2) => {
            if (!statusEl) return;
            statusEl.textContent = text;
            statusEl.className = 'text-[11px] ' + (ok2 ? 'text-ok' : 'text-danger');
        };
        if (!key && !providerSecretConfigured(prov.id)) throw new ClientApiError('APP_KEY_MISSING', '请先填写 API Key');
        const samples = new Float32Array(ASR_TARGET_SAMPLE_RATE * 0.5); // 0.5s 静音
        try {
            if (prov.apiFormat === 'aliyun' && /streaming/i.test(model)) {
                show('❌ 「' + model + '」是实时流式模型（走 WebSocket），本应用调不了 —— 请改用非流式模型', false);
                return;
            }
            const result = await postProviderProxy('asr', {
                format: prov.apiFormat === 'mimo' ? 'mimo' : (prov.apiFormat === 'openai-asr' ? 'openai-asr' : 'aliyun'),
                ...providerKeyPayload('provider:' + prov.id, key, secretInputDirty(document.getElementById('settingAsrProviderKey'))),
                audio: float32ToWavBase64(samples, ASR_TARGET_SAMPLE_RATE),
                baseUrl,
                model
            }, 20000);
            if (result.ok) {
                const heard = String(result.payload?.text || '');
                show('✅ 连接成功（HTTP ' + (result.status || 200) + '）：Key 有效、' + model + ' 可调用'
                    + (heard ? '' : '（测试发的是 0.5 秒静音，返回空文本属正常，录真话就会出文字）'), true);
            } else {
                show('❌ ' + String(result.message || ('HTTP ' + result.httpStatus))
                    + '（HTTP ' + (result.status || '?') + '）', false);
            }
        } catch (err) {
            show('❌ ' + (err.message || err), false);
        }
    });
}
