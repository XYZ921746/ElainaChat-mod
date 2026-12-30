/* 插件加载管线：依赖判定、发现与批量加载、单插件加载、运行时启用 / 停用。
 * 原 mods-deps.js、mods-load-one.js、mods-enable.js、mods-load.js 合并而来：它们原本是"一个函数一个文件"的细碎拆分，
 * 互相之间靠 window.* 与 deps 注入连接，拆开只增加样板、不增加隔离。合并后按层维护。 */

// ===== 原 mods-deps.js =====
/* 插件依赖判定：manifestKeyIndex / findMissingDeps / pullUpPrerequisites 与三键身份查找。 */
(function () {
    'use strict';

    window.ElainaModsDeps = function (deps) {
        const getRegByDir = deps.getRegByDir;
        const modsGloballyEnabled = deps.modsGloballyEnabled;
        const isModEnabled = deps.isModEnabled;
        const setModEnabled = deps.setModEnabled;
        const getRegistry = deps.getRegistry;
        const getDirByReg = deps.getDirByReg;
    /* 清单索引：清单 id / 目录名 / 注册名 → 清单条目。`after` 三种键都可能引用，
     * 建索引的地方不止一处，各写一份必然漂移，收敛成一个函数。 */
    function manifestKeyIndex(manifests) {
        const byKey = new Map();
        for (const m of manifests) {
            if (m.id) byKey.set(m.id, m);
            if (m.dir && !byKey.has(m.dir)) byKey.set(m.dir, m);
            const rn = m.dir ? getRegByDir().get(m.dir) : null;
            if (rn && !byKey.has(rn)) byKey.set(rn, m);
        }
        return byKey;
    }

    /* 找出每个插件**不可用的前置**并说明原因（未安装 / 未启用 / 级联不可用三种，提示各不同）：
     * sortByDependency 对找不到的依赖静默跳过；身份判定同时认清单 id / 目录名 / 注册名，改名后不误报。 */
    function findMissingDeps(manifests) {
        const byKey = manifestKeyIndex(manifests);

        // 第一轮：只算"未安装 / 未启用"（不涉及级联）
        const missing = new Map();
        for (const m of manifests) {
            const deps = Array.isArray(m.after) ? m.after : [];
            const lack = [];
            for (const d of deps) {
                const target = byKey.get(d);
                if (!target) {
                    lack.push({ id: d, reason: '未安装', fixable: false });
                    continue;
                }
                // 前置存在但被禁用（或全局插件系统关着）→ 同样不可用
                if (!modsGloballyEnabled()) {
                    lack.push({ id: d, reason: '插件系统总开关已关闭', fixable: true });
                } else if (!isModEnabled(target.id, target)) {
                    lack.push({ id: d, reason: '未启用', fixable: true });
                }
            }
            if (lack.length) missing.set(m.id, lack);
        }

        // 第二轮：级联 —— 前置自己也被拦时标成"前置本身不可用"；
        //   一遍不够（A 依赖 B、B 依赖 C），迭代到稳定，否则 A 会显示"前置 B 已就绪"而 B 没起来
        for (let round = 0; round < manifests.length; round++) {
            let changed = false;
            for (const m of manifests) {
                const lack = missing.get(m.id);
                if (!lack) continue;
                for (const item of lack) {
                    if (item.reason !== '未安装' && item.reason !== '未启用') continue;
                    const depBlocked = missing.has(item.id);
                    if (depBlocked) {
                        item.reason = '前置本身不可用（它自己也缺前置）';
                        item.fixable = false;
                        changed = true;
                    }
                }
            }
            if (!changed) break;
        }
        return missing;
    }

    /* 把**已启用插件**的前置自动带上（只写开关，不动加载；顺序由 sortByDependency 提供）：
     * 未安装的不装（加载期按「未安装」拒绝），环依赖用 visiting 挡住 —— 否则依赖方每次启动都被拒。 */
    function pullUpPrerequisites(manifests) {
        if (!modsGloballyEnabled()) return;   // 总开关关着时一切都不加载，别动开关
        const byKey = manifestKeyIndex(manifests);
        const pulled = [];
        const visit = (m, visiting) => {
            for (const d of (Array.isArray(m.after) ? m.after : [])) {
                const dep = byKey.get(d);
                if (!dep) continue;                     // 未安装：加载期会报
                if (visiting.has(dep.id)) continue;     // 环
                visiting.add(dep.id);
                if (!isModEnabled(dep.id, dep)) {
                    setModEnabled(dep.id, true);
                    pulled.push(dep.name || dep.id);
                }
                visit(dep, visiting);                   // 前置的前置也要带上
            }
        };
        for (const m of manifests) {
            if (!isModEnabled(m.id, m)) continue;       // 依赖方自己没启用：它的前置不用拉
            visit(m, new Set([m.id]));
        }
        if (pulled.length) {
            console.log('[Mod] 已连同前置一起启用：' + [...new Set(pulled)].join('、')
                + '（依赖方是启用的，前置不该停在关闭状态）');
        }
    }

    function findByKey(key) {
        const k = String(key || '');
        if (!k) return null;
        let entry = getRegistry().get(k);
        if (!entry) {
            const dir = getDirByReg().get(k);
            if (dir) entry = [...getRegistry().values()].find((e) => (e.manifest.dir || e.manifest.id) === dir);
        }
        if (!entry) entry = [...getRegistry().values()].find((e) => (e.manifest.dir || e.manifest.id) === k);
        return entry || null;
    }

    /* 谁正在用这个插件：`after` 指向它、且已启用并加载成功（ready）的依赖方 ——
     * 停用/卸载前先问它（前置一被关掉，正在跑的依赖方下一轮就会以"前置不可用"被拒）。 */
    function dependentsOf(id) {
        const entry = getRegistry().get(id) || findByKey(id);
        if (!entry) return [];
        const out = [];
        for (const e of getRegistry().values()) {
            if (e === entry) continue;
            const after = Array.isArray(e.manifest.after) ? e.manifest.after : [];
            // 三键匹配（清单 id / 目录名 / 注册名）—— 与 findByKey 同一套判据
            if (!after.some((d) => findByKey(d) === entry)) continue;
            if (e.state === 'ready' && isModEnabled(e.manifest.id, e.manifest)) {
                out.push({ id: e.manifest.id, name: e.manifest.name || e.manifest.id });
            }
        }
        return out;
    }

        return { manifestKeyIndex, findMissingDeps, pullUpPrerequisites, findByKey, dependentsOf };
    };
})();

