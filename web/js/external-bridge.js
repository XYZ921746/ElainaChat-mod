// 外部接口：把 OneBot v11 / 微信 iLink / QQ 官方机器人接进来，由 AI 自动回复。
//
// 界面：一排方块（每个已添加的接口一块，末尾一个「＋ 添加」虚线块）。
// 点「＋ 添加」弹出浮窗选平台，选中后浮窗关闭、方块条多一块；点某个方块才打开配置浮窗。
// 同一平台可以加任意多条（两个 OneBot 实现、两个微信号……），各自独立开关与凭据。
//
// 配置存在服务端的设置包里（键 elaina_external_bridge），凭据按实例 id 存进密钥表。
// 页面只负责呈现与提交：连接、收消息、调模型、回消息全在服务端 ——
// 页面关掉或刷新，外部接口照常工作。
'use strict';

// 三个平台的展示信息：默认名与图标。
const EXTERNAL_META = {
    onebot11: { label: 'OneBot', icon: '/icons/external-onebot.png' },
    wechat: { label: '微信 iLink', icon: '/icons/external-wechat.png' },
    qq: { label: 'QQ 官方机器人', icon: '/icons/external-qq.svg' },
};

const EXTERNAL_PLATFORMS = ['onebot11', 'wechat', 'qq'];

let externalPollTimer = null;
let externalStatusInFlight = false;
let externalLoginTimer = null;
let externalQQLoginTimer = null;

// 当前正在编辑的实例 id；null 表示配置视图没打开。
let externalActiveId = null;
// 最近一次服务端状态。
let externalLastConfig = null;
let externalLastStatuses = {};
let externalLastLogins = {};
let externalLastPresent = {};
let externalFormTouched = false;

function externalEl(id) {
    return document.getElementById(id);
}

/**
 * 把浮窗挂到 <body> 下。
 * 设置面板（#settingsPanel / #tab-advanced）上有进场动画留下的 transform，
 * 它会把后代的 position:fixed 变成相对它自己定位 —— 浮窗会被裁到面板边界外。
 * 挂到 body 下就脱离了那个包含块，fixed 重新相对视口。
 */
function detachExternalModal() {
    const modal = externalEl('externalModal');
    if (modal && modal.parentElement !== document.body) {
        document.body.appendChild(modal);
    }
}

/** 当前实例列表（已按配置顺序）。 */
function instances() {
    const cfg = externalLastConfig || {};
    return Array.isArray(cfg.instances) ? cfg.instances : [];
}

/** 按 id 找实例。 */
function findInstance(id) {
    return instances().find((inst) => inst.id === id) || null;
}

/** 生成实例 id。 */
function newInstanceId() {
    if (window.crypto && typeof window.crypto.randomUUID === 'function') {
        return window.crypto.randomUUID();
    }
    return 'ext-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 10);
}

/**
 * 手机端：把服务端密钥表里的 externalSecrets 写回 Keystore。
 * 服务模式不把密钥落盘，页面启动时只把 Keystore 当权威；扫码登录 / 手填凭据
 * 只写进了服务端覆盖层，不写回 Keystore 的话下一次页面加载或冷启动就会丢。
 * 桌面端没有原生插件，函数会在内部直接返回。
 */
function persistExternalSecretsToKeystore() {
    if (typeof applyImportedSecrets !== 'function') return;
    void applyImportedSecrets();
}

/** 方块副标题：优先显示机器人名称 / 标号，其次地址 / AppID。 */
function instanceSub(inst) {
    const st = externalLastStatuses[inst.id] || {};
    switch (inst.platform) {
        case 'onebot11': {
            const qq = String(st.selfId || inst.selfId || '').trim();
            const nick = String(st.nickname || '').trim();
            if (nick && qq) return nick + '（QQ ' + qq + '）';
            if (nick) return nick;
            return qq ? 'QQ ' + qq : (inst.wsUrl || '未填地址');
        }
        case 'wechat':
            return inst.botId || st.selfId || '未登录';
        case 'qq':
            return inst.appId ? 'AppID ' + inst.appId : '未填 AppID';
        default:
            return '';
    }
}

