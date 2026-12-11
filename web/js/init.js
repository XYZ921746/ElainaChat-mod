// 初始化与绑定：启动流程 / 分栏 / Live2D 设置。

// 行内提示元素（#modsHint / #skillsHint 等）的文案与配色写入。样式串必须跨流程保持一致；元素不存在时静默跳过。
function setHintText(el, text, cls) {
    if (el) { el.textContent = text; el.className = 'text-[11px] ' + (cls || 'text-dim'); }
}

// 多设备实时同步：订阅服务端 store 变更广播（SSE），按类型重渲染 —— 聊天记录重载会话列表（保留滚动位置与当前选中会话）、人设卡 / 收藏 / 定时任务重载对应 state、设置只更新内存值、主题立即应用、插件开关重载列表；记忆变更走独立的 memory-change 事件（权威在服务端，store 键不承载记忆）。任何一步出错只记日志，绝不影响本地使用。
function startMultiDeviceSync() {
    if (!window.Store || typeof window.Store.subscribeRemote !== 'function') return;
    // 告诉 Store 去哪读「本机当前会话列表」：远端变更合并必须看到用户刚发的消息、
    // 正在流式输出的回复 —— 它们只在 state.conversations 里，还没提交到缓存。
    if (typeof window.Store.setConversationSource === 'function') {
        window.Store.setConversationSource(() => state.conversations);
    }
    try {
        window.Store.subscribeRemote((keys) => {
            const has = (k) => keys.indexOf(k) >= 0;
            try {
                if (has('elaina_open_conversations') || has('elaina_open_categories')
                    || has('elaina_open_conv_tombstones')) {
                    // 别的设备删了会话：墓碑同步过来后本地也要跟着剔除，否则那条会一直留在侧栏。
                    if (has('elaina_open_conv_tombstones') && typeof applyConversationTombstonesToState === 'function') {
                        applyConversationTombstonesToState();
                    }
                    const keepId = state.currentConversationId;
                    // 保留本机未提交的改动：远端补丁里可能还没有它们，整份替换会把刚打的字丢掉。
                    const localPending = typeof Store._hasConvPending === 'function' && Store._hasConvPending();
                    // 缓存里已是「服务端 + 本机未提交改动」的合并结果（见 store.js 的
                    // applyRemoteConversations），所以这里只刷状态、不重置增量基线。
                    applyRemoteConversationsToState();
                    // 保持当前选中的会话：不能因为别人改了别的会话就把用户从正在看的对话里踢走。
                    state.currentConversationId = keepId;
                    if (typeof renderFolderList === 'function') renderFolderList();
                    // 本机有未提交的改动时不重载当前对话：正在流式输出的那条消息可能还没提交，
                    // 重载会把它换成服务端的旧版本，界面上表现为回复闪一下又退回空白。
                    const conv = localPending ? null : state.conversations.find((c) => c.id === state.currentConversationId);
                    if (conv && typeof loadConversation === 'function') {
                        const scroller = elements.conversationHistory;
                        const keepTop = scroller ? scroller.scrollTop : 0;
                        loadConversation(conv.id);
                        if (scroller) scroller.scrollTop = keepTop;
                    }
                }
                if (has('elaina_open_character_cards') || has('elaina_open_current_card') || has('elaina_open_character_card')) {
                    if (typeof loadCharacterCards === 'function') loadCharacterCards();
                    if (typeof loadCharacterCard === 'function') loadCharacterCard();
                    if (typeof renderCardSelect === 'function') renderCardSelect();
                }
                if (has('elaina_open_favorites') && typeof loadFavorites === 'function') loadFavorites();
                // 用户资料（称呼/头像/AI 印象）：名称变了消息行的称呼才对，其它设备也要跟着变。
                if (has('elaina_user_profile') && typeof loadUserProfile === 'function') loadUserProfile();
                if (has('elaina_open_tasks') && typeof renderScheduledTaskList === 'function') renderScheduledTaskList();
                if (has('elaina_open_settings') || has('elainachat_open_api_secrets')) {
                    if (has('elaina_open_settings')) loadSettings();
                    // 设置包里不含密钥（loadSettings 会剔掉它们）：只重载设置会把内存里的 Key 清空，
                    // 之后任何一次保存（含自动保存）都会把空值写回密钥库。密钥必须跟着重新读一遍。
                    if (typeof reloadApiSecretsFromStore === 'function') reloadApiSecretsFromStore();
                }
                if ((has('elaina_theme_template') || has('elaina_theme') || has('elaina_theme_custom'))
                    && window.ElainaTheme && typeof window.ElainaTheme.applyStored === 'function') {
                    window.ElainaTheme.applyStored();
                }
                if ((has('elaina_rd_bubble') || has('elaina_rd_texture'))
                    && window.ElainaRdVisual && typeof window.ElainaRdVisual.apply === 'function') {
                    window.ElainaRdVisual.apply();
                }
                if (has('elaina_auto_update_check')
                    && window.ElainaUpdate && typeof window.ElainaUpdate.syncAutoToggle === 'function') {
                    window.ElainaUpdate.syncAutoToggle();
                }
                if ((has('elaina_update_source') || has('elaina_update_source_url'))
                    && window.ElainaUpdate && typeof window.ElainaUpdate.syncSourceControls === 'function') {
                    window.ElainaUpdate.syncSourceControls();
                }
                if (keys.some((k) => k.indexOf('elaina_plugin') === 0 || k === 'elaina_plugins_enabled')
                    && window.ElainaMods && typeof window.ElainaMods.loadAll === 'function') {
                    window.ElainaMods.loadAll().catch(() => { /* 插件失败不影响其它同步 */ });
                }
            } catch (e) {
                console.warn('[Store] 应用远端改动时出错（不影响本地）', e);
            }
        });
    } catch (e) {
        console.warn('[Store] 多设备同步启动失败（不影响使用）', e);
    }
}

