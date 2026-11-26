/* 插件系统运行时：脚本注入、贡献与生命周期、服务表 / 设置窗 / 提示词、错误隔离、插件移除。
 * 原 mods-loader.js、mods-contributions.js、mods-services.js、mods-faults.js、mods-forget.js 合并而来：它们原本是"一个函数一个文件"的细碎拆分，
 * 互相之间靠 window.* 与 deps 注入连接，拆开只增加样板、不增加隔离。合并后按层维护。 */

// ===== 原 mods-loader.js =====
/* 插件脚本注入器：<script> 注入 / 超时 / 瞬时失败重试。只有 loadedScripts 一份共享状态。 */
(function () {
    'use strict';

    window.ElainaModsLoader = function (deps) {
        const loadedScripts = deps && deps.loadedScripts ? deps.loadedScripts : new Set();
        /* 脚本元素 → 插件目录：闭包里的 WeakMap 是注册归属的权威，元素上的 data-mod-dir 只供排查时看。
         * 插件脚本能改自己的 DOM 属性，但改不到这张表。 */
        const scriptDirs = deps && deps.scriptDirs ? deps.scriptDirs : new WeakMap();
        const SCRIPT_LOAD_TIMEOUT_MS = 15000;
    /** 尝试次数（首次 + 2 次重试）：请求失败并不等于插件坏了（文件被系统扫描占用、长连接被对端关掉），
     *  一次抖动就被 autoDisableBroken 写盘停用会误报「加载失败 · 已自动停用」；有限次后照旧停用并给出原因。 */
    const SCRIPT_LOAD_ATTEMPTS = 3;
    /** 每次重试前的等待（毫秒），逐次加长：给占用文件的进程一点时间松手 */
    const SCRIPT_RETRY_DELAYS = [400, 1200];

    /** 注入一个 <script>，resolve 于 load / reject 于 error（瞬时失败会重试）。
     *  dir 记进 scriptDirs：超时只是不再等它，请求仍可能稍后执行，注册归属必须按脚本元素查。 */
    function injectScript(src, attempt = 1, dir = '') {
        if (loadedScripts.has(src)) return Promise.resolve();
        return new Promise((resolve, reject) => {
            const el = document.createElement('script');
            // 重试时必须换一个 URL：同一地址的失败结果可能已被浏览器缓存，
            // 不带新参数的话"重试"只是从缓存里再拿一次同样的失败。
            el.src = attempt > 1
                ? src + (src.includes('?') ? '&' : '?') + 'retry=' + attempt
                : src;
            el.setAttribute('data-mod-script', '1');
            if (dir) {
                scriptDirs.set(el, dir);
                el.setAttribute('data-mod-dir', dir);   // 仅排查用；注册归属以 scriptDirs 为准
            }
            // 超时即失败：服务端/系统把文件占住时 onload/onerror 可能都不触发，没有这道闸整轮 loadAll 会永远停在这个 URL 上
            let settled = false;
            const timer = setTimeout(() => {
                if (settled) return;
                settled = true;
                try { el.remove(); } catch (e) { /* 忽略 */ }
                reject(new Error('脚本加载超时（' + Math.round(SCRIPT_LOAD_TIMEOUT_MS / 1000)
                    + ' 秒）：' + src));
            }, SCRIPT_LOAD_TIMEOUT_MS);
            const done = (fn) => (arg) => {
                if (settled) return;
                settled = true;
                clearTimeout(timer);
                fn(arg);
            };
            el.onload = done(() => { loadedScripts.add(src); resolve(); });
            el.onerror = done(() => {
                try { el.remove(); } catch (e) { /* 老浏览器没有 remove，忽略 */ }
                if (attempt >= SCRIPT_LOAD_ATTEMPTS) {
                    reject(new Error('脚本加载失败：' + src));
                    return;
                }
                const wait = SCRIPT_RETRY_DELAYS[attempt - 1] || 1200;
                console.warn('[Mod] 脚本加载失败，' + wait + 'ms 后重试（第 '
                    + (attempt + 1) + '/' + SCRIPT_LOAD_ATTEMPTS + ' 次）：' + src);
                setTimeout(() => {
                    injectScript(src, attempt + 1, dir).then(resolve, reject);
                }, wait);
            });
            document.head.appendChild(el);
        });
    }

        return { injectScript, SCRIPT_LOAD_TIMEOUT_MS };
    };
})();

