/* 桌面壳（WebView2）页面适配：无边框窗口的顶栏拖拽、窗口边缘缩放与窗口控制按钮。
   只在桌面壳里绑定；平台判断与壳协议在 core.js 的 ElainaRuntime（D5 / D14）。 */
(function () {
    'use strict';

    const runtime = window.ElainaRuntime;
    if (!runtime || !runtime.isDesktopShell) return;
    const shell = runtime.desktopShell;
    if (!shell) return;

    const root = document.documentElement;
    root.classList.add('desktop-shell');
    if (shell.nativeChrome) root.classList.add('mygo-shell');

    const minBtn = document.getElementById('winMinBtn');
    const maxBtn = document.getElementById('winMaxBtn');
    const closeBtn = document.getElementById('winCloseBtn');

    function onClick(el, fn) {
        if (!el) return;
        el.addEventListener('click', function (ev) {
            ev.preventDefault();
            fn();
        });
    }
    onClick(minBtn, function () { shell.minimize(); });
    onClick(maxBtn, function () { shell.toggleMaximize(); });
    onClick(closeBtn, function () { shell.close(); });

    let maximized = false;
    function syncMaximized(on) {
        maximized = on === true;
        root.classList.toggle('desktop-maximized', maximized);
        if (!maxBtn) return;
        maxBtn.classList.toggle('is-maximized', maximized);
        const label = maximized ? '还原' : '最大化';
        maxBtn.title = label;
        maxBtn.setAttribute('aria-label', label);
    }
    const offState = shell.onState(function (state) {
        syncMaximized(state && state.maximized);
    });
    window.addEventListener('beforeunload', function () {
        try { offState(); } catch (e) { /* 忽略 */ }
    });

    // WebView2 壳没有系统标题栏可抓：顶栏空白与标题区域按住并移动时经壳走原生拖拽；
    // 按钮、输入控件、插件插槽与公告面板保持正常交互。MyGo 壳用 CSS --app-region 原生拖拽，不绑这段。
    // 4px 阈值让单击/双击不触发拖拽（最大化时双击走 toggleMaximize，行为与系统标题栏一致）。
    const NO_DRAG = 'button, a, input, textarea, select, [contenteditable="true"], #headerModSlot, #announcePanel';
    const header = document.getElementById('chatHeader');
    if (header && !shell.nativeChrome) {
        header.addEventListener('mousedown', function (ev) {
            if (ev.button !== 0) return;
            const target = ev.target;
            if (target && target.closest && target.closest(NO_DRAG)) return;
            ev.preventDefault();
            if (ev.detail >= 2) {
                shell.toggleMaximize();
                return;
            }
            const startX = ev.screenX;
            const startY = ev.screenY;
            let started = false;
            function onMove(e) {
                if (started) return;
                if (Math.abs(e.screenX - startX) + Math.abs(e.screenY - startY) < 4) return;
                started = true;
                cleanup();
                shell.startDrag();
            }
            function cleanup() {
                window.removeEventListener('mousemove', onMove, true);
                window.removeEventListener('mouseup', cleanup, true);
                window.removeEventListener('blur', cleanup);
            }
            window.addEventListener('mousemove', onMove, true);
            window.addEventListener('mouseup', cleanup, true);
            window.addEventListener('blur', cleanup);
        });
    }

    // MyGo 的 Windows 原生拖动区在最大化时只还原窗口、不跟随鼠标：
    // 最大化期间由 CSS 摘掉 --app-region，改由这里按指针位移还原并移动窗口。
    if (shell.nativeChrome) {
        const dragRegions = [
            header,
            document.getElementById('sidebarBrand'),
        ].filter(Boolean);
        dragRegions.forEach(function (region) {
            region.addEventListener('mousedown', function (ev) {
                if (ev.button !== 0 || !maximized) return;
                const target = ev.target;
                if (target && target.closest && target.closest(NO_DRAG)) return;
                ev.preventDefault();
                if (ev.detail >= 2) {
                    shell.toggleMaximize();
                    return;
                }
                const startX = ev.screenX;
                const startY = ev.screenY;
                let started = false;
                function onMove(e) {
                    if (!started) {
                        if (Math.abs(e.screenX - startX) + Math.abs(e.screenY - startY) < 4) return;
                        started = true;
                        shell.startRestoreDrag(e.screenX, e.screenY);
                        return;
                    }
                    shell.moveRestoreDrag(e.screenX, e.screenY);
                }
                function cleanup() {
                    window.removeEventListener('mousemove', onMove, true);
                    window.removeEventListener('mouseup', cleanup, true);
                    window.removeEventListener('blur', cleanup);
                    if (started) shell.endRestoreDrag();
                }
                window.addEventListener('mousemove', onMove, true);
                window.addEventListener('mouseup', cleanup, true);
                window.addEventListener('blur', cleanup);
            });
        });
    }

    // WebView2 壳没有缩放边框，也没有系统 caption 可让最小化/还原保持尺寸：四边与四角各留 5px 透明热区，
    // 按住后用指针位移直接改窗口 Bounds。MyGo 壳自带边缘缩放（藏标题栏时仍保留），不创建这些热区。
    if (!shell.nativeChrome) {
        ['n', 's', 'w', 'e', 'nw', 'ne', 'sw', 'se'].forEach(function (dir) {
            const handle = document.createElement('div');
            handle.className = 'desktop-resize-handle';
            handle.setAttribute('data-dir', dir);
            handle.addEventListener('pointerdown', function (ev) {
                if (ev.button !== 0) return;
                ev.preventDefault();
                ev.stopPropagation();
                shell.startResize(dir, ev.screenX, ev.screenY);
                try { handle.setPointerCapture(ev.pointerId); } catch (e) { /* 没有指针捕获时仍可在窗口内拖动 */ }
                function onMove(e) {
                    shell.resizeTo(e.screenX, e.screenY);
                }
                function onUp() {
                    handle.removeEventListener('pointermove', onMove);
                    handle.removeEventListener('pointerup', onUp);
                    handle.removeEventListener('pointercancel', onUp);
                    window.removeEventListener('blur', onUp);
                    shell.endResize();
                    try { handle.releasePointerCapture(ev.pointerId); } catch (e) { /* 忽略 */ }
                }
                handle.addEventListener('pointermove', onMove);
                handle.addEventListener('pointerup', onUp);
                handle.addEventListener('pointercancel', onUp);
                window.addEventListener('blur', onUp);
            });
            document.body.appendChild(handle);
        });
    }

    // 窗口放大/还原瞬间边缘会露出 WebView2 底色：跟随页面当前背景色，深色主题下不闪浅色边。
    let bgTimer = 0;
    let bgLast = '';
    function syncBackground() {
        let color = '';
        try {
            color = String(window.getComputedStyle(document.body).backgroundColor || '').trim();
        } catch (e) { color = ''; }
        if (!/^rgb\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}\s*\)$/.test(color)) return;
        if (color === bgLast) return;
        bgLast = color;
        shell.setBackground(color);
    }
    function scheduleBackground() {
        if (bgTimer) window.clearTimeout(bgTimer);
        bgTimer = window.setTimeout(syncBackground, 80);
    }
    syncBackground();
    window.addEventListener('load', syncBackground);
    try {
        new MutationObserver(scheduleBackground).observe(root, {
            attributes: true,
            attributeFilter: ['data-theme', 'data-theme-template', 'style', 'class'],
        });
    } catch (e) { /* 主题切换不依赖窗口底色同步 */ }
})();