/** OneBot 机器人头像：标准 v11 无头像接口，用 get_login_info 回报的 QQ 号取 QQ 头像 CDN。 */
function oneBotAvatarUrl(inst) {
    if (!inst || inst.platform !== 'onebot11') return '';
    const st = externalLastStatuses[inst.id] || {};
    const qq = String(st.selfId || '').trim();
    if (!/^\d{5,}$/.test(qq)) return '';
    return 'https://q1.qlogo.cn/g?b=qq&nk=' + qq + '&s=100';
}

/** 方块状态：已连接 / 连接中 / 未连接 / 未启用。 */
function instanceState(inst) {
    const s = externalLastStatuses[inst.id] || {};
    const state = String(s.state || 'stopped');
    if (state === 'connected') return { cls: 'on', text: '已连接' };
    if (state === 'connecting') return { cls: 'busy', text: '连接中' };
    if (state === 'error') return { cls: 'err', text: '未连接' };
    return { cls: 'off', text: '未启用' };
}

/** 渲染方块条：全部实例 + 末尾添加方块。 */
function renderExternalList() {
    const list = externalEl('externalList');
    if (!list) return;
    list.textContent = '';

    instances().forEach((inst) => {
        const meta = EXTERNAL_META[inst.platform] || EXTERNAL_META.onebot11;
        const state = instanceState(inst);

        const li = document.createElement('li');
        li.className = 'ext-tile-item';

        const tile = document.createElement('button');
        tile.type = 'button';
        tile.className = 'ext-tile' + (externalActiveId === inst.id ? ' is-active' : '');
        tile.dataset.id = inst.id;
        tile.title = (inst.name || meta.label) + ' · ' + instanceSub(inst);

        const icon = document.createElement('img');
        const avatar = oneBotAvatarUrl(inst);
        icon.className = 'ext-tile-icon' + (avatar ? ' is-avatar' : '');
        icon.src = avatar || meta.icon;
        icon.alt = '';
        icon.width = 40;
        icon.height = 40;
        icon.decoding = 'async';
        if (avatar) {
            icon.addEventListener('error', () => {
                icon.classList.remove('is-avatar');
                icon.src = meta.icon;
            });
        }

        const name = document.createElement('span');
        name.className = 'ext-tile-name';
        name.textContent = inst.name || meta.label;

        const badge = document.createElement('span');
        badge.className = 'ext-tile-badge ext-tile-badge-' + state.cls;
        badge.textContent = state.text;

        tile.appendChild(icon);
        tile.appendChild(name);
        tile.appendChild(badge);
        li.appendChild(tile);
        list.appendChild(li);
    });

    // 末尾「＋ 添加」方块：永远可加（同一平台允许多条）。
    const li = document.createElement('li');
    li.className = 'ext-tile-item';
    const add = document.createElement('button');
    add.type = 'button';
    add.className = 'ext-tile ext-tile-add';
    add.id = 'externalAddBtn';
    add.title = '添加一个外部接口';
    const plus = document.createElement('span');
    plus.className = 'ext-tile-plus';
    plus.textContent = '＋';
    const label = document.createElement('span');
    label.className = 'ext-tile-name';
    label.textContent = '添加';
    add.appendChild(plus);
    add.appendChild(label);
    li.appendChild(add);
    list.appendChild(li);
}

/** 配置视图顶部的状态条。 */
function renderEditorStatus(inst) {
    const box = externalEl('externalFormStatus');
    if (!box || !inst) return;
    const s = externalLastStatuses[inst.id] || {};
    const state = String(s.state || 'stopped');
    const parts = [];
    if (state === 'connected') {
        parts.push('已连接');
        const nick = String(s.nickname || '').trim();
        const botId = String(s.selfId || '').trim();
        if (nick || botId) parts.push('机器人：' + [nick, botId].filter(Boolean).join(' · '));
        if (Number(s.messages) > 0) parts.push('已处理 ' + s.messages + ' 条');
        if (Number(s.reconnects) > 0) parts.push('重连 ' + s.reconnects + ' 次');
    } else if (state === 'connecting') {
        parts.push('正在连接…');
    } else if (state === 'error') {
        parts.push('未连接');
    } else {
        parts.push('未启用');
    }
    if (s.detail) parts.push(s.detail);
    box.textContent = parts.join(' · ');
    box.style.color = state === 'error' ? 'var(--rd-danger)' : '';
}

