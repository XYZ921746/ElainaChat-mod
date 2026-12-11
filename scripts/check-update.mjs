// 版本检测回归检查：设置 → 关于「检查更新」。
// 前端接线与说明渲染在这里断言；服务端检测逻辑（版本比较 / 资产归类 / DNS 兜底）
// 的回归由 Go 侧 internal/updatecheck 的测试覆盖。
// 用法：node scripts/check-update.mjs           跑全部
//       node scripts/check-update.mjs 接线      只跑名字含该子串的用例

import { readFileSync, existsSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { runChecks, ROOT } from './check-harness.mjs';

const WEB = path.join(ROOT, 'web');
const read = (p) => readFileSync(p, 'utf8');

/** 用例 5：接线（路由 / 运行形态 / 版本号同步 / 平台命名）。 */
async function caseWiring(c) {
    const indexHtml = read(path.join(WEB, 'index.html'));
    const serverGo = read(path.join(ROOT, 'server', 'internal', 'httpapi', 'server.go'))
        + read(path.join(ROOT, 'server', 'internal', 'httpapi', 'update.go'))
        + read(path.join(ROOT, 'server', 'internal', 'config', 'config.go'));
    const frontJs = read(path.join(WEB, 'js', 'update-check.js'));
    const pkg = JSON.parse(read(path.join(ROOT, 'package.json')));

    c.ok(serverGo.includes('/api/app/update'), '服务端有 /api/app/update 路由');
    c.ok(serverGo.includes('ELAINA_EDITION'), '运行形态来自 ELAINA_EDITION，只认白名单');
    c.ok(serverGo.includes('Version') && serverGo.includes('Edition'),
        'update / server-info 应答带当前版本与运行形态');
    c.ok(frontJs.includes('XYZ921746/ElainaChat-mod'), '前端仓库名与服务端默认仓库一致');
    c.ok(!/Capacitor|isNativePlatform/.test(frontJs), '前端不自己摸 Capacitor（平台判定留在 core.js，AGENTS.md D5）');
    c.ok(frontJs.includes('ElainaRuntime') && frontJs.includes('detectLocalRelay'), '走 core.js / core-relay 暴露的适配层');
    c.ok(frontJs.includes('viaBypass'), '前端展示「已绕过 hosts / DNS」的说明');
    const updatecheck = read(path.join(ROOT, 'server', 'internal', 'updatecheck', 'updatecheck.go'));
    c.ok(updatecheck.includes('PublicDNS'), '服务端具备公共 DNS 直连兜底');
    c.ok(updatecheck.includes('FindHostsHijack'), '服务端能指出 hosts 劫持的文件与行号');
    c.ok(updatecheck.includes('ELAINA_UPDATE_MOCK_VERSION'), '服务端支持本地虚拟更新源（预览弹窗用）');
    c.ok(updatecheck.includes('DefaultReleasePage'), '服务端更新结果统一使用项目发布页');
    c.ok(indexHtml.includes('https://xyz921746.github.io/web/'), '发布页指向项目站点');
    c.ok(frontJs.includes("'https://xyz921746.github.io/web/'"), '前端兜底发布页指向项目站点');
    c.ok(indexHtml.includes('id="autoUpdateCheck"'), '关于页有「自动检查更新」开关');
    c.ok(indexHtml.includes('data-update-source="official"') && indexHtml.includes('data-update-source="custom"'),
        '关于页可切换官方 / 自定义更新源');
    c.ok(indexHtml.includes('id="customUpdateSourceUrl"'), '自定义更新源地址输入框存在');
    c.ok(frontJs.includes('AUTO_CHECK_KEY') && frontJs.includes('scheduleAutoCheck'),
        '启动时按开关自动检查，发现新版弹窗');
    c.ok(frontJs.includes('SOURCE_KEY') && frontJs.includes('syncSourceControls'),
        '自定义源进入 Store 并在切源时同步控件');
    c.ok(/function whenStoreBooted\(fn\)[\s\S]{0,260}Store\.bootstrap\(\)/.test(frontJs)
        && !/Store\.isBooted\(\)/.test(frontJs),
        '更新检查等 Store.bootstrap() 完成后再读设置（APK 异步读盘不按空缓存执行）');
    c.ok(updatecheck.includes('FetchCustomSource'), '服务端能读取自定义更新源 JSON');
    c.ok(serverGo.includes('Query().Get("source")'), '更新接口接收自定义源地址');
    const storeJsRead = read(path.join(WEB, 'js', 'store.js'));
    c.ok(storeJsRead.includes("'elaina_auto_update_check'")
        && storeJsRead.includes("'elaina_update_source'")
        && storeJsRead.includes("'elaina_update_source_url'"),
        '自动检查与更新源设置已进 Store 白名单（多设备同步 / 刷新不丢）');

    c.ok(frontJs.includes("textContent = version ? 'v' + version : '版本未知'"),
        '版本词条只显示版本号（不再拼运行形态）');

    const aboutIdx = indexHtml.indexOf('id="tab-about"');
    const checkBtnIdx = indexHtml.indexOf('id="appUpdateCheckBtn"');
    const projectIdx = indexHtml.indexOf('class="about-project"');
    c.ok(aboutIdx >= 0 && checkBtnIdx > aboutIdx && checkBtnIdx < projectIdx,
        '「检查更新」按钮在关于页顶部（版本号旁边）');
    c.ok(indexHtml.includes('id="appUpdateBanner"'), '应用顶部有「已是最新版本」横幅浮窗');
    c.ok(!indexHtml.includes('id="aboutUpdateNotice"') && !indexHtml.includes('about-update-notice'),
        '关于页不再保留内联小字提示');
    c.ok(!indexHtml.includes('只检测、不自动替换'), '关于页已删除「只检测、不自动替换」说明');
    // 横幅必须是 body 级（不能留在 #settingsOverlay 里）：设成 fixed 后仍会被主面板的 transform 关进包含块。
    const bannerIdx = indexHtml.indexOf('id="appUpdateBanner"');
    const settingsPanelEnd = indexHtml.indexOf('id="conversationPromptCard"');
    c.ok(bannerIdx > 0 && bannerIdx < settingsPanelEnd && bannerIdx > indexHtml.indexOf('id="serverAnnounceOverlay"'),
        '「已是最新版本」横幅在设置页之外（body 级浮窗）');
    c.ok(!indexHtml.includes('id="appUpdateResult"') && !indexHtml.includes('id="appUpdateNotes"'),
        '不再在关于页内渲染最新版本详情');
    c.ok(frontJs.includes('promptUpdate') && frontJs.includes('appUpdateBanner'),
        '有新版本走弹窗，已是最新走应用顶部横幅');
    const settingsCss = read(path.join(WEB, 'css', 'settings.css'));
    const bannerRule = settingsCss.match(/\.app-update-banner\s*\{([\s\S]*?)\}/);
    c.ok(Boolean(bannerRule) && /position:\s*fixed/.test(bannerRule[1]) && /top:/.test(bannerRule[1]),
        '横幅是固定在应用顶部的浮窗（position: fixed + top）');
    c.ok(frontJs.includes('}, 1800);'), '结果提示 1.8s 自动退场（不长期占住顶部）');
    c.ok(indexHtml.includes('/js/update-check.js'), '前端模块已加载');
    c.ok(indexHtml.indexOf('/js/core.js') < indexHtml.indexOf('/js/update-check.js'),
        'update-check.js 排在 core.js 之后（它运行时要读 ElainaRuntime 与中转判定）');

    const footer = /id="appVersionFooter"[^>]*data-version="([^"]+)"/.exec(indexHtml);
    c.ok(Boolean(footer), '侧栏页脚带 data-version（APK 上没有 package.json，靠它读版本）');
    c.ok(footer && footer[1] === pkg.version, '页脚 data-version 与 package.json 的 version 一致');
    c.ok(footer && indexHtml.includes('v' + pkg.version + ' · 魔女之旅'), '页脚显示文本与 data-version 一致');

    // 版本必须能编进二进制：容器 / 单文件分发里没有 package.json，只靠读文件就报不出自己的版本。
    // 报成 0.0.0 时版本比较会判「比任何发布都旧」，于是每次检查都提示有更新。
    const configGo = read(path.join(ROOT, 'server', 'internal', 'config', 'config.go'));
    c.ok(/var BuildVersion = ""/.test(configGo),
        '★★ 服务端版本可由 ldflags 注入（容器里没有 package.json 也能报出版本）');
    c.ok(/strings\.TrimSpace\(BuildVersion\)/.test(configGo) && /return "dev"/.test(configGo),
        '★★ 取不到版本时回 dev 而不是 0.0.0（0.0.0 会让每次检查都提示有更新）');

    // 各构建入口都要注入，否则对应的分发物仍然报占位版本。
    const dockerCtx = read(path.join(ROOT, 'dist', 'Docker', 'build-context.mjs'));
    c.ok(/config\.BuildVersion=' \+ version/.test(dockerCtx),
        '★★ Docker 构建注入 BuildVersion');
    const androidSync = path.join(ROOT, 'dist', 'Android', 'scripts', 'sync-web.mjs');
    if (existsSync(androidSync)) {
        c.ok(/config\.BuildVersion=' \+ serverVersion/.test(read(androidSync)),
            '★★ 安卓交叉编译注入 BuildVersion');
    } else {
        c.ok(true, '跳过：安卓 sync-web.mjs 不在本机（dist/ 为本地目录）');
    }

    // 前端不得用服务端的占位值覆盖页脚的正确版本：只接受形如版本号的字符串。
    const updateCode = read(path.join(WEB, 'js', 'update-check.js'));
    c.ok(/VERSION_SHAPE/.test(updateCode) && /function usableVersion/.test(updateCode),
        '★★ 前端只采用形状合法的服务端版本（占位值不覆盖页脚）');
    c.ok(/const remoteVersion = usableVersion\(info && info\.version\)/.test(updateCode),
        '★★ 服务端版本经 usableVersion 过滤后才写入 currentVersion');

    // 桌面壳的形态标记：dist/ 是本地打包目录，不在本机的机器上按环境性跳过。
    const shells = [
        [path.join(ROOT, 'dist', 'Windows', 'shell', 'ShellHost.cs'), '电脑版（WebView2）'],
    ];
    for (const [file, label] of shells) {
        if (existsSync(file)) c.ok(read(file).includes('ELAINA_EDITION'), label + ' 壳标记运行形态');
        else c.ok(true, '跳过：' + label + ' 壳源码不在本机（dist/ 为本地目录）');
    }
}

