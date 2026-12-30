/* 插件系统工具层：路径 / 超时、依赖图与提示文案、加载摘要、宿主能力分组（纯函数与静态表）。
 * 原 mods-paths.js、mods-graph.js、mods-summary.js、mods-capabilities.js 合并而来：它们原本是"一个函数一个文件"的细碎拆分，
 * 互相之间靠 window.* 与 deps 注入连接，拆开只增加样板、不增加隔离。合并后按层维护。 */

// ===== 原 mods-paths.js =====
/* 插件系统 —— 路径与超时工具（纯函数）：目录名编码、manifest 相对路径校验、最后脚本 URL、超时包裹；MOD_ROOT 由 mods.js 注入。 */
(function () {
    'use strict';

    window.ElainaModsPaths = function (deps) {
        const getModRoot = deps && deps.getModRoot ? deps.getModRoot : () => '/mods/';

    /* 插件在磁盘上的实际目录名（URL 编码后可直接拼进 URL）。id 是身份、目录名是它落在磁盘的哪个文件夹
     * （如目录 `elaina-avatar-1.0.0`、id `elaina-avatar`），按 id 拼会全部 404；不 encodeURIComponent 会与 loadedScripts 里的原串对不上。 */
    function modDir(manifest) {
        const d = manifest && typeof manifest.dir === 'string' ? manifest.dir.trim() : '';
        const raw = d || (manifest && manifest.id) || '';
        // 逐段编码：整串 encodeURIComponent 会把路径分隔符也编掉；dir 通常是单层，仍按 '/' 分段以兼容子路径写法
        return String(raw).split('/').map(encodeURIComponent).join('/');
    }

    /** 给一段第三方初始化代码加超时：永不 resolve 的插件不能把整轮加载挂住。 */
    function withTimeout(promise, ms, message) {
        let timer = null;
        return Promise.race([
            Promise.resolve(promise),
            new Promise((_, reject) => {
                timer = setTimeout(() => reject(new Error(message)), ms);
            }),
        ]).finally(() => { if (timer) clearTimeout(timer); });
    }

    /* 解析插件清单里的相对路径。**必须校验**：manifest 是插件作者写的，而 `<script src>` 接受 `//evil.example/x.js`
     * 这类协议相对地址 —— 不拦的话一份清单就能把任意站点的代码拉进页面执行；越界与绝对路径同样拒绝，不合法返回 null。 */
    function resolveModAsset(manifest, rel, kind) {
        const raw = String(rel == null ? '' : rel).trim();
        const base = getModRoot() + modDir(manifest) + '/';
        if (!raw) return base;
        const hashIdx = raw.search(/[?#]/);
        const pathPart = hashIdx >= 0 ? raw.slice(0, hashIdx) : raw;
        const suffix = hashIdx >= 0 ? raw.slice(hashIdx) : '';
        const unix = pathPart.replace(/\\/g, '/');
        if (/^[A-Za-z][A-Za-z0-9+.-]*:/.test(unix) || unix.startsWith('//')) {
            console.error('[Mod:' + manifest.id + '] ' + kind + ' 不能指向外部地址，已拒绝：' + raw);
            return null;
        }
        if (unix.startsWith('/')) {
            if (unix.startsWith(base)) return unix + suffix;
            console.error('[Mod:' + manifest.id + '] ' + kind + ' 必须是本插件目录内的相对路径，已拒绝：' + raw);
            return null;
        }
        const parts = unix.split('/').filter((p) => p && p !== '.');
        if (!parts.length || parts.some((p) => p === '..')) {
            console.error('[Mod:' + manifest.id + '] ' + kind + ' 路径越界或为空，已拒绝：' + raw);
            return null;
        }
        return base + parts.join('/') + suffix;
    }

    /* 某个插件最后一个被注入脚本的 URL —— "脚本是否已注入过"的判据。必须与 loadOne 用同一个 resolveModAsset：
     * 两处各拼一次时，只要 `./x.js` 这类写法被一边归一化、另一边没有，判据就会永远为假、每次启用都重复注入脚本。 */
    function lastModScriptUrl(manifest) {
        const entrySrc = manifest.entry || 'index.js';
        const extra = (Array.isArray(manifest.scripts) ? manifest.scripts : [])
            .filter((s) => typeof s === 'string' && s && s !== entrySrc);
        const last = extra.length ? extra[extra.length - 1] : entrySrc;
        return resolveModAsset(manifest, last, 'scripts');
    }

        return { modDir, withTimeout, resolveModAsset, lastModScriptUrl };
    };
})();

// ===== 原 mods-graph.js =====
/* 插件系统 —— 依赖图与提示文案（纯函数）：拓扑排序、依赖缺失说明、拒绝文案、依赖方名单；不持有 registry 状态。 */
(function () {
    'use strict';

    /** 拓扑排序：尊重 manifest.after；检测环形依赖 */
    function sortByDependency(manifests) {
        const byId = new Map(manifests.map((m) => [m.id, m]));
        const out = [];
        const mark = new Map();   // id -> 1=访问中 2=已完成

        function visit(m, chain) {
            const st = mark.get(m.id);
            if (st === 2) return;
            if (st === 1) {
                throw new Error('插件依赖成环：' + chain.concat(m.id).join(' → '));
            }
            mark.set(m.id, 1);
            for (const dep of (Array.isArray(m.after) ? m.after : [])) {
                const d = byId.get(dep);
                if (d) visit(d, chain.concat(m.id));
            }
            mark.set(m.id, 2);
            out.push(m);
        }

        for (const m of manifests) visit(m, []);
        return out;
    }

    /* 把"前置为什么不可用"翻译成每条一句话（原因 + 可执行的下一步）。loadAll 的拒绝加载与 setEnabled 的拒绝启动
     * **共用**这一份 —— 两个入口各写一份必然漂移，用户在不同地方会看到两种说法。 */
    function describeMissingDeps(missingDeps) {
        return (Array.isArray(missingDeps) ? missingDeps : []).map((d) => {
            const what = '前置插件「' + d.id + '」' + d.reason;
            if (d.reason === '未启用') {
                return what + ' —— 到「设置 → 插件」里把它的开关打开';
            }
            if (d.reason === '未安装') {
                return what + ' —— 需要先安装它（见 Releases 的扩展包）';
            }
            if (d.reason === '插件系统总开关已关闭') {
                return what + ' —— 到「设置 → 插件」打开「启用插件系统」并刷新页面';
            }
            if (d.reason === '加载失败') {
                return what + ' —— 先把它修好（它自己的卡片上写着失败原因），再回来打开本插件';
            }
            if (d.reason === '自身前置不可用') {
                return what + ' —— 先把它的前置补齐，再回来打开本插件';
            }
            return what + ' —— 请先修好那个插件';
        }).join('；');
    }

    /** 拒绝加载 / 拒绝启动时的完整说明（措辞与 describeMissingDeps 同源） */
    function refusalMessage(missingDeps) {
        return '已拒绝加载：' + describeMissingDeps(missingDeps)
            + '。（缺了前置就启动，功能只会是残缺的，所以这里直接拒绝而不是带病运行。）';
    }

    /** 依赖方名单拼成「A」「B」这样的可读串（日志与弹窗共用一份措辞） */
    function dependentNames(using) {
        return (using || []).map((d) => '「' + (d.name || d.id) + '」').join('、');
    }

    window.ElainaModsGraph = { sortByDependency, describeMissingDeps, refusalMessage, dependentNames };
})();

// ===== 原 mods-summary.js =====
/* 插件加载结果摘要：STATE_LABEL 与 logLoadSummary —— 把 loadAll 的结果打印成可读摘要。 */
'use strict';

    const STATE_LABEL = {
        ready: '已加载',
        disabled: '已关闭（未启用）',
        blocked: '已拒绝加载（前置插件不可用）',
        error: '加载失败',
        pending: '加载中',
    };

    /* 打印加载结果汇总：先自报家门、先给结论，每个有问题的插件给"名字 + 中文状态 + 原因 + 下一步该做什么"，
     * 全部正常时明确说一句（"什么都没有"与"一切正常"视觉上无法区分）；格式走 window.ElainaDiag（与 server/diagnostics.mjs 同一套）。 */
    function logLoadSummary(results) {
        const total = results.length;
        const ready = results.filter((e) => e.state === 'ready');
        const disabled = results.filter((e) => e.state === 'disabled');
        const broken = results.filter((e) => e.state !== 'ready' && e.state !== 'disabled');

        // 插件的中文名（显示名优先，id 附在后面备查）
        const nm = (e) => {
            const name = e.manifest.name || e.manifest.id;
            return name === e.manifest.id ? name : name + '（' + e.manifest.id + '）';
        };

        const D = window.ElainaDiag;
        if (!D) {
            console.log('[Mod] 插件加载完成：共 ' + total + ' 个，可用 ' + ready.length + ' 个'
                + (disabled.length ? '，未启用 ' + disabled.length + ' 个' : '')
                + (broken.length ? '，有问题 ' + broken.length + ' 个' : '') + '。');
            if (ready.length) console.log('[Mod]   ✔ 可用：' + ready.map(nm).join('、'));
            if (disabled.length) {
                console.log('[Mod]   ○ 未启用（这是正常的，插件默认关闭）：' + disabled.map(nm).join('、')
                    + '\n        如需使用，到「设置 → 插件」打开对应开关。');
            }
            for (const e of broken) {
                console.error('[Mod]   ✘ ' + nm(e) + '：' + (STATE_LABEL[e.state] || e.state));
                if (e.error) console.error('[Mod]     ' + e.error);
            }
            if (!broken.length && !disabled.length) console.log('[Mod]   全部正常。');
            return;
        }

        console.log('[Mod] ' + D.checklist([{
            state: broken.length ? 'bad' : 'ok',
            label: '插件加载完成：共 ' + total + ' 个，可用 ' + ready.length + ' 个'
                + (disabled.length ? '，未启用 ' + disabled.length + ' 个' : '')
                + (broken.length ? '，有问题 ' + broken.length + ' 个' : ''),
            hint: total ? '插件由 mods/ 下的扩展包提供，可在「设置 → 插件」里开关。' : undefined,
        }], '插件系统'));

        if (ready.length) {
            console.log('[Mod] ' + D.checklist([
                { state: 'ok', label: '正常工作：' + ready.map(nm).join('、') },
            ]));
        }

        // 未启用的单独成段：默认关闭是设计如此，不该和故障混在一起报警 ——
        //   否则用户会对警告脱敏，真正的问题反而被忽略。
        if (disabled.length) {
            console.log('[Mod] ' + D.checklist([
                {
                    state: 'note',
                    label: '未启用（这是正常的，插件默认关闭）：' + disabled.map(nm).join('、'),
                    hint: '如需使用，到「设置 → 插件」打开对应开关，然后刷新页面。',
                },
            ]));
        }

        for (const e of broken) {
            const label = STATE_LABEL[e.state] || e.state;
            const dep = (e.missingDeps || []).map((d) => d.id + '（' + d.reason + '）').join('、');
            console.error('[Mod] ' + D.problem({
                what: '插件「' + nm(e) + '」' + label,
                where: 'mods/' + (e.manifest.dir || e.manifest.id) + '/',
                why: e.error || (dep ? '它依赖的前置插件不可用：' + dep : '加载过程中出错'),
                how: e.state === 'blocked'
                    ? '先修好它依赖的前置插件（见上面的原因），再刷新页面。'
                    : '把这条日志（含上面的原因）整份复制出来，就是排查依据。',
            }));
        }
        if (broken.length) {
            console.error('[Mod] ' + D.summary(
                broken.map((e) => nm(e) + '：' + (STATE_LABEL[e.state] || e.state)),
                { after: '以上插件不会生效。按上面每条给出的方法处理后，刷新页面重试。' },
            ));
        } else {
            console.log('[Mod] ' + D.summary([], {
                notes: disabled.length
                    ? ['上面列出的「未启用」是正常状态，需要时到「设置 → 插件」开启即可。']
                    : ['所有插件都已正常工作。'],
            }));
        }
    }

// ===== 原 mods-capabilities.js =====
/* 宿主能力白名单与 API 分组：HOST_CAPABILITIES / HOST_API_GROUPS / declaredApiGroups（host() 由 mods.js 在调用时提供）。 */
'use strict';

    const HOST_CAPABILITIES = {
        sendUserMessage: () => typeof host().sendUserMessage === 'function',
        refreshAutoConversationTitle: () => typeof host().refreshAutoConversationTitle === 'function',
        /** 能渲染 Markdown / LaTeX */
        renderText: () => typeof host().renderMessageText === 'function',
        dialogs: () => typeof host().showCustomAlert === 'function',
        theme: () => Boolean(host().theme),
        achievements: () => Boolean(host().achievements),
        /** 有桌面壳桥（WebView2 宿主）：开原生透明置顶窗的能力，纯浏览器为 false。
         *  ElainaHost 暴露的键名是 shellBridge（不是 desktopWindow），探错键会恒为 false，
         *  插件据此会误判「宿主不支持」而关掉自己的入口。 */
        desktopWindow: () => Boolean(host().shellBridge),
        /** 能打开宿主设置面板（ElainaHost 暴露的键名是 openAppSettings） */
        appUi: () => typeof host().openAppSettings === 'function',
        /** 能注册 Agent 工具（桥 + 工具注册表都在） */
        agentTools: () => Boolean(host().agentTools),
        conversations: () => Boolean(host().state),
        /** 有语音合成能力（TTS 是否已配 Key 另说） */
        speech: () => Boolean(host().speech),
        /** 有语音输入能力（ASR 是否已配 Key 另说） */
        dictation: () => Boolean(host().dictation),
        /** 有主动消息生成与落盘能力（桌宠 / 定时提醒） */
        proactiveMessage: () => Boolean(host().proactiveMessage),
        /** 有本机服务端（openFolder 之类的能力才可能成功） */
        localServer: () => {
            try {
                return typeof location !== 'undefined'
                    && /^(127\.0\.0\.1|localhost|\[::1\])$/.test(String(location.hostname || ''));
            } catch (e) { return false; }
        },
    };

    /* host API 成员分组：每组要插件在 manifest 里**声明**才拿得到，不声明的组对应成员根本不在 `host` 上（undefined 而非空函数）。
     * `core` 永远给（插件能干活的最小集合）；分组而不是全给：一次给 20 多个成员，插件随手就会用上"很重的"那几个。 */
    const HOST_API_GROUPS = {
        core: [],
        theme: ['theme'],
        achievements: ['unlock'],
        dragSort: ['dragSort'],
        openFolder: ['openFolder'],
        desktopWindow: ['desktopWindow'],
        appUi: ['openAppSettings'],
        agentTools: ['agentTools'],
    };

    /* 读某个插件声明的 host API 能力组：声明位置是 manifest 的 `capabilities`（数组，与 server.capabilities 同名但各管一半），
     * 缺省 = 只给 core；未知组名**明确报出来**并忽略 —— 静默忽略会让插件作者以为申请到了，运行到那步才发现是 undefined。 */
    function declaredApiGroups(manifest, log) {
        const raw = manifest && manifest.capabilities;
        const out = new Set(['core']);
        if (raw === undefined || raw === null) return out;
        if (!Array.isArray(raw)) {
            log('error', 'manifest 的 capabilities 必须是字符串数组（可用：'
                + Object.keys(HOST_API_GROUPS).join('、') + '），本次按「只给 core」处理');
            return out;
        }
        for (const item of raw) {
            const g = String(item || '').trim();
            if (!g) continue;
            if (!Object.prototype.hasOwnProperty.call(HOST_API_GROUPS, g)) {
                log('warn', 'manifest 的 capabilities 里有未知组「' + g + '」（可用：'
                    + Object.keys(HOST_API_GROUPS).join('、') + '），已忽略');
                continue;
            }
            out.add(g);
        }
        return out;
    }