/** 微信扫码状态：二维码、提示、退出按钮。 */
function renderWeChatLogin(inst) {
    if (!inst || inst.platform !== 'wechat') return;
    const login = externalLastLogins[inst.id] || {};
    const state = String(login.state || 'idle');
    const img = externalEl('externalWeChatQR');
    const hint = externalEl('externalWeChatHint');
    const logout = externalEl('externalWeChatLogoutBtn');
    const hasSecret = Boolean(externalLastPresent[inst.id]);
    if (logout) logout.hidden = !hasSecret;

    if (state === 'waiting' || state === 'scaned') {
        if (img) { img.hidden = false; if (login.image) img.src = login.image; }
        if (hint) hint.textContent = state === 'scaned' ? '已扫码，请在手机上确认' : (login.detail || '请用微信扫码');
        return;
    }
    if (state === 'confirmed' || hasSecret) {
        if (img) img.hidden = true;
        if (hint) hint.textContent = state === 'confirmed' ? '登录成功' : '已登录（凭据已保存）';
        return;
    }
    if (state === 'expired') {
        if (img) img.hidden = true;
        if (hint) hint.textContent = '二维码已过期，请重新获取';
        return;
    }
    if (state === 'error') {
        if (img) img.hidden = true;
        if (hint) hint.textContent = login.detail || '登录失败';
        return;
    }
    if (img) img.hidden = true;
    if (hint) hint.textContent = hasSecret ? '已登录' : '尚未登录';
}

/** QQ 扫码创建机器人状态。 */
function renderQQLogin(inst) {
    if (!inst || inst.platform !== 'qq') return;
    const login = externalLastLogins[inst.id] || {};
    const state = String(login.state || 'idle');
    const img = externalEl('externalQQQR');
    const hint = externalEl('externalQQHint');
    const hasSecret = Boolean(externalLastPresent[inst.id]);

    if (state === 'waiting') {
        if (img) { img.hidden = false; if (login.image) img.src = login.image; }
        if (hint) hint.textContent = login.detail || '请用手机 QQ 扫码创建机器人';
        return;
    }
    if (state === 'confirmed') {
        if (img) img.hidden = true;
        if (hint) hint.textContent = login.detail || '已创建机器人';
        return;
    }
    if (state === 'expired' || state === 'error') {
        if (img) img.hidden = true;
        if (hint) hint.textContent = login.detail || '扫码失败，请重试';
        return;
    }
    if (img) img.hidden = true;
    if (hint) hint.textContent = hasSecret ? '已配置（可重新扫码换一个机器人）' : '用手机 QQ 扫码即可自动创建并填入凭据';
}

/** 凭据输入框的占位文案按「这条实例有没有凭据」决定。 */
function markSecretPresence(inst) {
    if (!inst) return;
    const field = externalEl('externalToken_' + inst.platform);
    if (!field) return;
    const has = Boolean(externalLastPresent[inst.id]);
    field.dataset.present = has ? '1' : '0';
    if (!field.value) field.placeholder = has ? '已设置（留空表示不修改）' : '未设置';
}

/** 拉一次状态并渲染。 */
async function refreshExternalStatus() {
    if (externalStatusInFlight) return;
    externalStatusInFlight = true;
    try {
        const res = await fetch('/api/external/status', { cache: 'no-store' });
        const json = await res.json().catch(() => null);
        if (!json || !json.ok) {
            externalLastStatuses = {};
            externalLastLogins = {};
            externalLastPresent = {};
            renderExternalList();
            return;
        }
        externalLastStatuses = json.statuses || {};
        externalLastLogins = json.logins || {};
        externalLastPresent = json.present || {};
        // 首次进入时才用服务端配置回填表单，避免轮询把用户正在改的输入覆盖掉。
        if (!externalFormTouched || !externalLastConfig) {
            externalLastConfig = json.config || {};
        }
        renderExternalList();
        if (externalActiveId) {
            const inst = findInstance(externalActiveId);
            if (inst) {
                renderEditorStatus(inst);
                renderWeChatLogin(inst);
                renderQQLogin(inst);
                if (!externalFormTouched) fillEditorForm(inst);
            }
        }
    } catch (e) {
        externalLastStatuses = {};
        externalLastLogins = {};
        externalLastPresent = {};
        renderExternalList();
    } finally {
        externalStatusInFlight = false;
    }
}

function setInputValue(id, value) {
    const el = externalEl(id);
    if (el && !el.dataset.userEdited) el.value = value == null ? '' : String(value);
}