// ===== 原 mods-contributions.js =====
/* 插件贡献与生命周期：每个 mod 的可撤销贡献（activate / deactivate / dispose）与 host.signal 的 AbortController 生命周期。 */
(function () {
    'use strict';

    window.ElainaModsContributions = function () {
    /** 每个 mod 的可撤销贡献：modId → Set<contribution> */
    const contributions = new Map();

    function contributionSet(modId) {
        if (!contributions.has(modId)) contributions.set(modId, new Set());
        return contributions.get(modId);
    }

    /* 登记一项贡献并立即 activate；modId 是归属，停用/卸载时按它整批回收。 */
    function addContribution(modId, c) {
        contributionSet(modId).add(c);
        try {
            if (typeof c.activate === 'function') c.activate();
        } catch (e) {
            // 挂载失败不该连累别的贡献，但必须报出来 —— 否则表现为"注册了没反应"
            console.error('[Mod:' + modId + '] 注册项挂载失败（已跳过这一项）', e);
        }
        return c;
    }

    /** 对某个 mod 的全部贡献依次执行某个动作（单项出错不影响其余） */
    function forEachContribution(modId, action) {
        const set = contributions.get(modId);
        if (!set) return;
        for (const c of [...set]) {
            try {
                if (typeof c[action] === 'function') c[action]();
            } catch (e) {
                console.error('[Mod:' + modId + '] ' + action + ' 失败（继续处理其余注册项）', e);
            }
        }
    }

    // 生命周期信号（host.signal）：停用再启用**不能**发 abort（同一个 api 还要继续用，插件停了轮询就再没第二次机会恢复）；
    // 只有真正卸载/删除（dispose）才 abort
    const lifecycleCtl = new Map();
    /* 造一个生命周期信号：优先 AbortController，环境里没有时给一个**形状相同**的最小实现 ——
     * host.signal 是插件依赖的公开契约，不能因为"这个环境没 AbortController"就变成 undefined。 */
    function makeLifecycle() {
        if (typeof AbortController === 'function') {
            const ctl = new AbortController();
            return { signal: ctl.signal, abort: () => { try { ctl.abort(); } catch (e) { /* 忽略 */ } } };
        }
        const listeners = new Set();
        const signal = {
            aborted: false,
            addEventListener(_type, fn) { if (typeof fn === 'function') listeners.add(fn); },
            removeEventListener(_type, fn) { listeners.delete(fn); },
        };
        return {
            signal,
            abort() {
                if (signal.aborted) return;
                signal.aborted = true;
                for (const fn of [...listeners]) {
                    try { fn(); } catch (e) { /* 监听者出错不影响其它监听者 */ }
                }
            },
        };
    }
    function lifecycleFor(modId) {
        if (!lifecycleCtl.has(modId)) lifecycleCtl.set(modId, makeLifecycle());
        return { signal: lifecycleCtl.get(modId).signal };
    }
    function abortLifecycle(modId) {
        const ctl = lifecycleCtl.get(modId);
        if (ctl) { try { ctl.abort(); } catch (e) { /* 忽略 */ } }
        lifecycleCtl.delete(modId);
    }

    /** 停用：摘掉贡献但保留 spec，之后还能 activate 回来 */
    function deactivateContributions(modId) { forEachContribution(modId, 'deactivate'); }
    /** 重新启用：用保留的 spec 挂回去 */
    function activateContributions(modId) { forEachContribution(modId, 'activate'); }
    /** 卸载：真删。调用后这个 mod 的贡献表被清空 */
    function disposeContributions(modId) {
        // 倒序释放：后注册的先摘，和构造顺序相反（与栈式清理一致）
        const set = contributions.get(modId);
        if (set) {
            for (const c of [...set].reverse()) {
                try { if (typeof c.dispose === 'function') c.dispose(); }
                catch (e) { console.error('[Mod:' + modId + '] 释放注册项失败', e); }
            }
        }
        contributions.delete(modId);
        // 真正卸载：告诉插件停掉长任务（停用/启用不会走到这里）
        abortLifecycle(modId);
    }

        return {
            contributionSet, addContribution, forEachContribution,
            deactivateContributions, activateContributions, disposeContributions,
            lifecycleFor, abortLifecycle,
        };
    };
})();

