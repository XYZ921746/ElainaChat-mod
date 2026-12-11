/* 启动后的界面辅助：公告延迟、侧栏开关、视口高度、设置分栏切换、自定义下拉。 */
'use strict';

function openAnnouncementDeferred() {
    try {
        if (typeof hasAgreedAnnouncement === 'function' && hasAgreedAnnouncement()) return false;
    } catch (e) { /* 判断出错时按"没同意过"处理，宁可多弹一次也不该永远不弹 */ }

    // 先广播"将要出现"：生日插件必须在**彩蛋演之前**知道，否则收到就晚了
    try { window.ElainaMods?.emit?.('announcement-pending', {}); } catch (e) { /* 忽略 */ }
    loadAnnouncement().then(openAnnouncement);
    return true;
}

function syncViewportHeight() {
    const viewport = window.visualViewport;
    const viewportHeight = viewport?.height || window.innerHeight;
    const viewportTop = isMobile() ? Math.max(0, viewport?.offsetTop || 0) : 0;
    if (viewportHeight) document.documentElement.style.setProperty('--app-height', `${Math.round(viewportHeight)}px`);
    document.documentElement.style.setProperty('--viewport-offset-top', `${Math.round(viewportTop)}px`);
}

function keepFocusedComposerVisible(input) {
    if (!input || window.innerWidth > 980) return;
    const align = () => {
        if (document.activeElement !== input) return;
        syncViewportHeight();
        input.scrollIntoView({ block: 'nearest', inline: 'nearest' });
        if (input === elements.textInput && elements.conversationHistory) {
            elements.conversationHistory.scrollTop = elements.conversationHistory.scrollHeight;
        }
    };
    requestAnimationFrame(align);
    setTimeout(align, 180);
    setTimeout(align, 360);
}

// 宽屏：对话面板的展开 / 收起 —— 只收起「对话列表 + 分类」栏，76px 竖栏保留；窄屏是抽屉，不参与布局。
// 每次进入一个视图（首页 / 对话页 / 整页）默认展开；同一视图内的重绘不覆盖用户按「对话」按钮做的收展。
// 浮层只临时收起，关闭后恢复当前视图的收展状态；整页仍强制收起，回来时重新按默认展开。
let sidebarViewKey = '';
let sidebarUserIntent = '';   // 'collapsed' | 'expanded' | ''（本次进入视图后还没手动选过）

function sidebarBaseView() {
    const initEl = document.getElementById('initialState');
    const home = initEl ? !initEl.classList.contains('hidden') : false;
    let onPage = false;
    try { onPage = Boolean(state.notesMode || state.diaryMode || state.memoryPageMode || state.achievementsMode); } catch (e) { onPage = false; }
    if (onPage) return 'page';
    return home ? 'home' : 'conversation';
}

function sidebarOverlayOpen() {
    return ['settingsOverlay', 'marketOverlay'].some((id) => {
        const el = document.getElementById(id);
        return el && !el.classList.contains('hidden');
    });
}

function setSidebarCollapsed(collapsed) {
    if (isMobile()) return;
    document.documentElement.classList.toggle('rd-sidebar-collapsed', Boolean(collapsed));
}

/** 「对话」按钮的提示与角标：宽屏是收展开关，整页上则是返回对话。 */
function syncRailChatToggleHint(view, collapsed) {
    const btn = document.getElementById('railChatBtn');
    if (!btn) return;
    const navigates = view === 'page';
    btn.classList.toggle('is-rail-nav', navigates);
    const label = navigates ? '返回对话' : (collapsed ? '展开对话列表' : '收起对话列表');
    btn.title = label;
    btn.setAttribute('aria-label', label);
}

function applySidebarForView(view) {
    if (view === 'page') {
        setSidebarCollapsed(true);
        syncRailChatToggleHint(view, true);
        return;
    }
    const collapsed = sidebarUserIntent ? sidebarUserIntent === 'collapsed' : false;
    setSidebarCollapsed(collapsed);
    syncRailChatToggleHint(view, collapsed);
}