/**
 * 用例 6：更新弹窗正文的纯文本化。Release 正文是 GitHub Markdown，
 * 弹窗只支持行内渲染；块级标记（## / - / 链接）必须先压平成可读文本，不能原样露出。
 */
async function casePromptText(c) {
    const updateCode = read(path.join(WEB, 'js', 'update-check.js'));
    function makeEl() {
        return {
            innerHTML: '', textContent: '', href: '', className: '', target: '', rel: '',
            firstChild: null, style: {}, classList: { add() {}, remove() {} },
            appendChild() {}, setAttribute() {},
        };
    }
    const els = {};
    const sandbox = {
        console,
        clearTimeout,
        setTimeout,
        document: {
            readyState: 'loading',
            getElementById: (id) => (els[id] || (els[id] = makeEl())),
            querySelector: () => null,
            addEventListener() {},
            createElement: () => makeEl(),
        },
    };
    sandbox.window = sandbox;
    sandbox.window.setTimeout = setTimeout;
    sandbox.window.clearTimeout = clearTimeout;
    sandbox.window.addEventListener = () => {};
    vm.runInNewContext(updateCode, sandbox, { filename: 'web/js/update-check.js' });

    const cleaned = sandbox.window.ElainaUpdate.__test__.plainNotes(
        '## 更新内容\n\n- 修复 **设置页**\n- 新增 [说明](https://example.com)');
    c.ok(!/#/.test(cleaned), '弹窗正文不再露出 ## 标题标记', cleaned);
    c.ok(cleaned.includes('更新内容') && cleaned.includes('• 修复 设置页'),
        '标题与列表被压平成可读文本', cleaned);
    c.ok(cleaned.includes('说明') && !/https?:\/\//.test(cleaned),
        '链接保留文字、去掉裸 URL', cleaned);
}

/**
 * 用例 7：重复手动检查必须每次都有结果。
 * 自动检查按 tag 去重（一次启动只提示一次），但手动点「检查更新」不能被同一份去重状态吞掉 ——
 * 用户连点两次却什么都不弹，看起来就是按钮坏了。
 */
async function caseRepeatPrompt(c) {
    const updateCode = read(path.join(WEB, 'js', 'update-check.js'));
    function makeEl() {
        return {
            innerHTML: '', textContent: '', href: '', className: '', target: '', rel: '',
            firstChild: null, style: {}, classList: { add() {}, remove() {} },
            appendChild() {}, setAttribute() {},
        };
    }
    const els = {};
    const modals = [];
    const sandbox = {
        console,
        clearTimeout,
        setTimeout,
        document: {
            readyState: 'loading',
            getElementById: (id) => (els[id] || (els[id] = makeEl())),
            querySelector: () => null,
            addEventListener() {},
            createElement: () => makeEl(),
        },
    };
    sandbox.showCustomModal = (opts) => { modals.push(opts); return Promise.resolve(false); };
    sandbox.window = sandbox;
    sandbox.window.setTimeout = setTimeout;
    sandbox.window.clearTimeout = clearTimeout;
    sandbox.window.addEventListener = () => {};
    vm.runInNewContext(updateCode, sandbox, { filename: 'web/js/update-check.js' });

    const promptUpdate = sandbox.window.ElainaUpdate.__test__.promptUpdate;
    const summary = { hasUpdate: true, latestTag: 'v9.9.9', currentVersion: '2.2.2', notes: '- 预览', pageUrl: '' };

    promptUpdate(summary);
    promptUpdate(summary);
    c.ok(modals.length === 1, '自动检查同一版本一次启动只弹一次', 'modals=' + modals.length);

    promptUpdate(summary, { force: true });
    promptUpdate(summary, { force: true });
    c.ok(modals.length === 3, '手动检查每次都弹窗（不被去重吞掉）', 'modals=' + modals.length);
}

/**
 * 用例 8：启动检查一次进程只做一次。
 * 刷新页面（F5 / 重新进入 /settings）不能算「新启动」—— 用户会以为每次刷新都在催更新。
 * 判据落在 sessionStorage：刷新保留、冷启动清空，正好对应「这一次应用进程」。
 */
async function caseAutoOncePerLaunch(c) {
    const updateCode = read(path.join(WEB, 'js', 'update-check.js'));
    const storeCode = read(path.join(WEB, 'js', 'store.js'));

    c.ok(updateCode.includes('AUTO_CHECK_ONCE_KEY'), '启动检查有「本次进程已检查」标记');
    c.ok(/Store\.session\.get/.test(updateCode) && /Store\.session\.set/.test(updateCode),
        '标记经 Store.session 读写（业务代码不直接碰 sessionStorage）');
    c.ok(!/sessionStorage/.test(updateCode.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:])\/\/[^\n]*/g, '$1')),
        'update-check.js 不直接访问 sessionStorage');
    c.ok(/function sessionGet[\s\S]*?sessionStorage\.getItem/.test(storeCode)
        && /function sessionSet[\s\S]*?sessionStorage\.setItem/.test(storeCode),
        '存储层用 sessionStorage 实现本次进程标记（刷新保留、冷启动清空）');
    c.ok(!/DATA_KEYS[\s\S]{0,4000}elaina_update_auto_checked/.test(storeCode),
        '启动检查标记不进 DATA_KEYS（它是本机本次运行状态，不该同步给别的设备）');

    // 行为：同一进程内第二次调用 scheduleAutoCheck 不再发起请求。
    function makeEl() {
        return {
            innerHTML: '', textContent: '', href: '', className: '', target: '', rel: '',
            firstChild: null, style: {}, classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
            appendChild() {}, setAttribute() {}, getAttribute() { return ''; }, addEventListener() {},
        };
    }
    const els = {};
    const session = new Map();
    const requests = [];
    const sandbox = {
        console,
        clearTimeout,
        setTimeout,
        document: {
            readyState: 'complete',
            getElementById: (id) => (els[id] || (els[id] = makeEl())),
            querySelector: () => null,
            querySelectorAll: () => [],
            addEventListener() {},
            createElement: () => makeEl(),
        },
        Store: {
            getItem: (k) => (k === 'elaina_auto_update_check' ? '1' : null),
            setItem() {},
            isBooted: () => true,
            session: {
                get: (k) => (session.has(k) ? session.get(k) : null),
                set: (k, v) => { session.set(k, String(v)); },
            },
        },
        detectLocalRelay: async () => true,
        fetch: async (url) => {
            requests.push(String(url));
            if (String(url).includes('/api/server-info')) {
                return { json: async () => ({ version: '2.2.2', edition: 'web' }) };
            }
            return { json: async () => ({ ok: true, current: '2.2.2', edition: 'web', summary: { hasUpdate: false, latestTag: 'v2.2.2', comparable: true, currentVersion: '2.2.2' } }) };
        },
    };
    sandbox.window = sandbox;
    sandbox.window.setTimeout = (fn, ms) => setTimeout(fn, Math.min(ms, 5));
    sandbox.window.clearTimeout = clearTimeout;
    sandbox.window.addEventListener = () => {};
    vm.runInNewContext(updateCode, sandbox, { filename: 'web/js/update-check.js' });

    await new Promise((r) => setTimeout(r, 200));
    const updateRequests = () => requests.filter((u) => u.includes('/api/app/update'));
    const first = updateRequests().length;
    c.ok(first === 1, '首次启动自动检查发起一次请求', 'requests=' + first);
    c.ok(session.get('elaina_update_auto_checked') === '1', '首次启动后写本次进程标记');

    // 同一 sessionStorage 再次引导（等价于刷新页面）：不应再请求
    const sandbox2 = {
        ...sandbox,
        document: {
            readyState: 'complete',
            getElementById: (id) => (els[id] || (els[id] = makeEl())),
            querySelector: () => null,
            querySelectorAll: () => [],
            addEventListener() {},
            createElement: () => makeEl(),
        },
    };
    sandbox2.window = sandbox2;
    sandbox2.window.setTimeout = (fn, ms) => setTimeout(fn, Math.min(ms, 5));
    sandbox2.window.clearTimeout = clearTimeout;
    sandbox2.window.addEventListener = () => {};
    vm.runInNewContext(updateCode, sandbox2, { filename: 'web/js/update-check.js' });
    await new Promise((r) => setTimeout(r, 200));
    c.ok(updateRequests().length === 1, '刷新页面（同一进程）不再自动检查', 'requests=' + updateRequests().length);

    // 冷启动：sessionStorage 清空 → 再检查一次
    session.clear();
    const sandbox3 = {
        ...sandbox,
        document: {
            readyState: 'complete',
            getElementById: (id) => (els[id] || (els[id] = makeEl())),
            querySelector: () => null,
            querySelectorAll: () => [],
            addEventListener() {},
            createElement: () => makeEl(),
        },
    };
    sandbox3.window = sandbox3;
    sandbox3.window.setTimeout = (fn, ms) => setTimeout(fn, Math.min(ms, 5));
    sandbox3.window.clearTimeout = clearTimeout;
    sandbox3.window.addEventListener = () => {};
    vm.runInNewContext(updateCode, sandbox3, { filename: 'web/js/update-check.js' });
    await new Promise((r) => setTimeout(r, 200));
    c.ok(updateRequests().length === 2, '冷启动（进程标记已清空）会再检查一次', 'requests=' + updateRequests().length);
}