function setInputChecked(id, value) {
    const el = externalEl(id);
    if (el && !el.dataset.userEdited) el.checked = Boolean(value);
}

/** 人设卡下拉：空值表示跟随「人设与世界观」里的全局当前卡，与页面「会话人设」的读侧口径一致。 */
function renderExternalCardSelect(value) {
    const sel = externalEl('externalCardSelect');
    if (!sel) return;
    const cards = (typeof state !== 'undefined' && Array.isArray(state.characterCards)) ? state.characterCards : [];
    const currentId = (typeof state !== 'undefined') ? state.currentCardId : '';
    const current = cards.find((c) => c.id === currentId) || cards[0] || null;
    const currentLabel = current ? (current.name || '未命名') : '伊蕾娜';
    sel.textContent = '';
    const follow = document.createElement('option');
    follow.value = '';
    follow.textContent = '跟随当前人设卡（' + currentLabel + '）';
    sel.appendChild(follow);
    cards.forEach((card) => {
        const opt = document.createElement('option');
        opt.value = card.id;
        opt.textContent = (card.name || '未命名') + (card.title ? '（' + card.title + '）' : '');
        sel.appendChild(opt);
    });
    sel.value = value && cards.some((card) => card.id === value) ? value : '';
}

/** 配置视图回填。 */
function fillEditorForm(inst) {
    if (!inst) return;
    const meta = EXTERNAL_META[inst.platform] || EXTERNAL_META.onebot11;
    setInputValue('externalName', inst.name || meta.label);
    setInputChecked('externalEnabled', inst.enabled);
    if (inst.platform === 'onebot11') {
        setInputValue('externalWsUrl', inst.wsUrl || 'ws://127.0.0.1:3001');
    } else if (inst.platform === 'wechat') {
        setInputValue('externalWeChatBaseUrl', inst.baseUrl || 'https://ilinkai.weixin.qq.com');
        setInputValue('externalWeChatBotId', inst.botId || '');
    } else if (inst.platform === 'qq') {
        setInputValue('externalQQAppId', inst.appId || '');
        setInputChecked('externalQQSandbox', inst.sandbox);
    }
    renderExternalCardSelect(inst.cardId || '');
    setInputValue('externalWorldSetting', inst.worldSetting || '');
    setInputValue('externalCharacterPrompt', inst.characterPrompt || '');
    // 凭据永远不回显：只清空输入框，占位文案由 markSecretPresence 处理。
    const field = externalEl('externalToken_' + inst.platform);
    if (field) field.value = '';
}

/** 显示浮窗的「选平台」视图。 */
function showModalPicker() {
    const modal = externalEl('externalModal');
    if (!modal) return;
    externalActiveId = null;
    const picker = externalEl('externalModalPicker');
    const form = externalEl('externalModalForm');
    if (picker) picker.classList.remove('hidden');
    if (form) form.classList.add('hidden');
    const title = externalEl('externalModalTitle');
    if (title) title.textContent = '添加外部接口';
    const icon = externalEl('externalModalIcon');
    if (icon) icon.hidden = true;
    ['externalRemoveBtn', 'externalStopBtn', 'externalTestBtn', 'externalSaveBtn'].forEach((id) => {
        const el = externalEl(id);
        if (el) el.hidden = true;
    });
    const cancel = externalEl('externalModalCancel');
    if (cancel) cancel.textContent = '关闭';
    externalHint('');
    modal.classList.remove('hidden');
    renderExternalList();
}