function toggleSidebarPanel() {
    if (isMobile()) return;
    const collapsed = !document.documentElement.classList.contains('rd-sidebar-collapsed');
    sidebarUserIntent = collapsed ? 'collapsed' : 'expanded';
    setSidebarCollapsed(collapsed);
    syncRailChatToggleHint(sidebarBaseView(), collapsed);
    persistChromeState();
}

/** 顶栏挂件的当前位置：x 是顶栏宽度内的比例（0.06–0.94），y 是离顶栏下沿的像素（4–26）。 */
let topbarPullPos = { x: 0.5, y: 8 };

/** 把当前侧栏 / 顶栏状态写进 data/（跨刷新/设备）并刷新首帧快照（只负责首帧不闪）。 */
function persistChromeState() {
    const root = document.documentElement;
    const hidden = root.classList.contains('rd-sidebar-hidden');
    // 持久化的是用户自己的收展选择：整页 / 浮层为了布局会强制收起侧栏，
    // 那个瞬时状态不能当成用户设置，否则在语笺 / 设置页刷新一次就会把用户的「展开」改写成「收起」。
    const userCollapsed = sidebarUserIntent === 'collapsed';
    // 首帧快照记录当前实际呈现：整页 / 浮层打开时侧栏确实是收起的，回放这个值才不会先闪一下展开。
    const effectiveCollapsed = root.classList.contains('rd-sidebar-collapsed');
    const topbarHidden = root.classList.contains('rd-topbar-hidden');
    try {
        if (window.Store && typeof Store.setItem === 'function') {
            Store.setItem('elaina_rd_sidebar_hidden', hidden ? '1' : '0');
            Store.setItem('elaina_rd_sidebar_collapsed', userCollapsed ? '1' : '0');
            Store.setItem('elaina_rd_topbar_hidden', topbarHidden ? '1' : '0');
            Store.setItem('elaina_rd_topbar_pull', JSON.stringify(topbarPullPos));
            // 收展 / 拖动是点一下就想记住的状态：不等 800ms 防抖，避免点完立刻刷新时 data/ 还没落盘。
            if (typeof Store._flush === 'function') Store._flush();
        }
    } catch (e) { /* 持久化失败只影响下次刷新 */ }
    try {
        if (window.Store && Store.bootChromeSnapshot) {
            Store.bootChromeSnapshot.set(JSON.stringify({
                hidden,
                collapsed: effectiveCollapsed,
                topbarHidden,
                pullX: topbarPullPos.x,
                pullY: topbarPullPos.y,
            }));
        }
    } catch (e) { /* 快照失败只影响下次首帧 */ }
}

function setSidebarHidden(hidden) {
    if (isMobile()) return;
    const on = document.documentElement.classList.toggle('rd-sidebar-hidden', Boolean(hidden));
    const btn = document.getElementById('sidebarHandle');
    if (btn) {
        const label = on ? '显示侧边栏' : '隐藏侧边栏';
        btn.title = label;
        btn.setAttribute('aria-label', label);
    }
}

function toggleSidebarHidden() {
    if (isMobile()) return;
    const hidden = !document.documentElement.classList.contains('rd-sidebar-hidden');
    setSidebarHidden(hidden);
    persistChromeState();
}

function setTopbarHidden(hidden) {
    if (isMobile()) return;
    const on = document.documentElement.classList.toggle('rd-topbar-hidden', Boolean(hidden));
    const btn = document.getElementById('topbarPull');
    if (btn) {
        const label = on ? '放下顶栏' : '卷起顶栏';
        btn.title = label;
        btn.setAttribute('aria-label', label);
    }
    // 顶栏卷起时模型按钮不可见，卡片挂绳必须跟着收起；放下后按新位置重新接上。
    if (typeof syncConversationPromptConnector === 'function') {
        const run = function () {
            if (window.requestAnimationFrame) window.requestAnimationFrame(syncConversationPromptConnector);
            else window.setTimeout(syncConversationPromptConnector, 16);
        };
        run();
        // 顶栏高度有 .26s 过渡，收起 / 放下结束时再量一次按钮位置。
        window.setTimeout(syncConversationPromptConnector, 320);
    }
}