// ===== 原 mods-services.js =====
/* 插件服务表 / 设置打开器 / 提示词登记：三块共享同一份"插件注册后要能撤销"的生命周期；registry / contributionSet / guardMod 由 mods.js 注入。 */
(function () {
    'use strict';

    window.ElainaModsServices = function (deps) {
        const getRegistry = deps && deps.getRegistry ? deps.getRegistry : () => new Map();
        const contributionSet = deps && deps.contributionSet ? deps.contributionSet : () => new Set();
        const guardMod = deps && deps.guardMod ? deps.guardMod : (id, where, fn, fallback) => { try { return fn(); } catch (e) { return fallback; } };

    /* 插件服务表：name → Map(modId → api)。宿主用 ElainaMods.service(name) 找服务，不得引用插件专有全局名（D3）。 */
    const services = new Map();
    function registerService(modId, name, api) {
        const key = String(name || '').trim();
        if (!key) return () => {};
        if (!services.has(key)) services.set(key, new Map());
        services.get(key).set(modId, api);
        return () => {
            const m = services.get(key);
            if (!m) return;
            m.delete(modId);
            if (!m.size) services.delete(key);
        };
    }
    function findService(name) {
        const key = String(name || '').trim();
        const m = services.get(key);
        if (!m) return null;
        for (const [modId, api] of m) {
            const entry = getRegistry().get(modId);
            if (entry && entry.state === 'ready') return api;
        }
        return null;
    }
    function removeModServices(modId) {
        for (const [key, m] of services) {
            m.delete(modId);
            if (!m.size) services.delete(key);
        }
    }

    /** 插件注册的 system 提示词片段：id -> text（**当前生效**的那些） */
    const promptHints = new Map();

    /* 插件声明的提示词原文：id -> text（与启用状态无关）。与 promptHints 分开：停用是"把这段提示词摘下来"、
     * 而不是"忘掉插件写过什么"；启用时要能原样挂回去，所以原文留在这里。 */
    const promptHintText = new Map();

    /* 给某个 mod 挂上"提示词"这条贡献（每个 mod 只挂一次）：插件会随场景切换反复调 setPromptHint，
     * 每次调用都新增贡献的话，停用会反复删同一个键、恢复时还会按登记顺序挂回当时那份文本；这里 activate 永远读当前原文。 */
    function ensurePromptHintContribution(modId) {
        const set = contributionSet(modId);
        for (const c of set) {
            if (c.__promptHint) return;
        }
        set.add({
            __promptHint: true,
            activate() {
                if (promptHintText.has(modId)) promptHints.set(modId, promptHintText.get(modId));
            },
            deactivate() { promptHints.delete(modId); },
            dispose() { promptHints.delete(modId); promptHintText.delete(modId); },
        });
    }

    /** 简易事件总线（宿主 ↔ 插件、插件 ↔ 插件） */
    const bus = new Map();

    const settingsOpeners = new Map();

    /** 登记一个插件的设置打开函数（由 settings.modal 插槽实现调用） */
    function registerSettingsOpener(modId, openers) {
        const id = String(modId || '');
        if (!id) return;
        settingsOpeners.set(id, openers || {});
        // 兼容镜像：已安装的旧插件会直接读这张全局表去打开别的插件的设置，
        //   宿主自己不再读它，但**不能删** —— 删了这些插件会静默失效，而它们装在本机、改不了
        try {
            if (!window.__modSettingsOpeners) window.__modSettingsOpeners = {};
            const open = openers && openers.open;
            if (typeof open === 'function') window.__modSettingsOpeners[id] = open;
        } catch (e) { /* 忽略 */ }
    }
    /** 注销（插件停用/卸载时） */
    function unregisterSettingsOpener(modId) {
        const id = String(modId || '');
        settingsOpeners.delete(id);
        try {
            if (window.__modSettingsOpeners) delete window.__modSettingsOpeners[id];
        } catch (e) { /* 忽略 */ }
    }
    /* 按插件 id 关闭设置窗。必须有：宿主界面的 × / 点遮罩 / Esc 都只是把弹窗藏起来、不经过插件的 `close`，
     * 于是 spec.onClose 永远不触发 —— 插件靠它保存设置、停计时器，结果"关窗后改动丢失、定时器还在跑"。 */
    function closeModSettings(modId) {
        const hit = settingsOpeners.get(String(modId || ''));
        if (!hit || typeof hit.close !== 'function') return false;
        return guardMod(modId, '关闭设置窗', () => { hit.close(); return true; }, false);
    }
    /** 按插件 id 打开设置；没有则返回 false（调用方据此回落到分栏） */
    function openModSettings(modId) {
        const hit = settingsOpeners.get(String(modId || ''));
        if (!hit || typeof hit.open !== 'function') return false;
        return guardMod(modId, '打开设置窗', () => { hit.open(); return true; }, false);
    }
    /** 该插件有没有设置窗（插件卡片据此决定要不要画齿轮） */
    function hasModSettings(modId) {
        const hit = settingsOpeners.get(String(modId || ''));
        return Boolean(hit && typeof hit.open === 'function');
    }

    /** 供宿主取全部插件的提示词片段（拼进 system） */
    function collectPromptHints() {
        const out = [];
        for (const [id, text] of promptHints) {
            if (text) out.push(text);
        }
        return out;
    }

        return {
            registerService, findService, removeModServices,
            promptHints, promptHintText, ensurePromptHintContribution,
            registerSettingsOpener, unregisterSettingsOpener,
            closeModSettings, openModSettings, hasModSettings,
            collectPromptHints,
            settingsOpeners,
        };

    };
})();

