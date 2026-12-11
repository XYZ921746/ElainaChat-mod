// 手机 / 桌面同一份 DOM 响应式呈现的约定检查。两类历史 bug 都从这里来：
// ① 同一设置在两个页面各摆一套入口（能力页召回下拉、我的页「对话偏好」行）；② 导航语义分叉
// （两个返回、两层卡壳、退出目标不对）。桌面窄窗口用的就是这份手机布局，两套呈现必须缝合 ——
// 这里把缝合的约定变成断言：宽度判断单一入口、分层退出链完整、「我的」入口行指向真实存在的分区、
// 二级页容器不再自画卡面。
// 用法：node scripts/check-mobile.mjs            跑全部
//       node scripts/check-mobile.mjs 断点收口   只跑名字含该子串的用例

import { readFileSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { runChecks, ROOT } from './check-harness.mjs';
import { PROVIDERS_FILES } from './frontend-sources.mjs';
import { extractFunction, extractVariable, makeVmSandbox } from './check-source.mjs';

const WEB = path.join(ROOT, 'web');
const read = (p) => readFileSync(p, 'utf8');
const readJs = (name) => read(path.join(WEB, 'js', name));

/** 用例 1：断点收口 —— 宽度判断只允许走 ui.js 的 isMobile() 单一入口。 */
async function caseBreakpoint(c) {
    const ui = readJs('ui.js');
    c.ok(/const MOBILE_BREAKPOINT = 980;/.test(ui), 'ui.js 定义唯一断点 MOBILE_BREAKPOINT = 980');
    c.ok(/function isMobile\(\)/.test(ui), 'ui.js 定义 isMobile() 单一入口');

    // 所有 js 里不允许再出现裸写的 980 断点（CSS 媒体查询除外，那是同一断点的另一侧）。
    const offenders = [];
    for (const f of ['bindings.js', ...PROVIDERS_FILES, 'shell.js', 'mobile-shell.js', 'favorites.js',
        'redesign-extras.js', 'conversations.js', 'init.js', 'settings.js', 'core.js', 'ui.js']) {
        const src = readJs(f);
        if (/innerWidth\s*<=\s*980/.test(src)) offenders.push(f + '（innerWidth）');
        if (/'\(max-width: 980px\)'/.test(src)) offenders.push(f + '（matchMedia 字面量）');
    }
    c.ok(offenders.length === 0, '★ js 里没有裸写的 980 断点（全部走 isMobile / MOBILE_BREAKPOINT）',
        offenders.length ? `\n      · ${offenders.join('\n      · ')}` : '');

    // JS 与 CSS 的断点必须同侧：CSS 的手机媒体查询仍是 980px，改 JS 断点而不改 CSS 会被这里拦下。
    const css = read(path.join(WEB, 'css', 'settings.css'))
        + read(path.join(WEB, 'css', 'mobile-shell.css'))
        + read(path.join(WEB, 'css', 'base.css'))
        + read(path.join(WEB, 'css', 'pages-luxe.css'))
        + read(path.join(WEB, 'css', 'redesign.css'));
    c.ok(css.includes('(max-width: 980px)'), 'CSS 手机媒体查询与 JS 断点同为 980px');
}

/** 用例 2：设置层的分层退出链完整（顶栏 ← 逐层退，不跳层、不落裸分栏）。 */
async function caseLayeredExit(c) {
    const bindings = readJs('bindings.js');
    c.ok(/isMobile\(\) && modelTab[\s\S]{0,200}closeModelAddPage/.test(bindings),
        '顶栏 ← 第 1 层：添加模型页先退回模型页');
    c.ok(/isMobile\(\) && modelBody[\s\S]{0,200}backFromModelDetail/.test(bindings),
        '顶栏 ← 第 2 层：提供商详情先退回列表');
    c.ok(/settingsSubpage[\s\S]{0,400}closeSettingsSubpage[\s\S]{0,400}closeSettingsPanel/.test(bindings),
        '顶栏 ← 第 3 层：分区二级页收子页后关设置（直接落回来源页，不停裸分栏）');

    const shell = readJs('mobile-shell.js');
    c.ok(/clickExisting\('closeSettings'\)/.test(shell),
        '系统返回（含安卓返回键）复用顶栏 ← 的同一套分层退出');

    const css = read(path.join(WEB, 'css', 'settings.css'));
    c.ok(/#settingsSubpageHead \{ display: none !important; \}/.test(css)
        || /#settingsSubpageHead\s*\{[^}]*display: none !important;/.test(css),
        '★ 二级页返回行整行收起（顶栏承担标题与返回，同屏不出现第二个返回）');
    c.ok(/#settingsSubpage\.settings-card \{/.test(css)
        && /#settingsSubpage\.settings-card \{[^}]*background: transparent/.test(css),
        '★ 二级页容器外壳透明（搬进来的分区自己就是卡，不再卡里套卡）');
}

/** 用例 3：「我的」入口行指向的分区 / 分栏 / 锚点真实存在。 */
async function caseMineRows(c) {
    const shellSrc = readJs('mobile-shell.js');
    const indexHtml = read(path.join(WEB, 'index.html'));

    // 收集 index.html 里真实存在的 id 与设置分栏
    const ids = new Set([...indexHtml.matchAll(/\bid\s*=\s*["']([^"']+)["']/g)].map((m) => m[1]));
    const tabs = new Set([...indexHtml.matchAll(/data-settings-tab\s*=\s*["']([^"']+)["']/g)].map((m) => m[1]));

    // mobile-shell 里的每一行入口都要能落地：分栏存在、分区 id 存在、锚点 id 存在。
    const problems = [];
    for (const m of shellSrc.matchAll(/openSettingsSection\(\s*['"]([^'"]+)['"]\s*,\s*(?:\[)?\s*['"]([^'"]+)['"]/g)) {
        const [_, tab, sectionId] = m;
        if (!tabs.has(tab)) problems.push(`分栏不存在：${tab}`);
        if (!ids.has(sectionId)) problems.push(`分区不存在：${sectionId}`);
    }
    for (const m of shellSrc.matchAll(/openSettingsAt\(\s*['"]([^'"]+)['"]\s*(?:,\s*['"]([^'"]+)['"])?/g)) {
        const [_, tab, anchor] = m;
        if (!tabs.has(tab)) problems.push(`分栏不存在：${tab}`);
        if (anchor && !ids.has(anchor)) problems.push(`锚点不存在：${anchor}`);
    }
    c.ok(problems.length === 0, '★ 「我的」每一行入口的深链都能落地（不出现点进去是空页的死行）',
        problems.length ? `\n      · ${problems.join('\n      · ')}` : '');
}

/** 用例 4：宽屏对话面板的收展 —— 手动选择按视图记住，重绘与浮层关闭都不能覆盖。 */
async function caseSidebarPanel(c) {
    const src = readJs('shell.js');
    const buckets = new Map();
    const bucket = (key) => {
        if (!buckets.has(key)) buckets.set(key, new Set());
        return buckets.get(key);
    };
    const fakeList = (key) => ({
        contains: (name) => bucket(key).has(name),
        add: (name) => { bucket(key).add(name); },
        remove: (name) => { bucket(key).delete(name); },
        toggle: (name, force) => {
            const on = force === undefined ? !bucket(key).has(name) : Boolean(force);
            if (on) bucket(key).add(name); else bucket(key).delete(name);
            return on;
        },
    });
    const persisted = Object.create(null);
    const sb = makeVmSandbox({
        isMobile: () => false,
        state: { notesMode: false, diaryMode: false, memoryPageMode: false, achievementsMode: false },
        Store: {
            setItem: (key, value) => { persisted[key] = String(value); },
            _flush: () => {},
            bootChromeSnapshot: { set: () => {} },
        },
    });
    const railBtn = {
        classList: fakeList('railChatBtn'),
        title: '',
        ariaLabel: '',
        setAttribute(name, value) { if (name === 'aria-label') this.ariaLabel = value; },
    };
    sb.document = {
        documentElement: { classList: fakeList('html') },
        getElementById: (id) => (id === 'railChatBtn' ? railBtn : { classList: fakeList(id) }),
    };
    ['settingsOverlay', 'marketOverlay'].forEach((id) => bucket(id).add('hidden'));

    vm.runInContext([
        extractVariable(src, 'sidebarViewKey'),
        extractVariable(src, 'sidebarUserIntent'),
        extractVariable(src, 'topbarPullPos'),
        extractFunction(src, 'sidebarBaseView'),
        extractFunction(src, 'sidebarOverlayOpen'),
        extractFunction(src, 'setSidebarCollapsed'),
        extractFunction(src, 'syncRailChatToggleHint'),
        extractFunction(src, 'persistChromeState'),
        extractFunction(src, 'applySidebarForView'),
        extractFunction(src, 'toggleSidebarPanel'),
        extractFunction(src, 'syncSidePanelForView'),
    ].join('\n'), sb, { filename: 'shell.js#sidebar-panel' });

    // 竖栏「对话」按钮在宽屏就是选择栏的收展开关。
    const bindings = readJs('bindings.js');
    c.ok(/railChatBtn\.addEventListener\('click'[\s\S]{0,700}window\.innerWidth > 980[\s\S]{0,80}toggleSidebarPanel\(\)/.test(bindings),
        '★ 竖栏「对话」按钮在宽屏切换选择栏收展');
    const indexHtml = read(path.join(WEB, 'index.html'));
    c.ok(!/id="showSidebar"/.test(indexHtml), '★ 顶栏冗余的展开按钮已删除');
    const coreState = readJs('core-state.js');
    c.ok(!/showSidebar/.test(bindings) && !/showSidebar/.test(coreState) && !/showSidebar/.test(src),
        '不再引用已删除的按钮');
    c.ok(/id="railChatBtn"[\s\S]{0,1200}rail-chat-icon[\s\S]{0,400}rail-panel-close[\s\S]{0,400}rail-panel-open/.test(indexHtml),
        '★ 对话按钮内置聊天 / 收起 / 展开三套图标（悬停整体替换，不叠角标）');
    const layoutCss = read(path.join(WEB, 'css', 'layout-full.css'));
    c.ok(/railChatBtn:not\(\.is-rail-nav\):hover \.rail-chat-icon\s*\{\s*display:\s*none/.test(layoutCss)
        && /rd-sidebar-collapsed #railChatBtn:not\(\.is-rail-nav\) \.rail-chat-icon\s*\{\s*display:\s*none/.test(layoutCss),
        '★ 悬停 / 收起时聊天图标整体隐藏，换成收展图标');
    c.ok(!/#railChatBtn[^{]*::after/.test(layoutCss), '不再用右下角角标');
    c.ok(/id="sidebarHandle"/.test(indexHtml), '★ 侧栏右缘有整栏收展把手');
    c.ok(/#sidebarHandle \{[\s\S]{0,320}z-index:\s*40;/.test(layoutCss),
        '★ 把手与侧栏同层，不再压过整页浮层 / 插件窗口');
    c.ok(/rd-sidebar-hidden #sidebar\s*\{[\s\S]{0,120}width:\s*0/.test(layoutCss),
        '★ 整栏收起时侧栏宽度归零，主区自动铺满');
    const storeSrc = readJs('store.js');
    c.ok(/'elaina_rd_sidebar_hidden'/.test(storeSrc) && /'elaina_rd_sidebar_collapsed'/.test(storeSrc),
        '★ 侧栏显隐 / 收展状态进了 Store DATA_KEYS');
    c.ok(/Store\.setItem\('elaina_rd_sidebar_hidden'/.test(src)
        && /Store\.setItem\('elaina_rd_sidebar_collapsed'/.test(src),
        '★ 手动收展写入 data/；刷新按上次状态恢复');
    c.ok(/id="topbarPull"[\s\S]{0,300}icons\/elaina-curtain\.png/.test(indexHtml),
        '★ 顶栏挂件用的是生成的伊蕾娜拉绳图标');
    c.ok(/rd-topbar-hidden #mainContent > header\s*\{[\s\S]{0,220}height:\s*0/.test(layoutCss),
        '★ 卷起顶栏时高度归零，挂件留在顶边');
    c.ok(/'elaina_rd_topbar_hidden'/.test(storeSrc) && /Store\.setItem\('elaina_rd_topbar_hidden'/.test(src),
        '★ 顶栏卷起状态同样写入 data/');
    c.ok(/id="topbarPullCord"/.test(indexHtml) && /--topbar-pull-y/.test(layoutCss),
        '★ 挂件与顶栏之间有一条连接线');
    c.ok(/elaina_rd_topbar_pull/.test(storeSrc) && /Store\.setItem\('elaina_rd_topbar_pull'/.test(src),
        '★ 挂件拖动位置写入 data/');
    c.ok(/pointerdown/.test(src) && /setPointerCapture/.test(src) && /pointermove/.test(src),
        '★ 挂件支持指针拖动定位');
    c.ok(/elaina_chrome_boot/.test(indexHtml) && /topbarHidden/.test(indexHtml) && /pullX/.test(indexHtml),
        '★ 首帧快照包含顶栏卷起状态与挂件坐标');

    const collapsed = () => bucket('html').has('rd-sidebar-collapsed');
    const hidden = (id, on) => {
        if (on) bucket(id).add('hidden');
        else bucket(id).delete('hidden');
    };

    sb.syncSidePanelForView();
    c.ok(collapsed() === false, '首页默认展开');
    c.ok(railBtn.title === '收起对话列表', '展开状态提示「收起对话列表」');
    sb.toggleSidebarPanel();
    c.ok(collapsed() === true, '按「对话」收起选择栏');
    c.ok(railBtn.title === '展开对话列表', '收起状态提示「展开对话列表」');
    sb.syncSidePanelForView();
    c.ok(collapsed() === true, '★ 同一视图重绘保持收起');
    sb.toggleSidebarPanel();
    c.ok(collapsed() === false, '再按「对话」展开选择栏');

    hidden('initialState', true);
    sb.syncSidePanelForView();
    c.ok(collapsed() === false, '进入对话页默认展开');
    sb.toggleSidebarPanel();
    c.ok(collapsed() === true, '对话页按「对话」收起');
    sb.syncSidePanelForView();
    c.ok(collapsed() === true, '★ 同一视图重绘保持收起（对话页）');

    hidden('settingsOverlay', false);
    sb.syncSidePanelForView();
    c.ok(collapsed() === true, '浮层打开强制收起');
    hidden('settingsOverlay', true);
    sb.syncSidePanelForView();
    c.ok(collapsed() === true, '★ 浮层关闭恢复当前视图的手动收起');

    sb.state.notesMode = true;
    sb.syncSidePanelForView();
    c.ok(collapsed() === true, '整页默认收起');
    c.ok(railBtn.title === '返回对话' && railBtn.classList.contains('is-rail-nav'), '整页上提示「返回对话」');
    sb.state.notesMode = false;
    sb.syncSidePanelForView();
    c.ok(collapsed() === false, '★ 从整页回到对话页默认展开');
    c.ok(!railBtn.classList.contains('is-rail-nav') && railBtn.title === '收起对话列表', '回到对话页恢复收展提示');

    hidden('initialState', false);
    sb.syncSidePanelForView();
    c.ok(collapsed() === false, '首页默认展开');
    sb.toggleSidebarPanel();
    c.ok(persisted.elaina_rd_sidebar_collapsed === '1', '手动收起写入用户设置');
    hidden('initialState', true);
    sb.syncSidePanelForView();
    c.ok(collapsed() === false, '★ 切换视图清掉上一次手动选择（对话页仍默认展开）');

    // 整页 / 浮层强制收起只影响当前布局，不能写进用户自己的收展设置。
    sb.state.notesMode = true;
    sb.syncSidePanelForView();
    c.ok(collapsed() === true, '整页仍强制收起');
    persisted.elaina_rd_sidebar_collapsed = '';
    sb.persistChromeState();
    c.ok(persisted.elaina_rd_sidebar_collapsed === '0',
        '★ 整页强制收起不覆盖用户设置（回到对话刷新仍展开）');
}

/** 用例 5：顶栏标题跟随整页页面 / 浮层开关（成就入口多，不能只靠按钮补 sync）。 */
async function caseHeaderTitle(c) {
    const extras = readJs('redesign-extras.js');
    c.ok(/function watchHeaderOverlays\(\)[\s\S]{0,700}achievementsPage/.test(extras),
        '★ 设置 / 成就 / 市场切换会触发顶栏标题重算');
    c.ok(/new MutationObserver\(scheduleHeaderSync\)\.observe\(el, \{ attributes: true, attributeFilter: \['class'\] \}\)/.test(extras),
        '观察页面 / 浮层 class，而不是只靠按钮点击');
    c.ok(/if \(attached\) scheduleHeaderSync\(\)/.test(extras),
        '页面 / 浮层挂上观察后补一次同步');
}

/** 用例 6：顶栏模型胶囊 / 会话人设始终进会话设定，而不是全局模型设置。 */
async function caseConversationPill(c) {
    const roleplay = readJs('roleplay.js');
    const extras = readJs('redesign-extras.js');
    c.ok(/if \(!conv && typeof createConversation === 'function'\)[\s\S]{0,200}conv = createConversation\(\)/.test(roleplay),
        '★ 首页打开会话设定时先建新对话，而不是弹「请先进入对话」');
    c.ok(/modelPill\.addEventListener\('click'[\s\S]{0,400}openConversationPromptEditor\(\)[\s\S]{0,160}openSettingsTab\('tab-model'\)/.test(extras),
        '★ 模型胶囊始终进会话设定；只有函数缺失才回退全局设置');
    const indexHtml = read(path.join(WEB, 'index.html'));
    c.ok(/id="conversationPromptCard"[^>]*role="dialog"/.test(indexHtml)
        && !/id="conversationPromptPage"|id="conversationPromptOverlay"/.test(indexHtml),
        '★ 会话设定是右侧悬浮卡片，不再用整页/弹层');
    const openFn = roleplay.slice(
        roleplay.indexOf('function openConversationPromptEditor'),
        roleplay.indexOf('function closeConversationPromptEditor'));
    c.ok(/conversationPromptCard\.classList\.remove\('hidden'\)/.test(openFn)
        && !/conversationHistory\.classList\.add\('hidden'\)/.test(openFn)
        && !/inputBar\.classList\.add\('hidden'\)/.test(openFn),
        '★ 打开卡片不隐藏对话与输入栏');
    const baseCss = read(path.join(WEB, 'css', 'base.css'));
    c.ok(/#conversationPromptCard \{[\s\S]{0,220}position: fixed/.test(baseCss),
        '卡片固定在聊天右侧');
    c.ok(!/conversationPromptCloseBtn/.test(indexHtml), '卡片不再有独立关闭键');
    c.ok(/aria-controls="conversationPromptCard" aria-expanded="false"/.test(indexHtml),
        '★ 模型按钮带展开状态（aria-controls / aria-expanded）');
    c.ok(/classList\.toggle\('is-open', on\)/.test(roleplay)
        && /\.rd-model-pill\.is-open/.test(read(path.join(WEB, 'css', 'layout-full.css'))),
        '模型按钮高亮跟随卡片开合');
    c.ok(/#conversationPromptCard\.hidden\s*\{\s*display:\s*none\s*!important/.test(baseCss),
        '★ 关闭时卡片真正 display:none（ID 选择器不压过 .hidden）');
    c.ok(/is-closing/.test(baseCss) && /conversationPromptCloseTimer/.test(roleplay),
        '关闭带收起动画，动画结束才 hidden');
}

/** 用例 7：整页浮层必须让全局状态浮在它上面，且不能留下被盖住的会话卡片。 */
async function caseOverlayLayers(c) {
    const redesignCss = read(path.join(WEB, 'css', 'redesign.css'));
    const indexHtml = read(path.join(WEB, 'index.html'));
    const extras = readJs('redesign-extras.js');
    c.ok(/\.store-save-alert \{[\s\S]{0,600}z-index:\s*100018/.test(redesignCss),
        '★ 提示条压在整页浮层之上，且低于确认框');
    c.ok(/id="agentRunBar"[\s\S]{0,220}z-index:100018/.test(indexHtml),
        '★ AI 运行状态条压在整页浮层之上');
    c.ok(/settingsOpen \|\| marketOpen\)[\s\S]{0,160}hideConversationPromptCard\(\)/.test(extras),
        '整页浮层打开时收起会话设定卡片');
}

/** 用例 8：成就与语笺 / 日记 / 记忆同级，是主区普通页面而不是高 z-index 浮层。 */
async function caseAchievementsPage(c) {
    const indexHtml = read(path.join(WEB, 'index.html'));
    const ach = readJs('achievements.js');
    const router = readJs('router.js');
    const pageAt = indexHtml.indexOf('id="achievementsPage"');
    const inputAt = indexHtml.indexOf('id="inputBar"');
    c.ok(pageAt > 0 && pageAt < inputAt && /id="achievementsPage" class="hidden flex-1 flex flex-col min-h-0"/.test(indexHtml),
        '★ 成就是主区 flex 页面，和语笺 / 日记 / 记忆同级');
    c.ok(!/achievementsOverlay/.test(ach) && !/document\.createElement\(['"]div['"]\)/.test(ach),
        '★ 不再动态创建整页浮层');
    c.ok(/function enterAchievementsPage\(\)/.test(ach) && /state\.achievementsMode = true/.test(ach)
        && /function exitAchievementsPage\(\)/.test(ach) && /state\.achievementsMode = false/.test(ach),
        '打开 / 关闭走页面状态与显隐');
    c.ok(/st\.achievementsMode/.test(router) && /scheduleChat\('achievements'\)/.test(router),
        '★ 路由按页面进出，不再按浮层 leaveOverlay');
    const overlayCss = read(path.join(WEB, 'css', 'pages-luxe.css'))
        + read(path.join(WEB, 'css', 'redesign.css'))
        + read(path.join(WEB, 'css', 'layout-full.css'))
        + read(path.join(WEB, 'css', 'mobile-shell.css'));
    c.ok(!/#achievementsOverlay/.test(overlayCss), '成就专用浮层样式已清理');
    c.ok(/html\.rd #achievementsPage \.page-secondary-header/.test(overlayCss),
        '成就页头与其它整页共用排版');
}

/** 用例 9：顶栏金句收藏要有可点亮的星，会话卡片的挂绳要从模型按钮垂下来。 */
async function caseQuoteAndHang(c) {
    const data = readJs('data.js');
    const roleplay = readJs('roleplay.js');
    const redesign = read(path.join(WEB, 'css', 'redesign.css'));
    const baseCss = read(path.join(WEB, 'css', 'base.css'));
    c.ok(/faved \? 'text-warn is-active'/.test(data),
        '★ 金句收藏后加 is-active 类');
    c.ok(/setAttribute\('aria-pressed', faved \? 'true' : 'false'\)/.test(data),
        '金句收藏按钮同步 aria-pressed');
    c.ok(/#quoteFavBtn\.is-active\s*\{[^}]*color:\s*var\(--rd-warn\)/.test(redesign),
        '★ is-active 覆盖 rd 层的灰色 !important');
    c.ok(/#quoteFavBtn\.is-active svg\s*\{[^}]*fill:\s*currentColor/.test(redesign),
        '收藏后星星填色');
    c.ok(/conversationPromptRopeAnchor = \{ x: pr\.left \+ pr\.width \/ 2, y: pr\.bottom \}/.test(roleplay)
        && /svg\.setAttribute\('viewBox'/.test(roleplay)
        && /card\.classList\.add\('has-hang'\)/.test(roleplay),
        '★ 挂绳起点钉在模型按钮中心');
    c.ok(/function drawConversationPromptRope/.test(roleplay)
        && /conversationPromptHoleBase\.x \+ conversationPromptDrag\.x/.test(roleplay)
        && /path\.setAttribute\('d'/.test(roleplay),
        '★ 挂绳按孔心实时重画（不走布局读取）');
    c.ok(/conversationPromptMoveRaf/.test(roleplay)
        && /conversationPromptMovePoint/.test(roleplay)
        && /applyConversationPromptPointer/.test(roleplay),
        '★ 拖动事件按帧合并，避免高回报率鼠标抖动');
    c.ok(/conversationPromptSwayRaf\) return/.test(roleplay)
        && /addEventListener\('dragstart', function \(e\) \{ e\.preventDefault\(\); \}\)/.test(roleplay),
        '★ 同步不抢拖动 / 摆动位置，原生文字拖拽被拦');
    c.ok(/conversationPromptDrag\.bounds = conversationPromptCardBounds\(\)/.test(roleplay)
        && !/const rect = dragEl\.getBoundingClientRect\(\)/.test(roleplay),
        '★ 拖动边界按未变换位置算，点一下不会被夹回');
    c.ok(/const minX = 8 - rect\.left;[\s\S]{0,180}window\.innerHeight - 8 - rect\.bottom/.test(roleplay)
        && !/-220|maxY:\s*160|minY:\s*-40/.test(roleplay),
        '★ 只保留屏幕边缘，不再有 ±220 / 上下硬范围');
    c.ok(/head\.addEventListener\('pointerdown'/.test(roleplay)
        && /setConversationPromptDrag\(x, y, vx, vy\)/.test(roleplay)
        && /rotate\(' \+ rot/.test(roleplay)
        && /startConversationPromptSway/.test(roleplay)
        && /d\.vrot \+= -d\.rot \* 0\.09/.test(roleplay),
        '★ 松手位置固定，只绕孔晃一两下再回正');
    c.ok(!/d\.vx \+= -d\.x|d\.vy \+= -d\.y/.test(roleplay),
        '★ 只摆动不平移，拖到哪里就停在哪里');
    c.ok(/elaina_rd_prompt_card_pos/.test(roleplay)
        && /Store\.setItem\('elaina_rd_prompt_card_pos'/.test(roleplay)
        && /function applyConversationPromptCardPosition/.test(roleplay),
        '★ 卡片位置写进 data/ 并在打开时恢复');
    c.ok(/'elaina_rd_prompt_card_pos'/.test(readJs('store.js')),
        '位置键进了 Store DATA_KEYS');
    c.ok(/#conversationPromptCard \.conversation-prompt-drag[\s\S]{0,200}transform-origin:\s*50% 10px/.test(baseCss)
        && /#conversationPromptCard \.conversation-prompt-head[\s\S]{0,120}cursor:\s*grab/.test(baseCss),
        '拖动绕书签孔转动，页头有抓取光标');
    c.ok(/#conversationPromptCard\.has-hang \.conversation-prompt-hang/.test(baseCss)
        && /#conversationPromptCard\.has-hang \.conversation-prompt-hole/.test(baseCss),
        '★ 只有能量到按钮时才显示线与孔');
    c.ok(/@keyframes conversationPromptIn[\s\S]{0,220}clip-path:\s*inset\(0 0 100% 0 round 16px\)/.test(baseCss)
        && /@keyframes conversationPromptOut[\s\S]{0,220}clip-path:\s*inset\(0 0 100% 0 round 16px\)/.test(baseCss)
        && /#conversationPromptCard\.is-closing \.conversation-prompt-shell[\s\S]{0,120}conversationPromptOut/.test(baseCss),
        '★ 卡片展开 / 收起像书签抽出 / 收回');
}

/** 用例 10：会话头像不跟人设卡走；只有用户自己选了图才换。 */
async function caseConversationAvatarDefault(c) {
    const ui = readJs('ui.js');
    const css = read(path.join(WEB, 'css', 'redesign.css'));
    const indexHtml = read(path.join(WEB, 'index.html'));
    c.ok(/function conversationBotAvatarFallbackHtml\(\)[\s\S]{0,160}icons\/icon-512\.png/.test(ui)
        && !/conversationBoundCard/.test(ui),
        '★ 未自定义头像时始终使用默认图标');
    c.ok(/function conversationAvatarMarkup\(conv\)[\s\S]{0,320}icons\/icon-512\.png/.test(ui)
        && /has-bot-avatar/.test(ui),
        '列表 / 消息头像不跟人设卡，自定义头像仍生效');
    c.ok(!/\.message-item-ai\.is-bound-card::before/.test(css),
        '绑卡首字头像规则已移除');
    c.ok(/头像不选则使用默认头像/.test(indexHtml),
        '设置卡文案说明头像不跟人设');
}

/** 用例 11：网瘾鱼模式 —— 只读 B 站学习、结果进记忆、工具与后端路由齐全。 */
async function caseBiliLearning(c) {
    const indexHtml = read(path.join(WEB, 'index.html'));
    const bili = readJs('bili-learning.js');
    const memoryPage = readJs('memory-page.js');
    const memoryJs = readJs('memory.js');
    const agent = readJs('agent.js');
    const agentBili = readJs('agent-bili.js');
    const tags = readJs('agent-tags.js');
    const store = readJs('store.js');
    const serverGo = read(path.join(ROOT, 'server', 'internal', 'httpapi', 'bili.go'));
    const serverRoute = read(path.join(ROOT, 'server', 'internal', 'httpapi', 'server.go'));
    c.ok(/id="memoryViewBili"[\s\S]{0,120}🐟 网瘾鱼/.test(indexHtml)
        && /id="agentBrowserSection"[\s\S]{0,240}网瘾鱼模式/.test(indexHtml),
        '★ 记忆页有网瘾鱼页签，设置里是网瘾鱼模式');
    c.ok(/'elaina_bili_learnings'/.test(store)
        && /function saveBiliLearning/.test(bili)
        && /function formatBiliLearningsForPrompt/.test(bili),
        '★ 学习记录有独立 Store 键与读写函数');
    c.ok(/memoryView === 'bili'/.test(memoryPage)
        && /function renderBiliLearningView/.test(memoryPage)
        && /removeBiliLearning/.test(memoryPage),
        '记忆页渲染学习记录并支持删除');
    c.ok(/function formatRoleplayMemoryForPrompt[\s\S]{0,4000}formatBiliLearningsForPrompt\(3, userText\)/.test(memoryJs)
        && /formatMemoryForPrompt\(days = MEMORY_DAYS, userText = ''\)/.test(memoryJs)
        && /formatBiliLearningsForPrompt\(3, userText\)/.test(memoryJs),
        '★ 学习记录只在当前这句话命中时注入，不再固定塞进前置提示词');
    c.ok(/function searchBiliLearnings/.test(bili)
        && /wantsLearning/.test(bili),
        '学习记录按关键词 / 自然语言意图匹配');
    c.ok(!/请提炼 1-3 条/.test(serverGo),
        '工具结果只返回素材，不附带固定指令');
    c.ok(/function initBiliAutoLearning/.test(bili)
        && /function runBiliAutoLearning/.test(bili)
        && /function biliAutoSummarize/.test(bili)
        && /ElainaBiliAuto/.test(bili),
        '★ 网瘾鱼有自主学习的排期、提炼与保存链路');
    c.ok(/'elaina_bili_auto_enabled'/.test(store)
        && /'elaina_bili_auto_interval'/.test(store)
        && /'elaina_bili_auto_topics'/.test(store)
        && /'elaina_bili_auto_last'/.test(store),
        '自动学习的开关 / 间隔 / 方向 / 上次时间进了 Store');
    c.ok(/id="settingBiliAutoEnabled"/.test(indexHtml)
        && /id="settingBiliAutoTopics"/.test(indexHtml)
        && /id="biliAutoNowBtn"/.test(indexHtml),
        '设置页有自动学习开关、方向和立即学习入口');
    c.ok(/"items": materials/.test(serverGo),
        '后端返回结构化学习素材给自动提炼');
    c.ok(/BILI_AUTO_DEFAULT_TOPICS = \[\]/.test(bili)
        && /source: topic \? 'search' : 'home'/.test(bili),
        '★ 学习方向留空时自动读首页推荐');
    c.ok(/func biliRecommendBVIDs/.test(serverGo)
        && /source == "home"/.test(serverGo),
        '后端支持 B 站首页推荐流');
    c.ok(/留空直接读首页推荐/.test(indexHtml),
        '设置说明留空 = 首页推荐');
    c.ok(/name: 'bili_learn'/.test(agent)
        && /name: 'learn_save'/.test(agent)
        && /setExec\('bili_learn'/.test(agent)
        && /setExec\('learn_save'/.test(agent),
        '★ Agent 工具有只读学习和写记忆两个入口');
    c.ok(/\/api\/agent\/bili/.test(agentBili)
        && /handleAgentBili/.test(serverGo)
        && /pathname == "\/api\/agent\/bili"/.test(serverRoute),
        '★ 前后端 B 站学习接口与路由齐全');
    c.ok(/agentBiliLearn/.test(tags) && /agentLearnSave/.test(tags),
        '标签通道也能触发学习与写记忆');
    c.ok(/不会发评论、点赞、投币、收藏或私信/.test(indexHtml)
        && /只读/.test(serverGo),
        '★ 设置与后端都声明只读，不碰账号写操作');
}

/** 用例：窄屏把聊天页插件按钮收进「更多」的插件分组，桌面端还原到原挂载点。 */
async function caseMobilePluginMenu(c) {
    const src = readJs('mobile-shell.js');
    const css = read(path.join(WEB, 'css', 'mobile-shell.css'));
    const indexHtml = read(path.join(WEB, 'index.html'));
    c.ok(/\.id = 'mobileModSection'/.test(src) && /\.id = 'mobileModSlots'/.test(src),
        '★ 「更多」菜单里有插件分组');
    c.ok(src.includes("['headerModSlot', 'composerModSlot']")
        && /host\.appendChild\(el\)/.test(src)
        && /home\.parent\.insertBefore\(el, next\)/.test(src),
        '★ 窄屏把顶栏 / 输入栏插件插槽整体搬进菜单，宽屏还原');
    c.ok(/function syncModSection/.test(src) && /new MutationObserver\(function \(\) \{ syncModSection\(\); \}\)/.test(src),
        '插件按钮增减时同步分组显隐与「更多」上的数量');
    c.ok(/function syncModSlots/.test(src)
        && /window\.addEventListener\('resize'[\s\S]{0,500}syncModSlots\(\)/.test(src),
        '窗口跨断点时重新搬运 / 还原插槽');
    c.ok(/id="headerModSlot"/.test(indexHtml) && /id="composerModSlot"/.test(indexHtml),
        '插槽原挂载点仍保留（桌面端还原目标）');
    c.ok(/#mobileShellSheet #mobileModSlots #headerModSlot/.test(css)
        && /#mobileShellSheet #mobileModSlots #composerModSlot/.test(css)
        && /display:\s*flex !important/.test(css),
        '★ 两个插槽在菜单里纵向排列');
    c.ok(/#mobileShellSheet #mobileModSlots \.header-memory-btn > span[\s\S]{0,120}display:\s*inline !important/.test(css),
        '★ 插件按钮的 label 在菜单里重新显示');
    c.ok(/#mobileShellSheet \.mss-mod-section\.hidden \{ display:\s*none; \}/.test(css),
        '没有插件按钮时整个分组隐藏');
}

runChecks({
    title: '手机适配约定（断点收口 / 分层退出 / 入口落地 / 二级页单壳）',
    usage: 'node scripts/check-mobile.mjs [用例名子串]',
    cases: [
        { name: '断点收口', fn: caseBreakpoint },
        { name: '分层退出', fn: caseLayeredExit },
        { name: '入口落地', fn: caseMineRows },
        { name: '侧栏面板收展', fn: caseSidebarPanel },
        { name: '顶栏标题', fn: caseHeaderTitle },
        { name: '会话设定入口', fn: caseConversationPill },
        { name: '整页浮层层级', fn: caseOverlayLayers },
        { name: '成就页面化', fn: caseAchievementsPage },
        { name: '金句与挂绳', fn: caseQuoteAndHang },
        { name: '会话头像默认', fn: caseConversationAvatarDefault },
        { name: '插件按钮菜单', fn: caseMobilePluginMenu },
        { name: '网瘾鱼', fn: caseBiliLearning },
    ],
});