function toggleTopbarHidden() {
    if (isMobile()) return;
    const hidden = !document.documentElement.classList.contains('rd-topbar-hidden');
    setTopbarHidden(hidden);
    persistChromeState();
}

function setTopbarPullPosition(x, y) {
    const px = Math.round(Math.min(0.94, Math.max(0.06, Number.isFinite(x) ? x : 0.5)) * 10000) / 10000;
    const py = Math.round(Math.min(26, Math.max(4, Number.isFinite(y) ? y : 8)) * 10) / 10;
    topbarPullPos = { x: px, y: py };
    const root = document.documentElement;
    root.style.setProperty('--topbar-pull-x', (px * 100).toFixed(3) + '%');
    root.style.setProperty('--topbar-pull-y', py.toFixed(1) + 'px');
}

/** 挂件拖动：左右限制在顶栏内，上下只允许离下沿 4–26px；拖动结束才落盘，单击仍然是收展。 */
function initTopbarPullDrag() {
    const btn = document.getElementById('topbarPull');
    if (!btn) return;
    let drag = null;
    let suppressClick = false;
    btn.addEventListener('click', (ev) => {
        if (suppressClick) { suppressClick = false; ev.preventDefault(); return; }
        toggleTopbarHidden();
    });
    btn.addEventListener('pointerdown', (ev) => {
        if (ev.button !== undefined && ev.button !== 0) return;
        drag = { id: ev.pointerId, startX: ev.clientX, startY: ev.clientY, moved: false };
        try { btn.setPointerCapture(ev.pointerId); } catch (e) { /* 老 WebView 没有指针捕获 */ }
    });
    btn.addEventListener('pointermove', (ev) => {
        if (!drag || ev.pointerId !== drag.id) return;
        const dx = ev.clientX - drag.startX;
        const dy = ev.clientY - drag.startY;
        if (!drag.moved && Math.hypot(dx, dy) < 4) return;
        drag.moved = true;
        btn.classList.add('is-dragging');
        const header = document.getElementById('chatHeader');
        if (!header) return;
        const rect = header.getBoundingClientRect();
        setTopbarPullPosition(
            rect.width ? (ev.clientX - rect.left) / rect.width : 0.5,
            ev.clientY - rect.bottom
        );
    });
    const end = (ev) => {
        if (!drag) return;
        if (ev.pointerId !== undefined && ev.pointerId !== drag.id) return;
        const moved = drag.moved;
        drag = null;
        btn.classList.remove('is-dragging');
        try { btn.releasePointerCapture(ev.pointerId); } catch (e) { /* 忽略 */ }
        if (moved) {
            suppressClick = true;
            persistChromeState();
            // 拖动后浏览器不一定补 click；给抑制标记一个短寿命，避免吞掉下一次真正的点击。
            window.setTimeout(() => { suppressClick = false; }, 350);
        }
    };
    btn.addEventListener('pointerup', end);
    btn.addEventListener('pointercancel', end);
}

/** 数据读完后校准：data/ 是权威，首帧快照只负责不闪；同时把上次的手动收展 / 顶栏状态恢复出来。 */
function applyStoredChromeState() {
    if (isMobile()) return;
    let hidden = false;
    let topbarHidden = false;
    let intent = '';
    let pull = { x: 0.5, y: 8 };
    try {
        hidden = Store.getItem('elaina_rd_sidebar_hidden') === '1';
        topbarHidden = Store.getItem('elaina_rd_topbar_hidden') === '1';
        const collapsed = Store.getItem('elaina_rd_sidebar_collapsed');
        if (collapsed === '1' || collapsed === '0') intent = collapsed === '1' ? 'collapsed' : 'expanded';
        const rawPull = Store.getItem('elaina_rd_topbar_pull');
        if (rawPull) {
            const parsed = JSON.parse(rawPull);
            pull = { x: Number(parsed.x), y: Number(parsed.y) };
        }
    } catch (e) { /* 读失败按默认 */ }
    sidebarUserIntent = intent;
    sidebarViewKey = sidebarBaseView();
    setSidebarHidden(hidden);
    setTopbarHidden(topbarHidden);
    setTopbarPullPosition(pull.x, pull.y);
    syncSidePanelForView();
    persistChromeState();
}