/** 打开某条实例的配置视图；传 null 关闭浮窗。 */
function openExternalEditor(id) {
    const modal = externalEl('externalModal');
    if (!modal) return;
    if (!id) { closeExternalModal(); return; }
    const inst = findInstance(id);
    if (!inst) { closeExternalModal(); return; }
    externalActiveId = id;
    const meta = EXTERNAL_META[inst.platform] || EXTERNAL_META.onebot11;

    const picker = externalEl('externalModalPicker');
    const form = externalEl('externalModalForm');
    if (picker) picker.classList.add('hidden');
    if (form) form.classList.remove('hidden');

    const title = externalEl('externalModalTitle');
    if (title) title.textContent = inst.name || meta.label;
    const icon = externalEl('externalModalIcon');
    if (icon) { icon.src = meta.icon; icon.hidden = false; }

    const panes = { onebot11: 'externalPaneOneBot', wechat: 'externalPaneWeChat', qq: 'externalPaneQQ' };
    Object.entries(panes).forEach(([p, elId]) => {
        const el = externalEl(elId);
        if (el) el.classList.toggle('hidden', p !== inst.platform);
    });

    ['externalRemoveBtn', 'externalStopBtn', 'externalTestBtn', 'externalSaveBtn'].forEach((elId) => {
        const el = externalEl(elId);
        if (el) el.hidden = false;
    });
    const cancel = externalEl('externalModalCancel');
    if (cancel) cancel.textContent = '取消';

    ['externalName', 'externalEnabled', 'externalWsUrl',
        'externalWeChatBaseUrl', 'externalWeChatBotId', 'externalQQAppId', 'externalQQSandbox',
        'externalCardSelect', 'externalWorldSetting', 'externalCharacterPrompt']
        .forEach((elId) => { const el = externalEl(elId); if (el) delete el.dataset.userEdited; });
    fillEditorForm(inst);
    markSecretPresence(inst);
    renderEditorStatus(inst);
    renderWeChatLogin(inst);
    renderQQLogin(inst);
    externalHint('');
    modal.classList.remove('hidden');
    renderExternalList();
}

function closeExternalModal() {
    const modal = externalEl('externalModal');
    if (modal) modal.classList.add('hidden');
    externalActiveId = null;
    externalFormTouched = false;
    renderExternalList();
}

/**
 * 给新实例取一个不与现有方块重名的显示名。
 * 同一平台可以加多条，全都叫「QQ 官方机器人」时方块条上分不出谁是谁。
 */
function uniqueInstanceName(base) {
    const used = new Set(instances().map((inst) => String(inst.name || '').trim()));
    if (!used.has(base)) return base;
    for (let i = 2; i < 1000; i++) {
        const candidate = base + ' ' + i;
        if (!used.has(candidate)) return candidate;
    }
    return base;
}

/** 添加一条实例：浮窗关闭、方块条里出现新方块。配置留给用户点那个方块再进。 */
async function addExternalPlatform(platform) {
    if (!EXTERNAL_PLATFORMS.includes(platform)) return;
    const meta = EXTERNAL_META[platform];
    const inst = {
        id: newInstanceId(),
        platform,
        name: uniqueInstanceName(meta.label),
        enabled: false,
    };
    if (platform === 'onebot11') {
        inst.wsUrl = 'ws://127.0.0.1:3001';
    } else if (platform === 'wechat') {
        inst.baseUrl = 'https://ilinkai.weixin.qq.com';
    }
    const cfg = cloneConfig();
    cfg.instances = cfg.instances.concat([inst]);
    externalHint('添加中…');
    if (!(await postExternalConfig(cfg))) return;
    externalFormTouched = false;
    closeExternalModal();
    await refreshExternalStatus();
}

/** 读配置视图的表单，合并进某条实例。 */
function readEditorForm(inst) {
    const out = Object.assign({}, inst);
    out.name = String(externalEl('externalName')?.value || '').trim();
    out.enabled = Boolean(externalEl('externalEnabled')?.checked);
    if (inst.platform === 'onebot11') {
        out.wsUrl = String(externalEl('externalWsUrl')?.value || '').trim();
        delete out.selfId;
    } else if (inst.platform === 'wechat') {
        out.baseUrl = String(externalEl('externalWeChatBaseUrl')?.value || '').trim();
        out.botId = String(externalEl('externalWeChatBotId')?.value || '').trim();
    } else if (inst.platform === 'qq') {
        out.appId = String(externalEl('externalQQAppId')?.value || '').trim();
        out.sandbox = Boolean(externalEl('externalQQSandbox')?.checked);
    }
    out.cardId = String(externalEl('externalCardSelect')?.value || '').trim();
    out.worldSetting = String(externalEl('externalWorldSetting')?.value || '').trim();
    out.characterPrompt = String(externalEl('externalCharacterPrompt')?.value || '').trim();
    return out;
}

/** 复制一份当前配置（只保留共用项与实例列表）。 */
function cloneConfig() {
    const base = externalLastConfig || {};
    return {
        trigger: base.trigger || 'mention',
        systemPrompt: base.systemPrompt || '',
        replyPrefix: base.replyPrefix || '',
        maxContext: Number.isFinite(Number(base.maxContext)) ? Number(base.maxContext) : 6,
        instances: (base.instances || []).map((inst) => Object.assign({}, inst)),
    };
}