// ===== 原 mods-load-one.js =====
// 单个插件加载：启用判定、依赖拒绝、注入、工厂执行与失败停用。
(function () {
    'use strict';

    window.ElainaModsLoadOne = function (deps) {
        const getRegistry = deps.getRegistry;
        const isModEnabled = deps.isModEnabled;
        const readModFailure = deps.readModFailure;
        const deactivateContributions = deps.deactivateContributions;
        const findByKey = deps.findByKey;
        const refusalMessage = deps.refusalMessage;
        const modsGloballyEnabled = deps.modsGloballyEnabled;
        const resolveModAsset = deps.resolveModAsset;
        const injectStyleLink = deps.injectStyleLink;
        const injectScript = deps.injectScript;
        const setLoadingDir = deps.setLoadingDir;
        const getPendingRegistrations = deps.getPendingRegistrations;
        const getRegByDir = deps.getRegByDir;
        const lifecycleFor = deps.lifecycleFor;
        const withTimeout = deps.withTimeout;
        const createHostApi = deps.createHostApi;
        const MOD_INIT_TIMEOUT_MS = deps.MOD_INIT_TIMEOUT_MS;
        const autoDisableBroken = deps.autoDisableBroken;
        const hasExplicitEnabledFlag = deps.hasExplicitEnabledFlag || (() => true);

    /* 并发去重：显式开关与前置自动拉起同一帧到达时，两个 loadOne 会各注入一遍脚本 ——
     * 后注入的 IIFE 会顶掉前一份挂在 window 上的插件接口，而前一份的工厂晚到只会改到「已经不在 window 上的旧对象」，
     * 结果是接口残缺（如立绘基址为空）。在途装载共享同一个 Promise，工厂保证只跑一次。 */
    const inFlightLoads = new Map();
    function loadOne(manifest, missingDeps = []) {
        const prev = getRegistry().get(manifest.id);
        if (prev && prev.state === 'ready') return Promise.resolve(prev);
        const going = inFlightLoads.get(manifest.id);
        if (going) return going;
        const p = doLoadOne(manifest, missingDeps).finally(() => inFlightLoads.delete(manifest.id));
        inFlightLoads.set(manifest.id, p);
        return p;
    }

    async function doLoadOne(manifest, missingDeps = []) {
        // 幂等：已就绪的插件不重跑工厂（loadAll 被启动与多设备同步各调用一次，重跑会产出两份界面与两组定时器），挂回只走 activateContributions()
        const prev = getRegistry().get(manifest.id);
        if (prev && prev.state === 'ready') return prev;

        const entry = { manifest, state: 'pending', error: null, api: null };
        getRegistry().set(manifest.id, entry);

        // 先判本插件是否启用（前置判定在其后，否则默认关闭的插件会被误报成"坏了"）；上次失败被自动停用与用户手动关闭必须分开：原因从存储读（刷新后 registry 是空的）
        if (!isModEnabled(manifest.id, manifest)) {
            const fail = readModFailure(manifest.id);
            if (fail) {
                entry.state = 'error';
                entry.error = fail.error;
                entry.autoDisabled = true;
                entry.failedAt = fail.at;
            } else {
                entry.state = 'disabled';
            }
            deactivateContributions(manifest.id);
            return entry;
        }
        // exec 高危能力的「默认开」到此为止：defaultEnabled 只被作者单方面写在 manifest 里，
        // 直接放开等于把 shell 交给所有第三方 zip。设置页弹窗只能挡"用户点开关"这条路，
        // 启动路径必须自己卡这一关：用户没显式开过就禁止加载，让用户在插件卡片里看到原因与操作路径。
        const serverCaps = manifest.server && Array.isArray(manifest.server.capabilities)
            ? manifest.server.capabilities : [];
        if (serverCaps.includes('exec') && !hasExplicitEnabledFlag(manifest.id)) {
            entry.state = 'blocked';
            entry.error = '这个插件声明了服务端高危能力（执行本机命令），需要你在「设置 → 插件」里手动打开开关并确认后才能运行。';
            deactivateContributions(manifest.id);
            return entry;
        }
        // 前置不可用 → 拒绝加载并给出可读原因（照常加载会让插件在缺依赖时降级运行：界面正常而功能缺失）；判定同时看"装没装"与"启用没启用"
        const lack = (missingDeps || []).slice();
        for (const d of (Array.isArray(manifest.after) ? manifest.after : [])) {
            if (lack.some((x) => x.id === d)) continue;    // 已有结论的不重复报
            const depEntry = findByKey(d);
            if (depEntry && (depEntry.state === 'error' || depEntry.state === 'blocked')) {
                lack.push({
                    id: d,
                    reason: depEntry.state === 'error' ? '加载失败' : '自身前置不可用',
                    fixable: false,
                });
            }
        }
        if (lack.length) {
            entry.state = 'blocked';
            entry.missingDeps = lack;
            // 被拒绝加载的插件不该继续占着界面入口或往提示词里加东西。
            deactivateContributions(manifest.id);
            entry.error = refusalMessage(lack);
            console.error('[Mod:' + manifest.id + '] ' + entry.error);
            return entry;
        }

        if (!modsGloballyEnabled()) {
            entry.state = 'disabled';
            deactivateContributions(manifest.id);
            return entry;
        }

        try {
            // 清单由插件作者编写，不可信：外链与越界路径一律拒绝；走 injectStyleLink 而非直接建 <link>，否则插件停用后 CSS 仍然生效
            for (const css of (Array.isArray(manifest.styles) ? manifest.styles : [])) {
                const href = resolveModAsset(manifest, css, 'styles');
                if (!href) throw new Error('manifest.styles 里有不合法的路径（必须是本插件目录内的相对路径）：' + css);
                injectStyleLink(manifest, href);
            }

            // 注入前记下当前目录：插件脚本执行 register 时据此归属注册名；manifest.scripts 先注入、entry 最后（装配文件要调用其它文件定义的东西）
            const entrySrc = manifest.entry || 'index.js';
            const extra = Array.isArray(manifest.scripts) ? manifest.scripts : [];
            const deps = extra.filter((s) => typeof s === 'string' && s && s !== entrySrc);
            const allScripts = [...deps, entrySrc];
            setLoadingDir(manifest.dir || manifest.id);
            try {
                for (const one of allScripts) {
                    // 脚本路径同样拒绝外链与 ../ 越界，否则 manifest 能把任意站点的 JS 注入宿主页面。
                    const src = resolveModAsset(manifest, one, 'scripts');
                    if (!src) throw new Error('脚本路径不合法（必须是本插件目录内的相对路径）：' + one);
                    await injectScript(src, 1, manifest.dir || manifest.id);
                }
            } finally {
                setLoadingDir(null);
            }

            // 先按 manifest.id 找 factory，找不到再按本目录注册名反查（用户改目录名而 manifest 没写 id 时，只按 id 查会永远查不到：插件"已加载但从不初始化"）
            let factory = getPendingRegistrations().get(manifest.id);
            let regName = manifest.id;
            // 登记记录带着来源目录：注册名与目录对不上时不能执行，这是"替别人登记工厂"的唯一信号。
            const ownedFactory = (rec) => {
                if (!rec || typeof rec.factory !== 'function') return null;
                const ownDir = manifest.dir || manifest.id;
                if (rec.dir && rec.dir !== ownDir) {
                    console.error('[Mod:' + manifest.id + '] 注册名「' + regName + '」来自另一个目录（'
                        + rec.dir + '），已拒绝执行');
                    return null;
                }
                return rec.factory;
            };
            factory = ownedFactory(factory);
            if (typeof factory !== 'function') {
                const byDir = getRegByDir().get(manifest.dir || manifest.id);
                regName = byDir || regName;
                if (byDir) {
                    const rec = getPendingRegistrations().get(byDir);
                    factory = ownedFactory(rec);
                    if (typeof factory === 'function') {
                        console.warn('[Mod:' + manifest.id + '] 清单 id 与注册名不一致（'
                            + manifest.id + ' ≠ ' + byDir + '），已按注册名加载'
                            + '（建议在 manifest.json 里显式写 "id": "' + byDir + '"）');
                    }
                }
            }

            if (typeof factory === 'function') {
                entry.regName = regName;
                // 卸载/删除时 abort，插件据此停掉轮询、下载、定时器；临时停用不触发。
                const lifecycle = lifecycleFor(manifest.id);
                // 工厂是第三方入口，可能返回永不 resolve 的 Promise；不加超时会让整轮加载一起卡住。
                entry.api = await withTimeout(
                    Promise.resolve().then(() => factory(createHostApi(manifest, regName, lifecycle))),
                    MOD_INIT_TIMEOUT_MS,
                    '初始化超时（' + Math.round(MOD_INIT_TIMEOUT_MS / 1000)
                        + ' 秒没有返回结果，插件可能卡在某个 await 上）');
            } else if (manifest.autoInit !== false) {
                // 没有 register 的插件，脚本加载成功即算可用。
                entry.api = null;
            }
            entry.state = 'ready';
        } catch (err) {
            entry.state = 'error';
            entry.error = String((err && err.message) || err);
            // 失败即停用并收回注册项（半初始化的插件会留下点不动的按钮与样式错乱）；停用状态与原因都必须写盘，否则每次启动都会重试失败、刷同一批错误
            autoDisableBroken(manifest.id, entry);
            console.error('[Mod:' + manifest.id + '] 加载失败（已自动停用，不影响其他插件）', err);
        }
        return entry;
    }

        return { loadOne };
    };
})();