// 把扩展子项挪出滚动容器（仅窄屏）：#settingsTabNav 与 #settingsTopBar 的 overflow:auto 在窄屏会裁掉绝对定位的子项，而放开 overflow 会让滚动失效，故挂到 overflow:hidden 的 #settingsPanel；宽屏导航是左侧竖排一列、不受影响。
const EXT_FLOAT_MQ = '(max-width: ' + MOBILE_BREAKPOINT + 'px)';
function syncExtMenuParent() {
    const menu = document.querySelector('.ext-nav-children');
    const group = document.getElementById('settingsExtNav');
    const panel = document.getElementById('settingsPanel');
    if (!menu || !group || !panel) return;
    const wantFloat = window.matchMedia(EXT_FLOAT_MQ).matches;
    if (wantFloat && menu.parentElement !== panel) {
        menu.classList.add('ext-menu-floating');
        panel.appendChild(menu);
    } else if (!wantFloat && menu.parentElement !== group) {
        menu.classList.remove('ext-menu-floating', 'is-open', 'is-closing');
        group.appendChild(menu);
    }
}

// 密钥输入框的掩码由 base.css 的 .secret-input 提供（-webkit-text-security），
// 避开 Chrome 密码管理器把 API Key 当站点密码存进浏览器密码库。
// 老引擎不支持该属性时退回 password，至少不把 Key 明文露出来；动态插入的卡片也要跟上。
function maskSecretInputsFallback(root) {
    const scope = root && root.nodeType === 1 ? root : document;
    if (scope.matches && scope.matches('input.secret-input')) scope.type = 'password';
    if (typeof scope.querySelectorAll !== 'function') return;
    scope.querySelectorAll('input.secret-input').forEach((el) => { el.type = 'password'; });
}
function initSecretInputMask() {
    // 用户一旦往密钥框里打字就标记为“有草稿”：检测 / 获取模型据此决定是否把值随请求直发。
    // 用委托监听而不是给每个框单独绑：卡片是动态重建的，逐次绑会漏。
    document.addEventListener('input', (ev) => {
        const el = ev.target;
        if (el && el.classList && el.classList.contains('secret-input')) el.dataset.secretDirty = '1';
    }, true);
    if (typeof CSS === 'undefined' || !CSS.supports || CSS.supports('-webkit-text-security', 'disc')) return;
    maskSecretInputsFallback(document);
    new MutationObserver((mutations) => {
        for (const m of mutations) {
            for (const node of m.addedNodes) {
                if (node.nodeType === 1) maskSecretInputsFallback(node);
            }
        }
    }).observe(document.body, { childList: true, subtree: true });
}