/** 用例：关于页 Contributors 横向卡片（作者第一、水星刚正第二，头像本地化）。 */
async function caseContributors(c) {
    const indexHtml = read(path.join(WEB, 'index.html'));
    const css = read(path.join(WEB, 'css', 'settings.css'));
    c.ok(indexHtml.includes('class="about-contributors"') && indexHtml.includes('>Contributors<'),
        '★ 关于页有 Contributors 分组');
    const first = indexHtml.indexOf('/icons/contributor-xyz921746.jpg');
    const second = indexHtml.indexOf('/icons/contributor-shuixinggangzheng.png');
    const third = indexHtml.indexOf('/icons/contributor-kaimeranferan.png');
    c.ok(first > 0 && second > first && third > second,
        '★ 顺序：作者 → 水星刚正 → 前置项目作者');
    c.ok(indexHtml.includes('href="https://github.com/XYZ921746"')
        && indexHtml.includes('href="https://github.com/shuixinggangzheng"')
        && indexHtml.includes('href="https://github.com/KaimeranFeran"'),
        '三张卡片分别链到对应 GitHub 主页');
    c.ok(indexHtml.includes('>不会取名</span>') && indexHtml.includes('>水星刚正</span>')
        && indexHtml.includes('>Luca_Rocky</span>'),
        '★ 卡片显示 GitHub 用户名（显示名），不是登录名');
    c.ok((indexHtml.match(/class="about-contributor-card"/g) || []).length === 3,
        'Contributors 正好三张卡片');
    c.ok(existsSync(path.join(WEB, 'icons', 'contributor-xyz921746.jpg'))
        && existsSync(path.join(WEB, 'icons', 'contributor-shuixinggangzheng.png'))
        && existsSync(path.join(WEB, 'icons', 'contributor-kaimeranferan.png')),
        '贡献者头像已放进本地 icons（离线不裂图）');
    c.ok(/\.about-contributor-strip\s*\{[\s\S]{0,260}overflow-x:\s*auto/.test(css),
        '★ 卡片条可横向滑动');
    c.ok(/\.about-contributor-card\s*\{[\s\S]{0,260}width:\s*96px[\s\S]{0,120}height:\s*96px/.test(css),
        '卡片是 96×96 小方块');
    c.ok(/\.about-contributor-name\s*\{[\s\S]{0,180}text-overflow:\s*ellipsis/.test(css),
        '名字过长时省略，不撑破方块');
}

runChecks({
    title: '版本与更新（GitHub Releases 检测）',
    usage: 'node scripts/check-update.mjs [用例名子串]',
    cases: [
        { name: '接线', fn: caseWiring },
        { name: 'Contributors', fn: caseContributors },
        { name: '弹窗正文', fn: casePromptText },
        { name: '重复检查', fn: caseRepeatPrompt },
        { name: '启动只查一次', fn: caseAutoOncePerLaunch },
    ],
});