/** 浮层只强制收起；换视图则清掉上一次的手动选择，按默认展开（整页除外）。 */
function syncSidePanelForView() {
    if (isMobile()) {
        // 窄屏「对话」是导航而不是收展开关，避免把宽屏留下的提示带到手机上。
        const btn = document.getElementById('railChatBtn');
        if (btn) {
            btn.classList.remove('is-rail-nav');
            btn.title = '对话';
            btn.setAttribute('aria-label', '对话');
        }
        return;
    }
    if (sidebarOverlayOpen()) {
        setSidebarCollapsed(true);
        return;
    }
    const view = sidebarBaseView();
    if (view !== sidebarViewKey) {
        sidebarViewKey = view;
        sidebarUserIntent = '';
    }
    applySidebarForView(view);
}

/** 用观察整页容器的显隐来同步面板，而不是在每个 enter/exit 里各补一句：入口太多（竖栏、设置分栏、插件跳转、系统返回），漏一处就有一条路径不收起。 */
function watchSidePanel() {
    if (window.MutationObserver) {
        let scheduled = false;
        const schedule = () => {
            if (scheduled) return;
            scheduled = true;
            const run = () => { scheduled = false; syncSidePanelForView(); };
            if (window.requestAnimationFrame) window.requestAnimationFrame(run);
            else window.setTimeout(run, 16);
        };
        ['initialState', 'conversationHistory', 'notesPage', 'diaryPage', 'memoryPage', 'achievementsPage', 'settingsOverlay', 'marketOverlay'].forEach((id) => {
            const el = document.getElementById(id);
            if (el) new MutationObserver(schedule).observe(el, { attributes: true, attributeFilter: ['class'] });
        });
    }
    syncSidePanelForView();
    try {
        const mq = window.matchMedia('(max-width: ' + MOBILE_BREAKPOINT + 'px)');
        if (mq && mq.addEventListener) mq.addEventListener('change', syncSidePanelForView);
    } catch (e) { /* 老 WebView 没有 addEventListener 时只在启动时同步一次 */ }
}

function closeSidebarDrawer() {
    if (window.innerWidth > 980) return;
    closeConversationContextMenu();
    document.body.classList.remove('sidebar-open');
    closeOverlayPanel(elements.sidebarOverlay);
    elements.initialState.classList.remove('sidebar-underlay-hidden');
    elements.floatingMic.classList.remove('sidebar-underlay-hidden');
}