// ===== 原 mods-faults.js =====
/* 插件错误隔离与失败记录：统一错误预算（reportModFault / guardMod / guardModAsync）与落盘的失败原因。 */
(function () {
    'use strict';

    window.ElainaModsFaults = function (deps) {
        const getRegistry = deps.getRegistry;
        const setModEnabled = deps.setModEnabled;
        const deactivateContributions = deps.deactivateContributions;
        const MOD_FAULT_LIMIT = deps.MOD_FAULT_LIMIT;
        const MOD_FAILED_KEY_PREFIX = deps.MOD_FAILED_KEY_PREFIX;
    /** 统一的插件错误出口：带插件 id、计入错误预算；超过上限自动停用。 */
    function reportModFault(modId, where, error, opts) {
        const count = !opts || opts.count !== false;
        const detail = String((error && error.message) || error || '未知错误');
        console.error('[Mod:' + modId + '] ' + where + ' 失败（已隔离，不影响宿主）', error);
        if (!count) return;
        const entry = getRegistry().get(modId);
        if (!entry) return;
        entry.faultCount = (entry.faultCount || 0) + 1;
        if (entry.state !== 'ready' || entry.faultCount < MOD_FAULT_LIMIT) return;
        entry.state = 'error';
        entry.error = '运行期连续出错 ' + entry.faultCount + ' 次（最近一次：'
            + where + '）：' + detail;
        autoDisableBroken(modId, entry);
        console.error('[Mod:' + modId + '] 运行期错误过多，已自动停用；其余插件与宿主继续运行');
    }

    /** 同步调用插件回调：异常不越过这条线。 */
    function guardMod(modId, where, fn, fallback, opts) {
        try { return fn(); } catch (e) {
            reportModFault(modId, where, e, opts);
            return fallback;
        }
    }

    /** 异步版：同步异常与 Promise 拒绝都收在这里（否则会变成 unhandledrejection）。 */
    function guardModAsync(modId, where, fn, fallback) {
        try {
            const result = fn();
            if (result && typeof result.then === 'function') {
                return result.catch((e) => {
                    reportModFault(modId, where, e);
                    return fallback;
                });
            }
            return result;
        } catch (e) {
            reportModFault(modId, where, e);
            return fallback;
        }
    }

    function autoDisableBroken(id, entry) {
        try { setModEnabled(id, false); } catch (e) { /* 写盘失败也要继续收回注册项 */ }
        // 先通知插件本体再摘注册项：插件自建的 DOM / 定时器 / rAF / Audio 不在贡献表里，
        // 只摘注册项等于把它留在「界面还在跑、卡片说已停用」的半启用状态（D20）。
        // 回调失败也要继续往下走 —— 停用流程本身不能因为插件再次抛错而中断。
        try {
            const api = entry && entry.api;
            if (api && typeof api.setEnabled === 'function') {
                guardModAsync(id, '插件 setEnabled(false) 回调（自动停用）', () => api.setEnabled(false));
            }
        } catch (e) { /* 同上 */ }
        try { deactivateContributions(id); } catch (e) { /* 同上 */ }
        if (entry) {
            entry.autoDisabled = true;      // 供设置界面区分「用户关的」与「坏了自己关的」
            entry.enabledBefore = true;     // 它本来是要启用的，只是失败了
            entry.state = 'error';
            // 原因单独存一个键，不塞进 enabled 那个键（那是开关语义，混进原因会让"0/1"的解析变得脆弱）
            try {
                Store.setItem(MOD_FAILED_KEY_PREFIX + id, JSON.stringify({
                    at: Date.now(),
                    error: String((entry.error || '') || '未知错误'),
                }));
            } catch (e) { /* 存不下就只影响"原因能不能跨会话保留"，不影响隔离 */ }
        }
    }

    /** 读某个插件上次的失败记录（没有则 null） */
    function readModFailure(id) {
        try {
            const raw = Store.getItem(MOD_FAILED_KEY_PREFIX + id);
            if (!raw) return null;
            const o = JSON.parse(raw);
            return (o && typeof o === 'object' && o.error) ? o : null;
        } catch (e) { return null; }
    }

    /** 清掉失败记录（用户手动重新启用时调用：他想再试一次，就不该再顶着上次的错误） */
    function clearModFailure(id) {
        try { Store.removeItem(MOD_FAILED_KEY_PREFIX + id); } catch (e) { /* 忽略 */ }
    }

        return { reportModFault, guardMod, guardModAsync, autoDisableBroken, readModFailure, clearModFailure };
    };
})();