/** 用配置视图的表单拼出整份配置。 */
function buildConfigFromForms() {
    const cfg = cloneConfig();
    if (!externalActiveId) return cfg;
    cfg.instances = cfg.instances.map((inst) =>
        inst.id === externalActiveId ? readEditorForm(inst) : inst);
    return cfg;
}

/** 提交整份配置。返回是否成功。 */
async function postExternalConfig(cfg) {
    try {
        const res = await fetch('/api/external/config', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(cfg),
        });
        const json = await res.json().catch(() => null);
        if (!json || !json.ok) {
            externalHint('保存失败：' + ((json && json.message) || '未知原因'));
            return false;
        }
        externalLastConfig = json.config || cfg;
        return true;
    } catch (e) {
        externalHint('保存失败：' + String((e && e.message) || e));
        return false;
    }
}

function externalHint(text) {
    const el = externalEl('externalActionHint');
    if (el) el.textContent = text || '';
}

/** 保存当前实例并应用。凭据非空时先写进密钥表，再存配置。 */
async function saveExternalConfig() {
    const inst = findInstance(externalActiveId);
    if (!inst) { externalHint('先选一个接口'); return; }
    const worldText = String(externalEl('externalWorldSetting')?.value || '').trim();
    const characterText = String(externalEl('externalCharacterPrompt')?.value || '').trim();
    if (worldText.length + characterText.length > 400) {
        externalHint('独立世界观与独立人设补充合计最多 400 字');
        return;
    }
    const secret = String(externalEl('externalToken_' + inst.platform)?.value || '').trim();
    externalHint('保存中…');
    try {
        if (secret) {
            const res = await fetch('/api/external/secret', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ instanceId: inst.id, secret }),
            });
            const json = await res.json().catch(() => null);
            if (!json || !json.ok) {
                externalHint('凭据保存失败：' + ((json && json.message) || '未知原因'));
                return;
            }
            const field = externalEl('externalToken_' + inst.platform);
            if (field) field.value = '';
        }
        const cfg = buildConfigFromForms();
        if (!(await postExternalConfig(cfg))) return;
        persistExternalSecretsToKeystore();
        externalHint('已保存并应用');
        externalFormTouched = false;
        await refreshExternalStatus();
    } catch (e) {
        externalHint('保存失败：' + String((e && e.message) || e));
    }
}

/** 检查连接：只读服务端状态。 */
async function testExternalConnection() {
    externalHint('检查中…');
    try {
        const url = externalActiveId
            ? '/api/external/test?id=' + encodeURIComponent(externalActiveId)
            : '/api/external/test';
        const res = await fetch(url, { method: 'POST' });
        const json = await res.json().catch(() => null);
        if (!json) { externalHint('检查失败：本机服务没有返回内容'); return; }
        externalHint(String(json.message || (json.ok ? '连接正常' : '未连接')));
        await refreshExternalStatus();
    } catch (e) {
        externalHint('检查失败：' + String((e && e.message) || e));
    }
}

/** 断开当前实例（配置保留）。 */
async function stopExternal(id) {
    externalHint('正在断开…');
    try {
        const url = id
            ? '/api/external/stop?id=' + encodeURIComponent(id)
            : '/api/external/stop';
        await fetch(url, { method: 'POST' });
        externalHint('已断开');
        await refreshExternalStatus();
    } catch (e) {
        externalHint('断开失败：' + String((e && e.message) || e));
    }
}

/** 删除当前实例：停连接 + 清凭据 + 从方块条移除。 */
async function removeExternal() {
    const inst = findInstance(externalActiveId);
    if (!inst) return;
    const meta = EXTERNAL_META[inst.platform] || EXTERNAL_META.onebot11;
    if (typeof showCustomConfirm === 'function') {
        const ok = await showCustomConfirm('删除「' + (inst.name || meta.label) + '」？它的凭据也会一并清除。', '删除外部接口');
        if (!ok) return;
    }
    externalHint('正在删除…');
    try {
        const res = await fetch('/api/external/remove?id=' + encodeURIComponent(inst.id), { method: 'POST' });
        const json = await res.json().catch(() => null);
        if (!json || !json.ok) {
            externalHint('删除失败：' + ((json && json.message) || '未知原因'));
            return;
        }
        externalLastConfig = json.config || null;
        persistExternalSecretsToKeystore();
        closeExternalModal();
        externalHint('已删除');
        await refreshExternalStatus();
    } catch (e) {
        externalHint('删除失败：' + String((e && e.message) || e));
    }
}