// 设置分栏 Tab 切换
function switchSettingsTab(name) {
    const extWasActive = Boolean(document.getElementById('tab-mods')?.classList.contains('active-panel'));
    const extNavVisible = Boolean(document.getElementById('settingsTabNav')?.getClientRects().length);
    // 二级页只属于当前分栏：切栏时先退回卡片，避免内容留在原页面。
    if (typeof closeSettingsSubpage === 'function') closeSettingsSubpage();
    // 选择器不能用 `:scope` 之类只限**主导航**：插件注册的分栏按钮也带 .settings-tab-btn，必须一视同仁。
    document.querySelectorAll('.settings-tab-btn').forEach(b => b.classList.toggle('active', b.dataset.settingsTab === name));
    document.querySelectorAll('.settings-tab-panel').forEach(p => p.classList.toggle('active-panel', p.id === name));
    // 宽屏分栏切换给一次轻入场；窄屏由 mobile-shell 的观察者走 mm-slide-in-right，两边各一套不叠加。
    if (window.innerWidth > 980) {
        const activePanel = document.querySelector('.settings-tab-panel.active-panel');
        if (activePanel) {
            activePanel.classList.remove('settings-panel-in');
            void activePanel.offsetWidth;
            activePanel.classList.add('settings-panel-in');
        }
    }
    // 进入「扩展」时保证里面恰好有一个子面板可见：分栏可从多条路径切进来（导航点击、程序化切栏、恢复上次分栏、插件跳转）。
    if (name === 'tab-mods' && typeof ensureExtTab === 'function') {
        ensureExtTab();
        // 从别的分栏进来时展开一次子分栏；本来就停在扩展页时不抢用户的收起动作（父项自己是 toggle）。
        if (!extWasActive && extNavVisible && typeof switchExtTab === 'function') {
            let wanted = 'ext-mod';
            try { if (typeof state !== 'undefined' && state && state._extTab) wanted = state._extTab; } catch (e) { /* 状态未就绪时回插件页 */ }
            switchExtTab(wanted, { forceOpen: true, noScroll: true });
        }
    }
    // 「模型」分栏每次切进来都回到入口列表；具体分页由 openSettingsAt 的深链再切。
    if (name === 'tab-model' && typeof resetModelSectionPage === 'function') resetModelSectionPage();
    // 切到别的分栏时收起扩展子分栏：菜单留在原地会像"浮在一个不相干的分栏上"。
    if (name !== 'tab-mods') {
        const extGroup = document.getElementById('settingsExtNav');
        const extMenu = document.querySelector('.ext-nav-children.ext-menu-floating');
        const extOpen = Boolean((extGroup && extGroup.classList.contains('is-open')) || (extMenu && extMenu.classList.contains('is-open')));
        if (extOpen && typeof switchExtTab === 'function') switchExtTab('ext-mod', { forceClose: true });
    }
    // 让选中的分栏滚进可视区（手机必需：程序化切换不会自动滚）；'smooth' 在部分旧 WebView 不支持，用 try 兜底。
    try {
        const nav = document.getElementById('settingsTabNav');
        const btn = nav && nav.querySelector(`.settings-tab-btn[data-settings-tab="${name}"]`);
        if (btn && typeof btn.scrollIntoView === 'function') {
            btn.scrollIntoView({ block: 'nearest', inline: 'nearest', behavior: 'smooth' });
        }
    } catch (e) {
        try {
            const nav = document.getElementById('settingsTabNav');
            const btn = nav && nav.querySelector(`.settings-tab-btn[data-settings-tab="${name}"]`);
            if (btn) btn.scrollIntoView();
        } catch (e2) { /* 滚不动也不影响切栏本身 */ }
    }
    // 日志分栏：进来时开始拉取与轮询，离开时停掉 —— 它每 2 秒打一次 /api/logs/tail，不停的话停在别的分栏也在拉。
    try {
        if (window.LogViewer) {
            if (name === 'tab-log') window.LogViewer.open();
            else window.LogViewer.close();
        }
    } catch (e) { /* 日志模块出问题不该影响切栏 */ }
    // 外部接口：进分栏才轮询状态、离开就停 —— 与日志同一个理由（3 秒一次，停着也在打）。
    try {
        if (window.ElainaExternal) {
            if (name === 'tab-advanced') window.ElainaExternal.open();
            else window.ElainaExternal.close();
        }
    } catch (e) { /* 外部接口模块出问题不该影响切栏 */ }
    // 通知插件：某个分栏被显示了。插件分栏的 render(container) 是**延迟调用**的 —— 挂载时只建空壳，真被点开才渲染。
    try {
        document.dispatchEvent(new CustomEvent('elaina:settings-tab', { detail: { name } }));
    } catch (e) { /* 环境不支持 CustomEvent 也不该影响切栏 */ }
}

// 点击走**事件委托**，而不是"查一遍现有按钮再逐个绑"：插件分栏的按钮是页面加载**之后**才由 mods.js 插进来的，逐按钮绑定对它们完全无效 —— 表现是"插件分栏出现了，点了没反应"。
(function bindSettingsTabNav() {
    const nav = document.getElementById('settingsTabNav');
    if (!nav) return;
    nav.addEventListener('click', (ev) => {
        const btn = ev.target && ev.target.closest ? ev.target.closest('.settings-tab-btn') : null;
        if (btn && nav.contains(btn)) switchSettingsTab(btn.dataset.settingsTab);
    });
})();