// ===== 原 mods-forget.js =====
/* 插件移除：forgetMod 清启用状态、注册项、服务、工厂与已注入脚本记录。 */
(function () {
    'use strict';

    window.ElainaModsForget = function (deps) {
        const getRegistry = deps.getRegistry;
        const disposeContributions = deps.disposeContributions;
        const removeModServices = deps.removeModServices;
        const getPendingRegistrations = deps.getPendingRegistrations;
        const getRegByDir = deps.getRegByDir;
        const getDirByReg = deps.getDirByReg;
        const loadedScripts = deps.loadedScripts;
        const getModRoot = deps.getModRoot;
        const MOD_ENABLED_KEY_PREFIX = deps.MOD_ENABLED_KEY_PREFIX;
    /* 忘掉某个插件的启用状态（删插件时调用）：留着没意义，而且重装同一插件会读到上次的状态，
     * 与"默认关闭、用户手动开"的约定冲突（新装的插件会在用户不知情时改动界面）。 */
    function forgetMod(id) {
        try {
            Store.removeItem(MOD_ENABLED_KEY_PREFIX + id);
            const entry = getRegistry().get(id);
            getRegistry().delete(id);
            // 真删：注册过的插槽/样式/提示词/事件订阅一并释放，
            //   否则界面里会留下一个指向已经不存在的插件的入口（点了没反应）
            disposeContributions(id);
            removeModServices(id);
            // 工厂也丢掉：重装同一个插件时应当是一次干净的重注册
            getPendingRegistrations().delete(id);
            const rn = entry && entry.regName;
            if (rn) {
                getRegByDir().forEach((v, k) => { if (v === rn) getRegByDir().delete(k); });
                getDirByReg().delete(rn);
            }
            // 清"已注入脚本"记录要同时认 id 与**实际目录名**（两者可能不同，只按 id 匹配会漏删，
            //   重装后脚本不再重新注入）；匹配锚定 getModRoot() 紧后方的第一个路径段而非子串 ——
            //   否则 id 叫 `files` / `mods` 的插件会因子串匹配清掉**所有**插件的记录
            const needles = ['/' + id + '/'];
            if (entry && entry.manifest && entry.manifest.dir) needles.push('/' + entry.manifest.dir + '/');
            loadedScripts.forEach((v, k) => {
                if (!k.startsWith(getModRoot())) return;
                const tail = k.slice(getModRoot().length);
                if (needles.some((n) => tail.startsWith(n.slice(1)))) loadedScripts.delete(k);
            });
        } catch (e) { /* 忽略 */ }
    }

        return { forgetMod };
    };
})();