// ===== 原 mods-enable.js =====
/* 插件启用 / 停用：前置拉起、依赖方闸门、失败重试与贡献项挂回。 */
(function () {
    'use strict';

    window.ElainaModsEnable = function (deps) {
        const getRegistry = deps.getRegistry;
        const findByKey = deps.findByKey;
        const dependentsOf = deps.dependentsOf;
        const dependentNames = deps.dependentNames;
        const refusalMessage = deps.refusalMessage;
        const isModEnabled = deps.isModEnabled;
        const setModEnabled = deps.setModEnabled;
        const clearModFailure = deps.clearModFailure;
        const deactivateContributions = deps.deactivateContributions;
        const activateContributions = deps.activateContributions;
        const emit = deps.emit;
        const lastModScriptUrl = deps.lastModScriptUrl;
        const loadedScripts = deps.loadedScripts;
        const loadOne = deps.loadOne;
        const autoDisableBroken = deps.autoDisableBroken;
        const guardModAsync = deps.guardModAsync;
    /* 逐个拉起 manifest.after 的前置（递归；visiting 挡成环），返回拉不起来的清单供调用方拒绝启动。 */
    async function ensurePrerequisites(entry, visiting) {
        const lack = [];
        const after = Array.isArray(entry.manifest.after) ? entry.manifest.after : [];
        for (const d of after) {
            if (!d || typeof d !== 'string') continue;
            const depEntry = findByKey(d);
            if (!depEntry) {
                lack.push({ id: d, reason: '未安装', fixable: false });
                continue;
            }
            if (visiting.has(depEntry.manifest.id)) continue;    // 环：另一条链正在处理它
            visiting.add(depEntry.manifest.id);
            const ready = depEntry.state === 'ready'
                && isModEnabled(depEntry.manifest.id, depEntry.manifest);
            if (!ready) {
                await setEnabled(depEntry.manifest.id, true, visiting);
                const fresh = getRegistry().get(depEntry.manifest.id);
                if (!fresh || fresh.state !== 'ready') {
                    lack.push({
                        id: d,
                        reason: fresh && fresh.state === 'error' ? '加载失败'
                            : (fresh && fresh.state === 'blocked' ? '自身前置不可用' : '不可用'),
                        fixable: false,
                    });
                }
            }
            visiting.delete(depEntry.manifest.id);
        }
        return lack;
    }

    /* 运行时启用 / 停用：停用只收回注册项，不卸载脚本（彻底卸载需整页刷新）。
       启用的两种情形（从未注入 → 现场加载；已初始化成功 → 只挂回注册项）见函数内各分支。 */
    async function setEnabled(id, on, visiting) {
        const entry = getRegistry().get(id);
        if (!entry) return false;

        if (!on) {
            // 有正在运行的依赖方即拒绝停用（连带关会动到用户没碰的插件）；
            // 判定放在写开关之前，拒绝时存储与状态都不改
            const using = dependentsOf(id);
            if (using.length) {
                const names = dependentNames(using);
                console.error('[Mod:' + id + '] 拒绝停用：' + names
                    + ' 正在使用这个插件。如需关闭，请先关闭 ' + names + '。');
                return false;
            }
        }

        if (on) {
            // 启用前拉起前置（递归）；拉不起来即拒绝启动：开关拨回关、原因写在条目上。
            // 不"照常启动让它自己降级"：那会得到"功能都在、人物没有"的半残界面且无提示
            const lack = await ensurePrerequisites(entry, visiting || new Set([id]));
            if (lack.length) {
                setModEnabled(id, false);
                entry.state = 'blocked';
                entry.missingDeps = lack;
                entry.autoDisabled = false;
                entry.error = refusalMessage(lack);
                // 拒绝启动不是加载失败：清掉失败记录，免得卡片顶出过期说法
                clearModFailure(id);
                deactivateContributions(id);
                console.error('[Mod:' + id + '] ' + entry.error);
                emit('mod-changed', { id, enabled: false });
                return false;
            }
        }

        setModEnabled(id, on);

        if (on) {
            // 上次是否**初始化失败**决定走哪条路：失败 → 清掉已注入记录并重新走初始化
            // （工厂没跑完，注册项已被 autoDisableBroken 收回，强行挂回等于贴上半成品）；
            // 正常停用后重启用 → 只 activateContributions 挂回注册项，**绝不重跑工厂**
            const wasFailed = entry.state === 'error' || entry.autoDisabled === true;
            // 手动打开=再试一次：先清掉失败记录（本次若又失败会重新写一条）
            clearModFailure(id);
            entry.autoDisabled = false;
            if (entry.state === 'error') { entry.state = 'pending'; entry.error = null; }
            // 判据用"入口脚本是否已注入"，不用 api 是否为空（无 register() 的 mod 加载完 api 就是 null），
            // 也不重复注入脚本（<script> 会被再插一遍、初始化跑两次）；与 loadOne 共用同一个 lastModScriptUrl
            const src = lastModScriptUrl(entry.manifest);
            const neverLoaded = !src || !loadedScripts.has(src);
            if (neverLoaded || wasFailed) {
                // 失败重试必须清掉"已注入"记录，否则 loadOne 会跳过注入，而重跑工厂需要 register() 重新登记
                if (wasFailed && src) loadedScripts.delete(src);
                try {
                    await loadOne(entry.manifest);
                } catch (e) {
                    // loadOne 内部已经做了失败隔离，这里兜住它自己抛出的意外
                    const fresh = getRegistry().get(id);
                    if (fresh) {
                        fresh.state = 'error';
                        fresh.error = String((e && e.message) || e);
                        autoDisableBroken(id, fresh);
                    }
                }
            } else {
                // 初始化成功过、只是被关掉：用保留的 spec 把宿主侧注册项挂回去，
                // 不重跑工厂（跑第二遍会得到两份界面/两组定时器）；此路径能执行即 wasFailed 为 false
                activateContributions(id);
                if (typeof entry.api?.setEnabled === 'function') {
                    // 插件自己的开关回调也走统一边界：它抛错不该影响宿主的状态推进。
                    guardModAsync(id, '插件 setEnabled(true) 回调', () => entry.api.setEnabled(true));
                }
                entry.state = 'ready';
            }
            // loadOne 会往 registry 塞**新** entry，必须重新取一次（不能继续用上面那个引用）。
            // 状态只能由加载结果决定：pending 视为没有结论，保守判失败并停用；
            // 在这里按"非 error 就 ready"处理会让坏插件点几次就"启动成功"而功能仍坏
            const fresh = getRegistry().get(id);
            if (fresh && fresh.state === 'pending') {
                // loadOne 没有把它推进到任何终态（异常路径没覆盖到）：保守当成失败
                fresh.state = 'error';
                fresh.error = fresh.error || '启用过程中没有拿到明确的加载结果';
                autoDisableBroken(id, fresh);
            }
        } else {
            if (typeof entry.api?.setEnabled === 'function') {
                guardModAsync(id, '插件 setEnabled(false) 回调', () => entry.api.setEnabled(false));
            }
            deactivateContributions(id);
            entry.state = 'disabled';
        }

        emit('mod-changed', { id, enabled: on });
        return true;
    }

        return { ensurePrerequisites, setEnabled };
    };
})();