/** 发起微信扫码登录。 */
async function startWeChatLogin() {
    const inst = findInstance(externalActiveId);
    if (!inst) return;
    externalHint('正在获取二维码…');
    try {
        const res = await fetch('/api/external/wechat/login?id=' + encodeURIComponent(inst.id), { method: 'POST' });
        const json = await res.json().catch(() => null);
        if (!json || !json.ok) {
            externalHint('获取二维码失败：' + ((json && json.message) || '未知原因'));
            return;
        }
        externalHint('请用微信扫码');
        externalLastLogins[inst.id] = json.login || {};
        renderWeChatLogin(inst);
        pollWeChatLogin(inst.id);
    } catch (e) {
        externalHint('获取二维码失败：' + String((e && e.message) || e));
    }
}

function pollWeChatLogin(id) {
    if (externalLoginTimer) clearInterval(externalLoginTimer);
    externalLoginTimer = setInterval(async () => {
        try {
            const res = await fetch('/api/external/wechat/login-status?id=' + encodeURIComponent(id), { cache: 'no-store' });
            const json = await res.json().catch(() => null);
            if (!json || !json.ok) return;
            const login = json.login || {};
            externalLastLogins[id] = login;
            renderWeChatLogin(findInstance(id));
            if (login.state === 'confirmed' || login.state === 'expired' || login.state === 'error') {
                stopWeChatLoginPoll();
                if (login.state === 'confirmed') {
                    persistExternalSecretsToKeystore();
                    externalHint('微信登录成功，已开始连接');
                    externalFormTouched = false;
                    await refreshExternalStatus();
                }
            }
        } catch (e) { /* 轮询失败忽略，下一轮再试 */ }
    }, 2000);
}

function stopWeChatLoginPoll() {
    if (externalLoginTimer) {
        clearInterval(externalLoginTimer);
        externalLoginTimer = null;
    }
}

/** 退出微信登录（清凭据）。 */
async function logoutWeChat() {
    const inst = findInstance(externalActiveId);
    if (!inst) return;
    externalHint('正在退出登录…');
    try {
        await fetch('/api/external/wechat/logout?id=' + encodeURIComponent(inst.id), { method: 'POST' });
        persistExternalSecretsToKeystore();
        externalHint('已退出微信登录');
        await refreshExternalStatus();
    } catch (e) {
        externalHint('退出失败：' + String((e && e.message) || e));
    }
}

/** 发起 QQ 扫码创建机器人。 */
async function startQQLogin() {
    const inst = findInstance(externalActiveId);
    if (!inst) return;
    externalHint('正在获取二维码…');
    try {
        const res = await fetch('/api/external/qq/login?id=' + encodeURIComponent(inst.id), { method: 'POST' });
        const json = await res.json().catch(() => null);
        if (!json || !json.ok) {
            externalHint('获取二维码失败：' + ((json && json.message) || '未知原因'));
            return;
        }
        externalHint('请用手机 QQ 扫码');
        externalLastLogins[inst.id] = json.login || {};
        renderQQLogin(inst);
        pollQQLogin(inst.id);
    } catch (e) {
        externalHint('获取二维码失败：' + String((e && e.message) || e));
    }
}

function pollQQLogin(id) {
    if (externalQQLoginTimer) clearInterval(externalQQLoginTimer);
    externalQQLoginTimer = setInterval(async () => {
        try {
            const res = await fetch('/api/external/qq/login-status?id=' + encodeURIComponent(id), { cache: 'no-store' });
            const json = await res.json().catch(() => null);
            if (!json || !json.ok) return;
            const login = json.login || {};
            externalLastLogins[id] = login;
            renderQQLogin(findInstance(id));
            if (login.state === 'confirmed' || login.state === 'expired' || login.state === 'error') {
                stopQQLoginPoll();
                if (login.state === 'confirmed') {
                    persistExternalSecretsToKeystore();
                    externalHint('QQ 机器人已创建，凭据已自动填入');
                    externalFormTouched = false;
                    await refreshExternalStatus();
                }
            }
        } catch (e) { /* 轮询失败忽略，下一轮再试 */ }
    }, 2000);
}

