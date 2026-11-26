// 版本与更新（设置 → 高级）：从 GitHub 最新 Release 判断有没有新版本，并按运行形态给出对应安装包（手机版 APK / 桌面版 exe / 电脑版源码运行）；宿主自带的运维功能，不放插件里，只检测、不自动更新 —— 三端安装方式不同，静默替换的失败方式（锁文件、装到一半）比"手动点一下"危险得多。
// 版本比较、资产分组与「该下哪个包」都在服务端（updatecheck.BuildSummary）：两端都走 GET /api/app/update，
// 页面只渲染 summary；平台判定留在 core.js 的适配段（AGENTS.md D5）：APK 形态只读 window.ElainaRuntime.isNativeShell，桌面形态由服务端 ELAINA_EDITION 经 server-info 告知。
(function () {
    'use strict';

    const REPO = 'XYZ921746/ElainaChat-mod';
    const RELEASE_PAGE = 'https://github.com/' + REPO + '/releases/latest';

    /** 运行形态 → 界面名。电脑版 = 源码 / 浏览器；桌面版 = exe 壳。 */
    const EDITION_LABEL = {
        apk: '手机版（安卓 APK）',
        windows: '桌面版（WebView2 外壳）',
        web: '电脑版（源码运行 / 浏览器）',
    };
    /** 下载分组：固定顺序为 手机 → 桌面 → 电脑版源码；当前形态所在的组会被排到最前。 */
    const GROUP_LABEL = {
        apk: '手机版 APK',
        desktop: '桌面版安装包',
        source: '电脑版源码 zip',
    };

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

    function formatDate(iso) {
        const d = new Date(iso);
        if (isNaN(d.getTime())) return String(iso || '');
        const p = function (n) { return String(n).padStart(2, '0'); };
        return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate());
    }

    // 运行时状态

    let currentVersion = '';
    let edition = 'web';
    let initialized = false;
    let busy = false;

    function el(id) { return document.getElementById(id); }

    // 本地版本读侧栏页脚的 data-version，而不是读 package.json：APK 里没有 package.json，页脚是随包同步的唯一版本标记（检查脚本盯着它与 package.json 同步）。
    function readLocalVersion() {
        const node = el('appVersionFooter');
        return node ? String(node.getAttribute('data-version') || '').trim() : '';
    }

    function renderVersionLine() {
        const node = el('appUpdateVersionLine');
        if (!node) return;
        const version = (currentVersion || readLocalVersion() || '未知').replace(/^v/i, '');
        node.textContent = '当前版本 v' + version + ' · ' + (EDITION_LABEL[edition] || EDITION_LABEL.web);
    }

    function setHint(text, tone) {
        const node = el('appUpdateHint');
        if (!node) return;
        node.textContent = text || '';
        const color = tone === 'error' ? 'text-danger'
            : tone === 'ok' ? 'text-ok'
            : tone === 'warn' ? 'text-warn'
            : 'text-dim';
        node.className = 'text-[11px] ' + color;
    }

    // 让本机服务告诉我们当前版本与运行形态。拿不到（安卓 APK / 服务瞬时不可用）就沿用本地信息 —— 显示不准也要能显示，不能因为一次探测失败让整块界面停在"读取中"。
    async function syncRuntimeInfo() {
        try {
            if (window.ElainaRuntime && window.ElainaRuntime.isNativeShell) edition = 'apk';
            if (typeof detectLocalRelay === 'function' && await detectLocalRelay()) {
                const response = await fetch('/api/server-info', { headers: { 'Accept': 'application/json' } });
                const info = await response.json();
                if (info && info.version) currentVersion = String(info.version);
                if (info && info.edition) edition = String(info.edition);
            }
        } catch (e) { /* 探测失败：保持本地版本与默认形态 */ }
        renderVersionLine();
    }

    /** 取最新 Release：只走本机服务。APK 也有内嵌服务，两端的版本比较与资产分类由服务端统一算。
        APK 的转发由原生拦截层接管（/api/app/update 在转发清单里），不走 detectLocalRelay 探测；
        桌面/浏览器形态先探测本机服务，没有中转就不用白发一次请求。 */
    async function fetchLatest() {
        const nativeShell = !!(window.ElainaRuntime && window.ElainaRuntime.isNativeShell);
        if (!nativeShell && (typeof detectLocalRelay !== 'function' || !(await detectLocalRelay()))) {
            throw new Error('本机服务不可用，暂时无法检查更新');
        }
        const response = await fetch('/api/app/update', { headers: { 'Accept': 'application/json' } });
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

    function renderResult(summary) {
        const box = el('appUpdateResult');
        if (!box) return;
        box.classList.remove('hidden');

        const title = el('appUpdateTitle');
        const meta = el('appUpdateMeta');
        const notes = el('appUpdateNotes');
        const page = el('appUpdatePageLink');
        const downloads = el('appUpdateDownloads');
        const current = summary.currentVersion.replace(/^v/i, '');

        if (title) {
            if (summary.hasUpdate) title.textContent = '发现新版本 ' + summary.latestTag + '（当前 v' + current + '）';
            else if (summary.comparable) title.textContent = '已是最新版本（GitHub 最新：' + summary.latestTag + '）';
            else title.textContent = '无法比较版本：GitHub 最新为 ' + (summary.latestTag || '未知');
        }
        if (meta) {
            const parts = [];
            if (summary.publishedAt) parts.push('发布：' + formatDate(summary.publishedAt));
            if (current) parts.push('当前：v' + current);
            meta.textContent = parts.join(' · ');
        }
        if (notes) {
            // Release 正文是 GitHub 上的 Markdown，与插件 README 同一套渲染器；渲染器先把整段输入转义再拼标签，原始 HTML 只会显示成字面量。
            const text = summary.notes || '（这次 Release 没有写更新说明）';
            const R = window.ElainaReadme;
            if (R && typeof R.renderChat === 'function') notes.innerHTML = R.renderChat(text);
            else notes.textContent = text;   // 渲染器没加载时退回纯文本，不白屏
            notes.classList.remove('hidden');
        }
        if (downloads) {
            while (downloads.firstChild) downloads.removeChild(downloads.firstChild);
            summary.downloads.forEach(function (item) {
                const link = document.createElement('a');
                link.className = 'btn-secondary text-xs';
                link.href = item.url;
                link.target = '_blank';
                link.rel = 'noopener noreferrer';
                // 同一组有多个包时把文件名写出来，用户才分得清下哪个
                link.textContent = item.label + (item.multi && item.name ? '：' + item.name : '')
                    + (item.current ? '（当前平台）' : '');
                downloads.appendChild(link);
            });
            if (!summary.downloads.length) {
                const note = document.createElement('span');
                note.className = 'text-[11px] text-warn';
                note.textContent = '这次 Release 没带安装包，请到发布页下载。';
                downloads.appendChild(note);
            }
        }
        if (page) page.href = summary.pageUrl;
    }

    async function runCheck() {
        if (busy) return;
        busy = true;
        const button = el('appUpdateCheckBtn');
        if (button) { button.disabled = true; button.textContent = '检查中…'; }
        setHint('正在访问 GitHub…', '');
        try {
            const data = await fetchLatest();
            if (data.current) currentVersion = String(data.current);
            if (data.edition) edition = String(data.edition);
            if (!currentVersion) currentVersion = readLocalVersion();
            renderVersionLine();
            // 版本比较与下载分组由服务端算好（updatecheck.BuildSummary），页面只渲染。
            const summary = data.summary || { latestTag: '', currentVersion: currentVersion, hasUpdate: false, comparable: false, downloads: [], notes: '', publishedAt: '' };
            renderResult(summary);
            const base = summary.hasUpdate ? '有新版本可以下载。'
                : (summary.comparable ? '已是最新版本。' : '版本号格式无法比较，请到发布页核对。');
            // 服务端绕过了本机 hosts/DNS 时如实说明：用户需要知道结果不是从被劫持的地址来的
            const bypassNote = data.viaBypass
                ? '（本机 hosts / DNS 把 GitHub 指偏了，已自动改用公共 DNS 直连真实 IP，未修改系统设置）'
                : '';
            setHint(base + bypassNote, summary.hasUpdate ? 'warn' : 'ok');
        } catch (err) {
            setHint(describeFetchFailure(err), 'error');
        } finally {
            busy = false;
            if (button) { button.disabled = false; button.textContent = '检查更新'; }
        }
    }

    function init() {
        if (initialized) return;
        initialized = true;
        currentVersion = readLocalVersion();
        renderVersionLine();
        const button = el('appUpdateCheckBtn');
        if (button) button.addEventListener('click', function () { void runCheck(); });
        void syncRuntimeInfo();
    }

    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init, { once: true });
    else init();

    window.ElainaUpdate = {
        refresh: function () { return runCheck(); },
        state: function () { return { version: currentVersion, edition: edition }; },
        __test__: {
            describeFetchFailure: describeFetchFailure,
            renderResult: renderResult,
        },
    };
})();