// ===== 原 mods-load.js =====
/* 插件发现与批量加载：discover / loadAll —— 清单读取、依赖排序与逐插件加载的编排；注入与初始化在下面的 loadOne（原 mods-load-one.js）。 */
(function () {
    'use strict';

    window.ElainaModsLoad = function (deps) {
        const awaitNativeModRoot = deps.awaitNativeModRoot;
        const getModRoot = deps.getModRoot;
        const sortByDependency = deps.sortByDependency;
        const pullUpPrerequisites = deps.pullUpPrerequisites;
        const findMissingDeps = deps.findMissingDeps;
        const loadOne = deps.loadOne;
        const logLoadSummary = deps.logLoadSummary;
        const getRegistry = deps.getRegistry;
        const autoDisableBroken = deps.autoDisableBroken;
        const emit = typeof deps.emit === 'function' ? deps.emit : () => {};
    /** 发现所有插件：浏览器里没法列目录，所以约定 `mods/index.json` 是插件清单数组（构建/手工维护）。
     *  安卓 APK 上没有静态服务，原生模式改走字面量 `/api/plugins`（core.js 的拦截器精确匹配这个串）。 */
    async function discover() {
        try {
            const res = await fetch(window.__nativeModBase
                ? '/api/plugins'
                : (getModRoot() + 'index.json'), { cache: 'no-store' });
            if (!res.ok) return [];
            const data = await res.json();
            // 兼容两种写法：数组，或 { plugins: [...] }（后者便于写注释字段）
            const list = Array.isArray(data) ? data : (data && Array.isArray(data.plugins) ? data.plugins : []);
            return list.filter((m) => m && typeof m.id === 'string' && m.id);
        } catch (e) {
            // 没有插件目录是**正常情况**（用户全删了），不该报错打扰
            return [];
        }
    }

    async function loadAll() {
        // 原生模式：先等插件根就绪（幂等，本函数入口不止 boot 一处，多设备同步也会再调）。
        //   不等的话首次加载会用桌面根 /mods/ 去拼 URL，APK 上全部 404。
        await awaitNativeModRoot();
        // 先打一条总览日志（console.log，会被前端日志转发带到启动窗口）：
        // "没有 mod 日志"既可能是成功、也可能是插件系统压根没跑 / 清单读不到，两者在启动窗口里长得一样。
        const manifests = await discover();
        console.log('[Mod] 【插件系统】（提供界面扩展与功能增强）开始加载 —— '
            + '清单里发现 ' + manifests.length + ' 个插件'
            + (manifests.length ? '：' + manifests.map((m) => m.name || m.id).join('、') : ''));
        if (!manifests.length) {
            // 清单为空 = 没装任何插件，或 index.json 取不到。后者要能看出来。
            const D0 = window.ElainaDiag;
            console.warn('[Mod] ' + (D0 ? D0.problem({
                what: '没有发现任何插件',
                where: '/mods/index.json',
                why: '两种可能：① 你还没装插件（这是正常的，程序本体的文字聊天不受影响）；'
                    + '② 清单文件读不到（服务端没起来或返回了错误）。',
                how: '想加功能就到「设置 → 插件」上传扩展包；'
                    + '若你确信装过插件，请确认服务端窗口还开着，然后刷新页面。',
            }) : '插件清单为空 —— 没安装任何插件，或 /mods/index.json 读取失败'));
            return [];
        }

        // 已启用的插件先把前置带上（为什么在这里做：见 pullUpPrerequisites 的说明），
        //   再算"还缺什么" —— 拉得起来的不算缺。
        pullUpPrerequisites(manifests);

        // 先查不可用的前置插件 —— 这类插件会被**拒绝加载**（不是警告后照跑）。
        //   判定同时看"装没装"与"启用没启用"，并认清单 id / 目录名 / 注册名三种键。
        const missing = findMissingDeps(manifests);
        for (const [id, lack] of missing) {
            const D1 = window.ElainaDiag;
            const detail = lack.map((d) => '「' + d.id + '」' + d.reason).join('、');
            console.error('[Mod] ' + (D1 ? D1.problem({
                what: '插件「' + id + '」的前置插件不可用，它不会被加载',
                where: 'mods/',
                why: '它依赖 ' + detail,
                how: lack.some((d) => d.reason === '未启用')
                    ? '到「设置 → 插件」把那个前置插件的开关打开，然后刷新页面。'
                    : '先安装缺失的前置插件（见 Releases 的扩展包），再刷新页面。',
            }) : '插件「' + id + '」无法加载 —— 它依赖的前置插件不可用：' + detail));
        }

        let ordered;
        try {
            ordered = sortByDependency(manifests);
        } catch (err) {
            // 依赖成环：报错但不要全崩 —— 退化成"按声明顺序加载"
            console.error('[Mod] ' + err.message + '，退化为按声明顺序加载');
            ordered = manifests;
        }

        const results = [];
        // 顺序加载（不是并发）：插件之间可能有依赖，且顺序加载让失败定位更容易
        for (const m of ordered) {
            const lack = missing.get(m.id) || [];
            // 逐插件兜底：一个插件出事绝不能带崩整轮加载 —— loadOne 内部只包住了插件自己的代码，
            // 它前半段（读 getRegistry()、处理依赖结论）不在那个 try 里，这里再兜一层。
            let entry;
            try {
                entry = await loadOne(m, lack);
            } catch (e) {
                const prev = getRegistry().get(m.id);
                entry = prev || { manifest: m, state: 'error', error: null, api: null };
                entry.state = 'error';
                entry.error = '加载过程中出现未预期的错误：' + String((e && e.message) || e);
                getRegistry().set(m.id, entry);
                // 与 loadOne 的失败路径一致：坏了就停用，别留在"半启用"状态
                autoDisableBroken(m.id, entry);
                console.error('[Mod:' + m.id + '] 加载时抛出异常（已隔离并停用，其余插件继续加载）', e);
            }
            if (!entry) entry = { manifest: m, state: 'error', error: '加载流程没有返回结果', api: null };
            // 不可用的前置也记到条目上，供设置界面显示（loadOne 已在 error 里写了原因）
            if (lack.length) entry.missingDeps = lack;
            results.push(entry);
        }

        logLoadSummary(results);
        emit('mods-loaded', { count: results.length });
        return results;
    }

        return { discover, loadAll };
    };
})();
