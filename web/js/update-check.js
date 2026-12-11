// 版本与更新（设置 → 关于）：从 GitHub 最新 Release 判断有没有新版本，并按运行形态给出对应安装包（手机版 APK / 桌面版 exe / 电脑版源码运行）；宿主自带的运维功能，不放插件里，只检测、不自动更新 —— 三端安装方式不同，静默替换的失败方式（锁文件、装到一半）比"手动点一下"危险得多。
// 版本比较、资产分组与「该下哪个包」都在服务端（updatecheck.BuildSummary）：两端都走 GET /api/app/update，
// 页面只从 summary 取版本结论；平台判定留在 core.js 的适配段（AGENTS.md D5）：APK 形态只读 window.ElainaRuntime.isNativeShell，桌面形态由服务端 ELAINA_EDITION 经 server-info 告知。
(function () {
    'use strict';

    const REPO = 'XYZ921746/ElainaChat-mod';
    const RELEASE_PAGE = 'https://xyz921746.github.io/web/';
    const AUTO_CHECK_KEY = 'elaina_auto_update_check';
    const SOURCE_KEY = 'elaina_update_source';
    const SOURCE_URL_KEY = 'elaina_update_source_url';
    // 本次进程是否已经做过启动检查：放 sessionStorage（经 Store.session），刷新页面保留、冷启动才清空。
    // 放 data/ 会让「刷新」看起来像新启动，用户每次 F5 都被弹一次更新窗。
    const AUTO_CHECK_ONCE_KEY = 'elaina_update_auto_checked';

    // 纯函数（无 DOM / 无网络，检查脚本直接断言）

    /** 前端的网络失败也给一句人话（服务端那条路已经把原因翻成中文）。 */
    function describeFetchFailure(err) {
        const text = String((err && err.message) || err || '');
        if (err && (err.name === 'AbortError' || err.name === 'TimeoutError')) {
            return '连接 GitHub 超时（网络不稳定或需要代理）';
        }
        if (/Failed to fetch|NetworkError|network error/i.test(text)) {
            return '网络请求失败（检查网络或代理是否可以访问 GitHub）';
        }
        return text || '未知错误';
    }

    // 运行时状态

    let currentVersion = '';
    let edition = 'web';
    let initialized = false;
    let busy = false;
    let noticeTimer = 0;

    function el(id) { return document.getElementById(id); }

    // 本地版本读侧栏页脚的 data-version，而不是读 package.json：APK 里没有 package.json，页脚是随包同步的唯一版本标记（检查脚本盯着它与 package.json 同步）。
    function readLocalVersion() {
        const node = el('appVersionFooter');
        return node ? String(node.getAttribute('data-version') || '').trim() : '';
    }

    // 服务端报的版本能不能用。它读的是二进制所在目录里的 package.json —— 容器 / 单文件分发里
    // 那个文件不存在，服务端只能回一个占位值。用占位值覆盖页脚会让「版本」变成一个比任何发布都旧
    // 的号，于是每次检查都提示有更新。只接受真正的版本号，其余一律沿用页脚的本地值。
    const VERSION_SHAPE = /^\d+(?:\.\d+)*(?:-[0-9A-Za-z.-]+)?$/;

    function usableVersion(raw) {
        const text = String(raw || '').trim().replace(/^v/i, '');
        return VERSION_SHAPE.test(text) ? text : '';
    }

    function renderVersionLine() {
        const node = el('appUpdateVersionLine');
        if (!node) return;
        const version = (usableVersion(currentVersion) || usableVersion(readLocalVersion())).replace(/^v/i, '');
        node.textContent = version ? 'v' + version : '版本未知';
    }

    function hideUpdateNotice() {
        const node = el('appUpdateBanner');
        if (node) node.classList.remove('is-visible');
    }

    function showUpdateNotice(text, tone) {
        const node = el('appUpdateBanner');
        if (!node) return;
        // 横幅是应用级提示：用户可能停在任意一屏，结果必须出现在他们看得见的地方，而不是关于页里的一行小字。
        node.className = 'app-update-banner is-visible'
            + (tone === 'ok' ? ' is-ok' : tone === 'error' ? ' is-error' : tone === 'warn' ? ' is-warn' : '');
        node.textContent = text || '';
        clearTimeout(noticeTimer);
        // 结果类提示只做「一眼确认」：长时间占住顶部反而妨碍操作，2 秒内自动退场。
        noticeTimer = window.setTimeout(function () {
            node.classList.remove('is-visible');
        }, 1800);
    }

    // 让本机服务告诉我们当前版本与运行形态。拿不到（安卓 APK / 服务瞬时不可用）就沿用本地信息 —— 显示不准也要能显示，不能因为一次探测失败让整块界面停在"读取中"。
    async function syncRuntimeInfo() {
        try {
            if (window.ElainaRuntime && window.ElainaRuntime.isNativeShell) edition = 'apk';
            if (typeof detectLocalRelay === 'function' && await detectLocalRelay()) {
                const response = await fetch('/api/server-info', { headers: { 'Accept': 'application/json' } });
                const info = await response.json();
                // 服务端版本只在形状合法时采用：它读的是二进制旁边的 package.json，
                // 容器里没有那个文件时会回占位值，采用它等于把版本号降级成「比谁都旧」。
                const remoteVersion = usableVersion(info && info.version);
                if (remoteVersion) currentVersion = remoteVersion;
                if (info && info.edition) edition = String(info.edition);
            }
        } catch (e) { /* 探测失败：保持本地版本与默认形态 */ }
        renderVersionLine();
    }

    function updateSourceConfig() {
        let mode = 'official';
        let url = '';
        try {
            mode = Store.getItem(SOURCE_KEY) === 'custom' ? 'custom' : 'official';
            url = String(Store.getItem(SOURCE_URL_KEY) || '').trim();
        } catch (e) { /* 忽略：读不到按官方源 */ }
        return { mode: mode, url: url };
    }

    /** 取最新 Release：只走本机服务。APK 也有内嵌服务，两端的版本比较与资产分类由服务端统一算。
        APK 的转发由原生拦截层接管（/api/app/update 在转发清单里），不走 detectLocalRelay 探测；
        桌面/浏览器形态先探测本机服务，没有中转就不用白发一次请求。 */
    async function fetchLatest() {
        const nativeShell = !!(window.ElainaRuntime && window.ElainaRuntime.isNativeShell);
        if (!nativeShell && (typeof detectLocalRelay !== 'function' || !(await detectLocalRelay()))) {
            throw new Error('本机服务不可用，暂时无法检查更新');
        }
        const source = updateSourceConfig();
        let endpoint = '/api/app/update';
        if (source.mode === 'custom') {
            if (!source.url) throw new Error('请先填写自定义更新源地址');
            endpoint += '?source=' + encodeURIComponent(source.url);
        }
        const response = await fetch(endpoint, { headers: { 'Accept': 'application/json' } });
        const payload = await response.json().catch(function () { return null; });
        if (!payload || typeof payload !== 'object') throw new Error('本机服务没有返回有效内容');
        if (!payload.ok) throw new Error(payload.message || '检查更新失败');
        return {
            release: payload.release,
            summary: payload.summary || null,
            current: payload.current || '',
            edition: payload.edition || '',
            viaBypass: payload.viaBypass === true
        };
    }

    let promptedTag = '';

    function autoCheckEnabled() {
        try { return Store.getItem(AUTO_CHECK_KEY) !== '0'; } catch (e) { return true; }
    }

    function syncAutoToggle() {
        const box = el('autoUpdateCheck');
        if (box) box.checked = autoCheckEnabled();
    }

    function bindAutoToggle() {
        const box = el('autoUpdateCheck');
        if (!box) return;
        syncAutoToggle();
        box.addEventListener('change', function () {
            try { Store.setItem(AUTO_CHECK_KEY, box.checked ? '1' : '0'); } catch (e) { /* 忽略：开关写不进去也不影响本次会话 */ }
        });
    }

    function syncSourceControls() {
        const cfg = updateSourceConfig();
        document.querySelectorAll('[data-update-source]').forEach(function (button) {
            button.classList.toggle('active', button.getAttribute('data-update-source') === cfg.mode);
        });
        const row = el('customUpdateSourceRow');
        if (row) row.classList.toggle('hidden', cfg.mode !== 'custom');
        const input = el('customUpdateSourceUrl');
        if (input && document.activeElement !== input) input.value = cfg.url;
    }

    function bindSourceControls() {
        document.querySelectorAll('[data-update-source]').forEach(function (button) {
            button.addEventListener('click', function () {
                try { Store.setItem(SOURCE_KEY, button.getAttribute('data-update-source')); } catch (e) { /* 忽略 */ }
                syncSourceControls();
            });
        });
        const input = el('customUpdateSourceUrl');
        if (input) {
            input.addEventListener('change', function () {
                try { Store.setItem(SOURCE_URL_KEY, String(input.value || '').trim()); } catch (e) { /* 忽略 */ }
            });
        }
        syncSourceControls();
    }

    function plainNotes(markdown) {
        // 弹窗正文走只支持行内的渲染器：先去掉块级标记（# 标题 / - 列表 / 链接），保留换行与可读性。
        return String(markdown || '')
            .replace(/\r/g, '')
            .replace(/^#{1,6}\s*/gm, '')
            .replace(/^[-*]\s+/gm, '• ')
            .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
            .replace(/[*_`>]/g, '')
            .trim()
            .slice(0, 600);
    }

    function promptUpdate(summary, options) {
        if (!summary || !summary.hasUpdate) return;
        const force = Boolean(options && options.force);
        const tag = String(summary.latestTag || '').trim();
        // 自动检查同一版本一次启动只提示一次；手动点「检查更新」必须每次都给结果。
        if (!tag || (!force && tag === promptedTag)) return;
        promptedTag = tag;
        if (typeof showCustomModal !== 'function') return;
        const current = String(summary.currentVersion || '').replace(/^v/i, '');
        const notes = plainNotes(summary.notes);
        const message = '发现新版本 ' + tag + (current ? '（当前 v' + current + '）' : '') + '。'
            + (notes ? '\n\n' + notes : '');
        showCustomModal({
            title: '发现新版本',
            message: message,
            confirmText: '打开发布页',
            cancelText: '稍后',
        }).then(function (open) {
            if (!open) return;
            const url = summary.pageUrl || RELEASE_PAGE;
            try { window.open(url, '_blank', 'noopener'); } catch (e) { location.href = url; }
        });
    }

    // isBooted() 只表示 bootstrap 已经启动；APK 异步读盘时它会在 cache 仍为空时就变成 true。
    // 这里必须等 bootstrap 的 Promise 完成，否则自动检查 / 自定义更新源会按空缓存的默认值执行。
    function whenStoreBooted(fn) {
        if (!window.Store || typeof Store.bootstrap !== 'function') { fn(); return; }
        let ready;
        try { ready = Store.bootstrap(); } catch (e) { fn(); return; }
        Promise.resolve(ready).then(fn, fn);
    }

    // 本次进程是否已经自动检查过。Store 未加载（极早期）时按「没检查过」处理，
    // 宁可多查一次也不要在启动时静默跳过。
    function autoCheckDoneThisRun() {
        try { return Boolean(Store.session.get(AUTO_CHECK_ONCE_KEY)); } catch (e) { return false; }
    }

    function markAutoCheckDone() {
        try { Store.session.set(AUTO_CHECK_ONCE_KEY, '1'); } catch (e) { /* 忽略：写不进去最多下次刷新再查一次 */ }
    }

    function scheduleAutoCheck() {
        const run = function () {
            window.setTimeout(function () {
                whenStoreBooted(function () {
                    if (!autoCheckEnabled()) return;
                    // 一次进程只自动检查一次：刷新页面不重复弹窗，只有冷启动（sessionStorage 已清空）才再检查。
                    if (autoCheckDoneThisRun()) return;
                    markAutoCheckDone();
                    void runCheck({ silent: true, auto: true });
                });
            }, 1500);
        };
        if (document.readyState === 'complete') run();
        else window.addEventListener('load', run, { once: true });
    }

    async function runCheck(options) {
        const silent = Boolean(options && options.silent);
        const auto = Boolean(options && options.auto);
        if (busy) return null;
        busy = true;
        const button = el('appUpdateCheckBtn');
        if (!silent && button) { button.disabled = true; button.textContent = '检查中…'; }
        // 检查中的反馈靠按钮文字；横幅只承载最终结果，避免连点时顶部横幅来回跳。
        if (!silent) hideUpdateNotice();
        try {
            const data = await fetchLatest();
            if (data.current) currentVersion = String(data.current);
            if (data.edition) edition = String(data.edition);
            if (!currentVersion) currentVersion = readLocalVersion();
            renderVersionLine();
            const summary = data.summary || { latestTag: '', currentVersion: currentVersion, hasUpdate: false, comparable: false, downloads: [], notes: '', publishedAt: '' };
            if (summary.hasUpdate) {
                hideUpdateNotice();
                // 手动检查每次都弹；自动检查同一版本一次启动只弹一次。
                promptUpdate(summary, { force: !silent && !auto });
            } else if (!silent) {
                // 已是新版不占页面：页面上方给一条短提示，更新详情只在弹窗里出现。
                const latest = summary.latestTag ? '（GitHub 最新：' + summary.latestTag + '）' : '';
                const text = summary.comparable
                    ? '已是最新版本' + latest + '。'
                    : '版本号格式无法比较，请到仓库 Releases 核对。';
                // 服务端绕过了本机 hosts/DNS 时如实说明：用户需要知道结果不是从被劫持的地址来的
                const bypassNote = data.viaBypass ? '（已绕过 hosts / DNS 直连）' : '';
                showUpdateNotice(text + bypassNote, summary.comparable ? 'ok' : 'warn');
            }
            return summary;
        } catch (err) {
            if (!silent) showUpdateNotice(describeFetchFailure(err), 'error');
            return null;
        } finally {
            busy = false;
            if (!silent && button) { button.disabled = false; button.textContent = '检查更新'; }
        }
    }

    function init() {
        if (initialized) return;
        initialized = true;
        currentVersion = readLocalVersion();
        renderVersionLine();
        bindAutoToggle();
        bindSourceControls();
        const button = el('appUpdateCheckBtn');
        if (button) button.addEventListener('click', function () { void runCheck(); });
        void syncRuntimeInfo();
        // Store 在 Web 是同步引导、APK 是异步读盘：先按默认值渲染开关，再等真实缓存校正。
        whenStoreBooted(syncAutoToggle);
        whenStoreBooted(syncSourceControls);
        scheduleAutoCheck();
    }

    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init, { once: true });
    else init();

    window.ElainaUpdate = {
        refresh: function () { return runCheck(); },
        syncAutoToggle: syncAutoToggle,
        syncSourceControls: syncSourceControls,
        state: function () { return { version: currentVersion, edition: edition }; },
        __test__: {
            describeFetchFailure: describeFetchFailure,
            plainNotes: plainNotes,
            showUpdateNotice: showUpdateNotice,
            promptUpdate: promptUpdate,
        },
    };
})();