function stopQQLoginPoll() {
    if (externalQQLoginTimer) {
        clearInterval(externalQQLoginTimer);
        externalQQLoginTimer = null;
    }
}

/** 表单被用户改过就不再自动回填：否则轮询会把正在输入的值冲掉。 */
function markExternalFormTouched() {
    externalFormTouched = true;
}

function bindExternalSettings() {
    const bind = (id, fn) => {
        const el = externalEl(id);
        if (el && !el.dataset.bound) {
            el.dataset.bound = '1';
            el.addEventListener('click', fn);
        }
    };
    bind('externalModalClose', () => closeExternalModal());
    bind('externalModalCancel', () => closeExternalModal());
    bind('externalSaveBtn', () => { void saveExternalConfig(); });
    bind('externalTestBtn', () => { void testExternalConnection(); });
    bind('externalStopBtn', () => { void stopExternal(externalActiveId || ''); });
    bind('externalRemoveBtn', () => { void removeExternal(); });
    bind('externalWeChatLoginBtn', () => { void startWeChatLogin(); });
    bind('externalWeChatLogoutBtn', () => { void logoutWeChat(); });
    bind('externalQQLoginBtn', () => { void startQQLogin(); });

    // 方块条是动态渲染的：用事件委托，避免每次重绘都重新绑。
    const list = externalEl('externalList');
    if (list && !list.dataset.bound) {
        list.dataset.bound = '1';
        list.addEventListener('click', (e) => {
            if (e.target.closest('#externalAddBtn')) { showModalPicker(); return; }
            const tile = e.target.closest('.ext-tile[data-id]');
            if (tile) openExternalEditor(tile.dataset.id);
        });
    }
    // 浮窗：点选平台选项即添加；点遮罩关闭。
    const modal = externalEl('externalModal');
    if (modal && !modal.dataset.bound) {
        modal.dataset.bound = '1';
        modal.addEventListener('click', (e) => {
            if (e.target === modal) { closeExternalModal(); return; }
            const btn = e.target.closest('.ext-pick');
            if (btn) void addExternalPlatform(btn.dataset.platform);
        });
    }

    const inputs = [
        'externalName', 'externalEnabled', 'externalWsUrl',
        'externalWeChatBaseUrl', 'externalWeChatBotId', 'externalQQAppId', 'externalQQSandbox',
        'externalCardSelect', 'externalWorldSetting', 'externalCharacterPrompt',
        'externalToken_onebot11', 'externalToken_wechat', 'externalToken_qq',
    ];
    inputs.forEach((id) => {
        const el = externalEl(id);
        if (!el || el.dataset.touchBound) return;
        el.dataset.touchBound = '1';
        el.addEventListener('input', () => { el.dataset.userEdited = '1'; markExternalFormTouched(); });
        el.addEventListener('change', () => { el.dataset.userEdited = '1'; markExternalFormTouched(); });
    });
}

/** 进入高级设置分栏时启动：绑事件 + 拉一次状态 + 每 3 秒刷新。 */
function openExternalSettings() {
    detachExternalModal();
    bindExternalSettings();
    void refreshExternalStatus();
    if (!externalPollTimer) {
        externalPollTimer = setInterval(() => { void refreshExternalStatus(); }, 3000);
    }
}

/** 离开分栏 / 关闭设置时停掉轮询。 */
function closeExternalSettings() {
    if (externalPollTimer) {
        clearInterval(externalPollTimer);
        externalPollTimer = null;
    }
    stopWeChatLoginPoll();
    stopQQLoginPoll();
    const id = externalActiveId;
    closeExternalModal();
    // 页面离开就取消扫码轮询：否则后台一直挂着一条登录请求。
    if (id) {
        void fetch('/api/external/wechat/login-cancel?id=' + encodeURIComponent(id), { method: 'POST' }).catch(() => {});
        void fetch('/api/external/qq/login-cancel?id=' + encodeURIComponent(id), { method: 'POST' }).catch(() => {});
    }
}

window.ElainaExternal = {
    open: openExternalSettings,
    close: closeExternalSettings,
    refresh: refreshExternalStatus,
    save: saveExternalConfig,
    test: testExternalConnection,
    stop: stopExternal,
    activePlatform: () => {
        const inst = findInstance(externalActiveId);
        return inst ? inst.platform : null;
    },
};