// 模型列表接口的地址：OpenAI 系 Base URL 惯例带 /v1，故直接拼 /models；Anthropic 惯例不带，而它的 Models API 在 /v1/models，直接拼会 404。这条规则必须与对话网关（internal/relay/chat.go 的 buildAnthropicChat）拼 /messages 的规则一致，否则会出现"对话能通、获取模型 404"。
async function init() {
    initSecretInputMask();
    syncViewportHeight();
    // 锁屏判定与读数据并行发起：判定要先等内嵌服务端口、再问一次服务端，串在这里会让
    // 每个用户（包括绝大多数没设密码的）白等那一段。真正挡首屏的是下面那次 await。
    const unlockGate = typeof startUnlockGate === 'function' ? startUnlockGate() : Promise.resolve(true);
    // 后端存活监测不依赖数据加载：越早开始，掉线横幅越早出现（监视器自带启动宽限，
    // APK 会先等 __nodeReadyPromise，不会把「服务正在启动」误报成异常）。
    void window.ServerHealth?.start?.();
    // 先把 data/ 里的数据读进内存缓存（必须在任何读取之前）：Web 用同步 XHR、APK 用异步 Filesystem，这里 await 一次读完；两条路都不让业务代码写平台判断，差异全在 store.js 里。
    await Store.bootstrap();
    // 首帧外观由 index.html 的内联脚本按启动快照回放；这里读完真实数据后再校准一次并更新快照（首次访问无快照、APK 上尤其必要）。
    try { if (window.ElainaTheme) window.ElainaTheme.applyStored(); } catch (e) { /* 忽略 */ }
    // 气泡/光晕偏好的处境与主题相同：求值阶段读到的可能是空缓存，这里必须重放。
    try { if (window.ElainaRdVisual) window.ElainaRdVisual.apply(); } catch (e) { /* 忽略 */ }
    loadSettings();
    await loadApiSecrets();
    // 预热「实现方式」的可用性探测：手机操作的能力注入与"运行方式"弹窗都读 backendStatus，而它只有 detectBackend / refreshBackendStatus 会写；不预热的话，用户打开设置面板前模型会收到"当前未启用"。异步、不阻塞启动。
    void refreshBackendStatus();
    // 把技能（/api/skills 扫出的 SKILL.md）同步进操作注册表作纯知识条目；必须在这里做一次而非等打开设置面板，模型在提示词里要看到"这台机器上有哪些资料"。异步、失败静默。
    void syncSkillKnowledge();
    // 保存失败要让用户看得见（见 store.js 的 Web 后端）：服务端虽会明确拒绝，但那是"数据还在内存、没落盘"，不提示的话用户关掉页面改动就真丢了。
    window.addEventListener('elaina:store-save-failed', (ev) => {
        const d = (ev && ev.detail) || {};
        if (typeof showStoreSaveAlert === 'function') showStoreSaveAlert(d);
    });
    // 把用户配置的 MCP 服务器工具注册进操作注册表：必须在第一次组装工具清单之前做，否则第一轮对话看不到它们，而"刚配好就说话"是最常见路径。异步、失败静默。
    if (window.ElainaMcp && typeof window.ElainaMcp.registerMcpOps === 'function') {
        void window.ElainaMcp.registerMcpOps();
    }
    loadCharacterCard();
    loadConversations();
    // 墓碑过滤要紧随会话加载：离线删除后重启时服务端列表里还带着那条，
    // 只发墓碑不本地过滤，它会在界面上复活一次再消失。
    if (typeof applyConversationTombstonesToState === 'function') applyConversationTombstonesToState();
    loadFavorites();
    loadMemoryCore();
    // 记忆权威在服务端 SQLite（M2b）：页面从零开始，canonical 由 recoverStagedMemoryCore 拉取，
    // 顺带把上次记忆库不可用期间暂存的改动并回权威。失败静默保留本地（空）数据；
    // 其它设备的记忆变更走 store SSE 的 memory-change 事件。
    if (typeof recoverStagedMemoryCore === 'function') recoverStagedMemoryCore().catch(() => {});
    loadUserProfile();
    // 成就系统与「星屑之日」生日模式：必须排在 Store.bootstrap() 之后 refresh（见 ready 闸门）—— 其脚本在 bootstrap 之前求值，那时 Store 缓存为空，读到的成就表必空、生日状态必丢；生日模式住在 birthday 插件里，收到 app-ready 广播后自己读盘并启动看门狗。
    try { if (window.ElainaAchievements) window.ElainaAchievements.refresh(); } catch (e) { /* 忽略 */ }
    // 网瘾鱼自动学习：Store 已加载、模型可用后再排期；只影响开启该模式的桌面端。
    try { if (typeof initBiliAutoLearning === 'function') initBiliAutoLearning(); } catch (e) { /* 忽略 */ }
    // 多设备实时同步。只在 Web 生效：APK 单设备且 Store 走本机服务，不存在"别的设备改了"。
    startMultiDeviceSync();
    elements.textInput.value = '';
    document.getElementById('initialTextInput').value = '';
    elements.sidebarSearchInput.value = '';
    elements.notesSearch.value = '';
    syncThinkingModeControls();
    updateComposerSendVisibility();

    loadDailyQuote();

    startGreetingTyping();

    bindAppEvents();

    updateNotesBadge();
    // 首屏走哪套按设备本身（IS_MOBILE_DEVICE）而不是打开时的窗口宽度：设备属性不随窗口变，电脑把窗口拖窄仍是电脑；
    // 宽度只决定外壳形态（CSS @media 实时响应），不决定这是哪类设备 —— 与 auth.js / mod-market.js 的取用同一原则。
    if (IS_MOBILE_DEVICE) {
        // 移动端每次进入先落在新对话欢迎页，不直接恢复上次聊天内容。
        state.currentConversationId = null;
    }
    renderFolderList();

    // 建首屏之前才等锁屏结论：数据已经读完了，这里等的只是「要不要先问密码」。
    // 设了密码时这一步会一直挂到用户输对；没设密码时判定通常早已完成，几乎不耗时。
    await unlockGate;

    if (IS_MOBILE_DEVICE) {
        showInitialState();
        // 地址栏里是哪一页就先落在哪一页（/notes/、/settings/model/ 这类），并且必须在首帧门放行与公告之前完成：否则刷新会先闪一下首页。
        try { window.ElainaRouter?.applyInitial?.(); } catch (e) { console.warn('[Router] 首屏路由应用失败（按对话页继续）', e); }
        try { if (typeof applyStoredChromeState === 'function') applyStoredChromeState(); } catch (e) { /* 侧栏 / 顶栏状态失败不阻塞启动 */ }
        const announcementPending = openAnnouncementDeferred();
        startAnnouncements();
        // 提前 return 不能漏掉与电脑路径共用的启动收尾：定时任务轮询（漏了手机的定时任务永不触发）与 app-ready（漏了插件永远等不到启动信号）。
        setInterval(checkScheduledTasks, 30000);
        try { window.ElainaMods?.markAppReady?.({ announcementPending }); } catch (e) { /* 插件系统异常不影响启动 */ }
        window.ElainaBootDone = true;
        // 首屏已定（showInitialState 已把首页状态与顶栏模式切好），可以放行首帧门。
        try { window.ElainaUiGate?.ready?.(); } catch (e) { /* 门不存在时按无门处理 */ }
        // 首屏建完才摘锁屏：早摘会露出还没建好的壳层。
        if (typeof finishUnlockScreen === 'function') finishUnlockScreen();
        return;
    }
    const hasConversation = Boolean(state.currentConversationId);
    if (hasConversation) {
        const conv = state.conversations.find(c => c.id === state.currentConversationId);
        if (conv && conv.messages.length > 0) {
            loadConversation(conv.id);
        }
    }
    // 桌面路径同理：会话 / 首页已定，再按地址栏打开目标页；同样排在公告与首帧门之前。
    try { window.ElainaRouter?.applyInitial?.(); } catch (e) { console.warn('[Router] 首屏路由应用失败（按对话页继续）', e); }
    try { if (typeof applyStoredChromeState === 'function') applyStoredChromeState(); } catch (e) { /* 侧栏 / 顶栏状态失败不阻塞启动 */ }
    const announcementPending = openAnnouncementDeferred();
    startAnnouncements();
    setInterval(checkScheduledTasks, 30000);
    // 通知插件系统：应用初始化完成（Store 已读完、界面已就绪）。mod 在 DOMContentLoaded 就加载、早于本函数，拿不到信号就只能自己猜时机；announcementPending 一并带过去，晚注册的生日插件据此把开场彩蛋推迟到首次公告之后。
    try { window.ElainaMods?.markAppReady?.({ announcementPending }); } catch (e) { /* 插件系统异常不影响启动 */ }
    window.ElainaBootDone = true;
    // 首屏已定，可以放行首帧门（见 index.html 的门探针）。
    try { window.ElainaUiGate?.ready?.(); } catch (e) { /* 门不存在时按无门处理 */ }
    if (typeof finishUnlockScreen === 'function') finishUnlockScreen();
}

// 公告与生日彩蛋的先后经广播协调（announcement-pending / announcement-closed），宿主不直接引用生日插件（AGENTS.md D3）。
if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
} else {
    init();
}