// 宿主插槽集中在 web/js/host-slots.js —— 那是插件作者唯一需要看的契约面；本文件只负责分栏**行为**（切换函数与事件委托），不负责挖插槽。
// 设置下拉（含「当前会话设定」弹窗里的两个）：原生 <select> 的面板由系统绘制、CSS 选不中它，故自绘一个主题化列表；select **原样保留**（仍是取值来源），只拦 mousedown，点选项时写回 value 并派发冒泡 change。
let cselectPanel = null;
let cselectOwner = null;

function closeCselect() {
    if (cselectPanel) { cselectPanel.remove(); cselectPanel = null; }
    if (cselectOwner) { cselectOwner.classList.remove('cselect-open'); cselectOwner = null; }
}

function openCselect(select) {
    closeCselect();
    const rect = select.getBoundingClientRect();
    const panel = document.createElement('div');
    panel.className = 'cselect-panel';
    panel.setAttribute('role', 'listbox');
    panel.style.left = rect.left + 'px';
    panel.style.width = rect.width + 'px';
    let any = false;
    Array.prototype.forEach.call(select.options, (opt) => {
        if (opt.hidden || opt.disabled) return;
        const item = document.createElement('button');
        item.type = 'button';
        item.className = 'model-combo-item';
        item.setAttribute('role', 'option');
        item.textContent = opt.textContent;
        if (opt.value === select.value) item.classList.add('is-current');
        item.addEventListener('click', () => {
            if (select.value !== opt.value) {
                select.value = opt.value;
                select.dispatchEvent(new Event('change', { bubbles: true }));
            }
            closeCselect();
        });
        panel.appendChild(item);
        any = true;
    });
    if (!any) {
        const empty = document.createElement('div');
        empty.className = 'model-combo-empty';
        empty.textContent = '没有可选项目';
        panel.appendChild(empty);
    }
    document.body.appendChild(panel);
    // 默认贴在 select 下沿；下方空间不够就翻到上沿
    const h = panel.offsetHeight;
    if (rect.bottom + h > window.innerHeight - 8 && rect.top - h > 8) {
        panel.classList.add('cselect-panel--up');
        panel.style.top = (rect.top - h) + 'px';
    } else {
        panel.style.top = rect.bottom + 'px';
    }
    select.classList.add('cselect-open');
    cselectPanel = panel;
    cselectOwner = select;
}

function initSettingsDropdowns() {
    document.querySelectorAll('#settingsPanel select.modal-input, #settingsPanel select.log-select, #conversationPromptCard select.modal-input').forEach((select) => {
        if (select.dataset.cselect) return;
        select.dataset.cselect = '1';
        select.addEventListener('mousedown', (ev) => {
            // 阻止原生面板（Chromium 上 mousedown 的 preventDefault 即可拦住）
            ev.preventDefault();
            if (cselectOwner === select) closeCselect();
            else openCselect(select);
        });
        select.addEventListener('keydown', (ev) => {
            if (ev.key === 'Escape') closeCselect();
        });
    });
}

document.addEventListener('mousedown', (ev) => {
    if (!cselectPanel) return;
    const t = ev.target;
    if (t && t.closest && (t.closest('select') || cselectPanel.contains(t))) return;
    closeCselect();
}, true);
document.addEventListener('keydown', (ev) => { if (ev.key === 'Escape') closeCselect(); });
window.addEventListener('resize', closeCselect);
// 下拉面板自身滚动不是页面滚动：滚轮浏览长模型列表时不能因此收起；
// 只有面板外的页面滚动才需要让 fixed 定位的菜单跟着关闭。
window.addEventListener('scroll', (ev) => {
    const target = ev.target;
    if (cselectPanel && target && (target === cselectPanel || (target.nodeType && cselectPanel.contains(target)))) return;
    closeCselect();
}, true);

// 宽屏侧栏面板：启动时先按当前页面同步一次，之后由 watchSidePanel 的观察者跟着页面走。
if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', watchSidePanel);
else watchSidePanel();


