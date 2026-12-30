/* 插件宿主接口：host.storage 持久化、core host API、可选能力组、宿主桥（懒加载 + 依赖注入）。
 * 原 mods-storage.js、mods-host-core.js、mods-host-extras.js、mods-host.js 合并而来：它们原本是"一个函数一个文件"的细碎拆分，
 * 互相之间靠 window.* 与 deps 注入连接，拆开只增加样板、不增加隔离。合并后按层维护。 */

// ===== 原 mods-storage.js =====
/* 插件系统 —— 持久化（host.storage）：Store 键读写、按插件 id 分区、上限保护、localStorage 偏好的导入（migrateLegacyModStorage）。 */
(function () {
    'use strict';

    window.createModsStorage = function (Store) {
        const store = Store || { getItem: () => null, setItem() {} };

    // 存在宿主的一个 Store 键里按插件 id 分区：插件要跨重启记住状态，却拿不到宿主的 Store 内部键，
    // 自己写 localStorage 又进不了 data/（不跨设备、不进备份）；这个键必须列在 store.js 的 DATA_KEYS 白名单里，否则刷新即丢。
    const MOD_STORAGE_KEY = 'elaina_mod_storage';
    /** 单个插件的私有存储上限（按它自己那一片算）：防止一个失控插件撑爆共享键 */
    const MOD_STORAGE_MAX_BYTES = 1024 * 1024;

    function readModStorage() {
        try {
            const raw = Store.getItem(MOD_STORAGE_KEY);
            const o = raw ? JSON.parse(raw) : null;
            return (o && typeof o === 'object' && !Array.isArray(o)) ? o : {};
        } catch (e) { return {}; }
    }
    function writeModStorage(all) {
        try { Store.setItem(MOD_STORAGE_KEY, JSON.stringify(all)); } catch (e) { /* 忽略 */ }
    }
    /** 造一块"带插件命名空间"的存储（值须 JSON 可序列化；读回来是原值） */
    function createModStorage(modId) {
        const mine = () => {
            const v = readModStorage()[modId];
            return (v && typeof v === 'object' && !Array.isArray(v)) ? v : {};
        };
        return {
            get(key, fallback) {
                const o = mine();
                return Object.prototype.hasOwnProperty.call(o, String(key))
                    ? o[String(key)]
                    : (fallback === undefined ? null : fallback);
            },
            set(key, value) {
                const all = readModStorage();
                const cur = (all[modId] && typeof all[modId] === 'object' && !Array.isArray(all[modId])) ? all[modId] : {};
                cur[String(key)] = value;
                // 上限保护（按**本插件**的那一片算，不牵连别的插件）：整块存储落在一个 Store 键里、还要跨设备同步，
                //   一个失控插件（循环里 append）能把它撑到几十 MB，之后每次保存/同步都变慢而用户看不出是谁干的；超限直接拒绝并说清
                let size = 0;
                try { size = JSON.stringify(cur).length; } catch (e) { size = 0; }
                if (size > MOD_STORAGE_MAX_BYTES) {
                    throw new Error('本插件的 host.storage 超过上限（' + Math.round(MOD_STORAGE_MAX_BYTES / 1024)
                        + ' KB），本次写入被拒绝。请清理不再需要的数据。');
                }
                all[modId] = cur;
                writeModStorage(all);
                return value;
            },
            remove(key) {
                const all = readModStorage();
                const cur = (all[modId] && typeof all[modId] === 'object' && !Array.isArray(all[modId])) ? all[modId] : {};
                delete cur[String(key)];
                all[modId] = cur;
                writeModStorage(all);
            },
            keys() { return Object.keys(mine()); },
            all() { return { ...mine() }; },
        };
    }

    /* 把插件在浏览器 localStorage 里的偏好一次性导入 host.storage：只认已知的插件前缀，绝不碰宿主的设置/密钥键；
     * 目标键已存在时保留新值，这样重复启动不会把用户后来改过的设置覆盖回去。 */
    const LEGACY_MOD_STORAGE = [
        { prefix: 'elaina_pet_', modId: 'pet', stripPrefix: true },
        { prefix: 'elaina_galgame_', modId: 'galgame', stripPrefix: true },
        { prefix: 'galgame.live2d.', modId: 'galgame', stripPrefix: false },
        { prefix: 'live2d.', modId: 'galgame', stripPrefix: false },
    ];
    /* 把宿主独立键里的学习记录与自动学习配置搬进插件存储：插件只能读 host.storage 的分区，
     * 不搬的话已有记录在插件里看不到。目标分区已有记录时不覆盖（用户可能已经在新插件里学过东西）。 */
    function migrateLegacyBiliLearning(all) {
        const bucket = (all['bili-learning'] && typeof all['bili-learning'] === 'object' && !Array.isArray(all['bili-learning']))
            ? all['bili-learning'] : null;
        if (bucket && bucket.learnings !== undefined) return false;
        const read = (key) => {
            try { return Store.getItem(key); } catch (e) { return null; }
        };
        const rawLessons = read('elaina_bili_learnings');
        if (!rawLessons) return false;
        let learnings;
        try { learnings = JSON.parse(rawLessons); } catch (e) { return false; }
        if (!Array.isArray(learnings)) return false;
        const target = bucket || (all['bili-learning'] = {});
        target.learnings = learnings;
        const autoEnabled = read('elaina_bili_auto_enabled');
        if (autoEnabled !== null) target.autoEnabled = autoEnabled !== '0';
        const interval = Number(read('elaina_bili_auto_interval'));
        if (interval) target.autoInterval = interval;
        const topics = read('elaina_bili_auto_topics');
        if (topics !== null) target.autoTopics = String(topics);
        const last = Number(read('elaina_bili_auto_last'));
        if (last) target.autoLast = last;
        return true;
    }

    function migrateLegacyModStorage() {
        const all = readModStorage();
        let changed = migrateLegacyBiliLearning(all);
        let ls = null;
        try { ls = window.localStorage; } catch (e) { ls = null; }
        if (ls) {
            for (const rule of LEGACY_MOD_STORAGE) {
                let bucket = all[rule.modId];
                if (!bucket || typeof bucket !== 'object' || Array.isArray(bucket)) bucket = all[rule.modId] = {};
                for (let i = 0; i < ls.length; i++) {
                    const key = ls.key(i);
                    if (!key || key.indexOf(rule.prefix) !== 0) continue;
                    const target = rule.stripPrefix ? key.slice(rule.prefix.length) : key;
                    if (!target || Object.prototype.hasOwnProperty.call(bucket, target)) continue;
                    const value = ls.getItem(key);
                    if (value === null) continue;
                    bucket[target] = value;
                    changed = true;
                }
            }
        }
        if (changed) writeModStorage(all);
    }

        return { readModStorage, writeModStorage, createModStorage, migrateLegacyModStorage };
    };
})();

// ===== 原 mods-host-core.js =====
/* 插件系统 —— core host API：core 组永远下发的基础能力（存储 / 插槽 / 事件 / 语音 / 提示词等）。 */
(function () {
    'use strict';

    window.ElainaModsHostCore = function (deps) {
        const {
            host, resolveModAsset, modDir, getModRoot, registerService,
            openModSettings, hasModSettings, createModStorage, registerSlot, slotImpls,
            injectStyleLink, promptHintText, promptHints, ensurePromptHintContribution,
            guardModAsync, bus, isAppReady, addContribution, dispatch,
            HOST_CAPABILITIES, guardMod, getAppReadyDetail,
        } = deps || {};

    function coreHostApi({ manifest, name, log, groups, lifecycle }) {
        return {
            id: name,
            manifestId: manifest.id,
            /** 插件自己的版本（兼容字段，新代码请用 pluginVersion） */
            version: manifest.version || '0.0.0',
            /** 插件自己的版本（与 hostVersion 分开，避免把两者混用） */
            pluginVersion: manifest.version || '0.0.0',
            /** 宿主契约版本（core.js 的 ElainaHost.version），插件据此做能力判断 */
            hostVersion: String(host().version || ''),
            /* 宿主停用/卸载这个插件时触发：长任务（轮询、下载）应监听它并退出；
             * 用户只是临时关掉再打开时**不会**触发（同一个 api 要能继续用）。 */
            signal: lifecycle ? lifecycle.signal : undefined,

            /* 注册一个插件服务，供宿主或其它插件按名字取用。返回取消函数，
             * 停用/卸载时宿主会自动摘掉（不必手动调）。 */
            service(serviceName, api) {
                return registerService(manifest.id, serviceName, api);
            },

            /* 取本插件资源的 URL 基址（结尾带 /）。插件**声明的 id** 与它**实际被安装成**的目录名可能不一致，
             * 自己拼 '/mods/<名字>/…' 会全部 404；这里用的是磁盘上真实的 manifest.dir。 */
            assetUrl(rel) {
                const url = resolveModAsset(manifest, rel, 'assetUrl');
                return url == null ? '' : url;
            },
            /** 本插件资源目录的 URL（结尾带 /），供需要自行拼路径的场合 */
            assetBase() { return getModRoot() + modDir(manifest) + '/'; },

            /* 按**注册名 / 清单 id / 目录名**中的任意一个查找插件（自己拼路径会在改名或 id 不一致时出错）：
             * 返回 { ok, api, url(), … }；找不到或对方不是 ready 时 ok=false 并带上原因。 */
            require(key) {
                try {
                    const found = window.ElainaMods.find(key);
                    if (!found) {
                        return {
                            ok: false,
                            reason: '找不到插件「' + key + '」。请先在「设置 → 插件」里安装并启用它。',
                        };
                    }
                    if (found.state !== 'ready') {
                        return {
                            ok: false,
                            found,
                            reason: '插件「' + key + '」当前状态是 ' + found.state
                                + '，还不能使用' + (found.entry && found.entry.error ? '：' + found.entry.error : '。'),
                        };
                    }
                    const dir = found.dir;
                    const targetManifest = (found.entry && found.entry.manifest) || { id: found.id, dir };
                    const base = getModRoot() + dir.split('/').map(encodeURIComponent).join('/') + '/';
                    return {
                        ok: true,
                        id: found.id,
                        dir,
                        regName: found.regName,
                        api: found.entry ? found.entry.api : null,
                        /** 取该插件的资源 URL（路径由系统按真实目录算，越界/外链一律拒绝） */
                        url: (rel) => {
                            const url = resolveModAsset(targetManifest, rel, 'require().url');
                            return url == null ? '' : url;
                        },
                        base: () => base,
                    };
                } catch (e) {
                    return { ok: false, reason: '查找插件「' + key + '」时出错：' + (e && e.message || e) };
                }
            },

            log: (...a) => log('log', ...a),
            warn: (...a) => log('warn', ...a),
            error: (...a) => log('error', ...a),

            /** 取当前会话；没有则 null */
            getConversation() {
                const st = host().state;
                if (!st) return null;
                const list = st.conversations || [];
                return list.find((c) => c.id === st.currentConversationId) || list[0] || null;
            },
            /** 取会话里的消息数组（引用，插件只读遍历） */
            getMessages() {
                const c = this.getConversation();
                return (c && Array.isArray(c.messages)) ? c.messages : [];
            },
            /** 列出会话摘要（绑定对话选择器用；不带消息正文，避免把整份聊天记录复制给插件） */
            listConversations() {
                const st = host().state;
                const list = (st && Array.isArray(st.conversations)) ? st.conversations : [];
                return list.map((c) => ({
                    id: String(c && c.id || ''),
                    title: String(c && (c.title || c.id) || '未命名对话'),
                    messageCount: (c && Array.isArray(c.messages)) ? c.messages.length : 0,
                    updatedAt: String(c && c.updatedAt || ''),
                })).filter((c) => c.id);
            },
            /** 取指定会话的消息数组（引用，插件只读遍历）；会话不存在返回空数组 */
            getMessagesFor(conversationId) {
                const id = String(conversationId || '');
                if (!id) return [];
                const st = host().state;
                const c = (st && Array.isArray(st.conversations))
                    ? st.conversations.find((x) => x && x.id === id) : null;
                return (c && Array.isArray(c.messages)) ? c.messages : [];
            },
            /** 把主界面切到指定会话（绑定对话的语音输入等宿主链路仍以当前会话为准） */
            activateConversation(conversationId) {
                const id = String(conversationId || '');
                if (!id) return false;
                const H = host();
                const st = H.state;
                const c = (st && Array.isArray(st.conversations))
                    ? st.conversations.find((x) => x && x.id === id) : null;
                if (!c || typeof H.loadConversation !== 'function') return false;
                try { H.loadConversation(id); return true; } catch (e) { return false; }
            },
            /** 当前是否处于某个特殊页面模式（便签/日记），插件据此决定要不要显示 */
            getUiMode() {
                const st = host().state;
                return { notes: !!(st && st.notesMode), diary: !!(st && st.diaryMode) };
            },

            /* 以用户身份发一条消息：复用宿主的 sendUserMessage，与主输入框完全同一条链路
             * （记忆、续跑、停止、语音都自动生效）。必须自己构造消息对象，传字符串会发出**空消息**。 */
            sendUserMessage(text, opts) {
                try {
                    const msg = String(text || '').trim();
                    if (!msg) return false;
                    const H = host();
                    const requestedId = String((opts && opts.conversationId) || '');
                    const st = H.state;
                    const c = requestedId
                        ? ((st && Array.isArray(st.conversations)) ? st.conversations.find((x) => x && x.id === requestedId) : null)
                        : this.getConversation();
                    if (!c || typeof H.sendUserMessage !== 'function' || typeof H.newId !== 'function') return false;

                    const message = {
                        id: H.newId(),
                        role: 'user',
                        text: msg,
                        timestamp: new Date().toLocaleTimeString(),
                    };
                    // 带图消息（opts.imageDataUrl = data:image/jpeg;base64,…）：与主输入框的图片理解
                    // 同一个字段、同一条视觉管线（视觉模型先转述再进对话），插件不用自己懂视觉 API。
                    const image = opts && opts.imageDataUrl;
                    if (typeof image === 'string' && /^data:image\/(?:jpeg|png|webp);base64,[a-z0-9+/=]+$/i.test(image)) {
                        message.imageDataUrl = image;
                    }
                    if (!Array.isArray(c.messages)) c.messages = [];
                    c.messages.push(message);

                    // 给会话起个名（与主输入框走同一个判据）：插件发出的消息同样不该让标题停在"新对话"上
                    try {
                        if (H.refreshAutoConversationTitle && H.refreshAutoConversationTitle(c)) {
                            if (H.renderFolderList) H.renderFolderList();
                            if (H.updateCurrentConversationTitle) H.updateCurrentConversationTitle();
                        }
                    } catch (e) { /* 命名失败不影响发送 */ }
                    // 让界面把新消息画出来（主输入框那条路也会 loadConversation）
                    try {
                        if (H.loadConversation) H.loadConversation(c.id);
                    } catch (e) { /* 忽略 */ }

                    H.sendUserMessage(message, c);
                    return true;
                } catch (e) { log('error', 'sendUserMessage 失败', e); return false; }
            },

            renderText(text) {
                const fn = host().renderMessageText;
                try {
                    if (fn) return fn(text);
                } catch (e) { /* 回落到纯文本 */ }
                // 回落：至少把 HTML 转义掉，避免插件直接把用户内容当 HTML 插进去
                return String(text == null ? '' : text)
                    .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
            },

            /* 让宿主把一段话念出来。用哪个 TTS 供应商、有没有配 Key、要不要日语朗读稿都是宿主设置里的知识，
             * 插件再实现一遍等于把"哪家 API、什么鉴权"复制一份；onEnd 在播完或被取消时都会回调（插件据此收嘴型）。 */
            speak(text, opts) {
                const sp = host().speech;
                if (!sp || typeof sp.speak !== 'function') {
                    throw new Error('宿主没有语音合成能力');
                }
                return sp.speak(text, opts);
            },
            /** 语音是否已配置（供应商 + Key 齐全）。插件据此决定要不要给"朗读"入口 */
            speechConfigured() {
                const sp = host().speech;
                return Boolean(sp && sp.configured);
            },
            stopSpeech() {
                const sp = host().speech;
                if (sp && typeof sp.stop === 'function') return sp.stop();
                return Promise.resolve();
            },

            /* 开麦 / 结束并发送：走宿主那颗麦克风按钮的同一个动作，识别结果与主输入框同一条链路；
             * action 缺省 = 切换（正在听就结束，否则开始）。 */
            dictate(action) {
                const d = host().dictation;
                if (!d) throw new Error('宿主没有语音输入能力');
                if (action === 'start') return d.start();
                if (action === 'stop') return d.stop();
                return d.toggle();
            },
            /** 语音输入是否已配置（供应商 + Key 齐全）。false 时插件不该给入口 */
            dictationConfigured() {
                const d = host().dictation;
                return Boolean(d && d.configured);
            },
            /** 当前语音输入状态：idle / listening / paused / thinking / error */
            dictationState() {
                const d = host().dictation;
                return d ? String(d.state || 'idle') : 'idle';
            },

            /* 主动消息（桌宠 / 定时提醒）：触发提示词不写进对话，用当前角色与最近上下文生成一条回复；
             * 插件判断要不要说出口，说了再经 appendProactiveMessage 落成一条 AI 消息。 */
            async generateProactiveMessage(text, opts) {
                const pm = host().proactiveMessage;
                if (!pm || typeof pm.generate !== 'function') throw new Error('宿主没有主动消息生成能力');
                return pm.generate(text, opts);
            },
            appendProactiveMessage(text, opts) {
                const pm = host().proactiveMessage;
                if (!pm || typeof pm.append !== 'function') return false;
                return pm.append(text, opts);
            },

            /* 弹一个提示框（带标题）。不让插件直接调宿主的**内部实现** window.showCustomAlert
             * （宿主改名或改签名就会悄悄弄坏插件）；没有该能力时回落到原生 alert，不让重要提示消失。 */
            alert(message, title) {
                const text = String(message == null ? '' : message);
                const fn = host().showCustomAlert;
                try {
                    if (fn) return fn(text, title);
                } catch (e) { /* 回落到原生 */ }
                try { window.alert((title ? title + '\n\n' : '') + text); } catch (e) { /* 忽略 */ }
            },

            /** 弹一个确认框，返回 Promise<boolean>。同上：不要直接摸宿主内部。 */
            async confirm(message, title) {
                const text = String(message == null ? '' : message);
                const fn = host().showCustomConfirm;
                try {
                    if (fn) return Boolean(await fn(text, title));
                } catch (e) { /* 回落到原生 */ }
                try { return window.confirm((title ? title + '\n\n' : '') + text); } catch (e) { return false; }
            },

            /* `host.storage`：一块**带插件命名空间**的存储，落宿主 data/（全部插件的存储收在
             * `elaina_mod_storage` 一个键里按 id 分区）。插件拿不到宿主 Store 内部键；停用**不会**清掉数据。 */
            storage: createModStorage(manifest.id),

            /* 往宿主插槽里注册一项（设置分栏 / 顶部按钮都是插槽实例）。返回句柄 `{ el, dispose() }`；
             * **通常不需要自己 dispose** —— 停用/卸载时会被统一回收，只有"插件还在、这一项不要了"时才手动调。 */
            slot(name, spec) { return registerSlot(manifest.id, name, spec, log); },
            /** 宿主当前提供的插槽名（mod 想探测可用扩展点时用） */
            slots() { return [...slotImpls.keys()]; },

            /* 打开**另一个插件**的设置窗（按它的 id）：插件之间常互相引导（"模型在另一个扩展包里管理"），
             * 若各自去摸宿主内部的登记表就等于把实现细节当成插件 API；这里拿得到明确的 false。 */
            openSettings(targetId) { return openModSettings(targetId); },
            /** 目标插件有没有设置窗（插件据此决定要不要显示那颗齿轮/引导） */
            hasSettings(targetId) { return hasModSettings(targetId); },

            /* 注入一份插件自己的样式表（传相对路径即可，由系统按本插件真实目录拼）。外链与越界路径会被拒绝 ——
             * 一份清单/一行插件代码就能把任意站点的 CSS 拉进页面。停用时**真的失效**（disabled=true，启用时恢复）。 */
            injectStyle(href) {
                const url = resolveModAsset(manifest, href, 'injectStyle');
                return url == null ? null : injectStyleLink(manifest, url);
            },

            /* 注册一段"动态 system 提示词"，宿主在每次构造对话消息时调用它（注册表是唯一的耦合点）。
             * 停用时这段提示词会被**摘掉**（文本留着，启用时原样恢复），否则关掉的插件还在影响模型行为。 */
            setPromptHint(text) {
                const t = String(text || '');
                promptHintText.set(manifest.id, t);
                promptHints.set(manifest.id, t);
                ensurePromptHintContribution(manifest.id);
            },
            clearPromptHint() {
                promptHintText.delete(manifest.id);
                promptHints.delete(manifest.id);
            },

            /* 订阅宿主事件，返回取消订阅的函数。停用插件时订阅会被摘掉（回调留着，启用时再接上）——
             * 否则停用的插件仍在后台响应事件；返回的取消函数仍然可用（用于插件自己中途退订）。 */
            on(event, handler) {
                if (typeof handler !== 'function') {
                    log('error', 'host.on 的第二个参数必须是函数，已忽略');
                    return () => {};
                }
                // 包一层再进总线：宿主 emit 时不需要知道某个 mod 会不会抛错，
                //   异步回调的 rejection 也不会漏成 unhandledrejection。
                const wrapped = (detail) => guardModAsync(
                    manifest.id, '事件 ' + event, () => handler(detail));
                const attach = () => {
                    if (!bus.has(event)) bus.set(event, new Set());
                    bus.get(event).add(wrapped);
                    // 'app-ready' 是"一次性、且可能已经发生过"的事件：慢加载的 mod 会永远等不到它，
                    //   所以订阅时若它已经发生过，立刻补调一次
                    if (event === 'app-ready' && isAppReady()) {
                        const detail = typeof getAppReadyDetail === 'function' ? getAppReadyDetail() : {};
                        guardModAsync(manifest.id, 'app-ready 处理', () => handler(detail));
                    }
                };
                const detach = () => {
                    const set = bus.get(event);
                    if (set) set.delete(wrapped);
                };
                addContribution(manifest.id, {
                    activate: attach,
                    deactivate: detach,
                    dispose: detach,
                });
                return detach;
            },
            emit(event, detail) {
                // 与宿主广播走**同一条**分发路径：订阅者已在 host.on 里各自包了隔离，
                //   这里再写一份 try/catch 只会让同一个错误记两遍日志。
                dispatch(event, detail);
            },

            /* `host.has(capability)` —— 宿主**声明的**能力是否可用。参数是一份固定清单（HOST_CAPABILITIES）里的名字，
             * 不是任意全局名：不可用 typeof window[name] 探测，否则插件能探到别的插件的私有全局名；名字写错会明确报出来。 */
            has(capability) {
                const key = String(capability || '');
                if (!Object.prototype.hasOwnProperty.call(HOST_CAPABILITIES, key)) {
                    log('warn', 'host.has 不认识的能力名「' + key + '」，可用：'
                        + Object.keys(HOST_CAPABILITIES).join('、'));
                    return false;
                }
                try { return Boolean(HOST_CAPABILITIES[key]()); } catch (e) { return false; }
            },
            /** 宿主支持的能力名清单（插件做兼容性判断时用，不必猜） */
            capabilities() { return Object.keys(HOST_CAPABILITIES); },
            /** 本插件被授予的能力组（manifest.capabilities 解析后的结果） */
            grantedGroups() { return [...groups]; },
        };
    }

        return coreHostApi;
    };
})();

// ===== 原 mods-host-extras.js =====
/* 插件系统 —— 非 core 的 host API 能力组：openFolder / dragSort / theme / achievements / agentTools，依赖由 mods.js 的 getHostExtras() 注入。 */
(function () {
    'use strict';

    window.ElainaModsHostExtras = function (deps) {
        const { bindFlatDragSort, host, addContribution, guardModAsync } = deps || {};

    function openFolderHostApi({ manifest }) {
        return {
            async openFolder(sub) {
                // 目录名不一定等于 manifest.id（A9）：服务端只认目录名，按 id 拼的路径不存在 ——
                //   先试目录名再试身份，两个都失败才报错。modDir 会做 URL 编码，而目录要当查询参数，故取原始目录名
                const rawDir = manifest && typeof manifest.dir === 'string' ? manifest.dir.trim() : '';
                const names = [rawDir, manifest.id]
                    .filter((v, i, a) => v && a.indexOf(v) === i);
                const url = (which) => {
                    const q = new URLSearchParams({ id: which });
                    if (sub) q.set('sub', String(sub));
                    return '/api/plugins/open-folder?' + q.toString();
                };
                let message = '';
                for (const which of (names.length ? names : [manifest.id])) {
                    try {
                        const res = await fetch(url(which), { method: 'POST' });
                        const data = await res.json().catch(() => null);
                        if (res.ok && data && data.ok) return { ok: true, path: data.path };
                        message = (data && data.message) || ('HTTP ' + res.status);
                        // 只对"目录不存在"换下一个名字；其它失败（越界 / 非法 / 403 / 500）重试无意义
                        const retryable = /目录不存在|目录名|Not found|HTTP 404/.test(message) || res.status === 404;
                        if (!retryable) break;
                    } catch (e) {
                        message = String((e && e.message) || e);
                    }
                }
                return { ok: false, message };
            },
        };
    }

    /* 给一组 `.mod-card` 元素绑定拖拽排序（与插件页同一套手感）：指针捕获、FLIP 动画、占位块、
     * Esc 取消、触屏这些细节由宿主实现（各写一份必然分叉）；只改**显示顺序**，持久化交给调用方。 */
    function dragSortHostApi() {
        return {
            dragSort(container, onDone) {
                return bindFlatDragSort(container, onDone);
            },
        };
    }

    /* `host.theme({ id, name, dots, vars })` —— 把一套配色注册进「设置 → 外观」的主题选择器，用 vars（CSS 变量表）落成样式。
     * 启用时注册、停用/卸载时**自动摘除**（走与插槽同一套贡献回收）；只给"浅色"var，深色由宿主的深色块统一覆盖。 */
    function themeHostApi({ manifest, log }) {
        return {
            theme(spec) {
                const t = { ...(spec || {}) };
                if (!t.id) { log('warn', 'host.theme 需要 id'); return { ok: false, id: '' }; }
                const apply = () => {
                    const th = host().theme;
                    try {
                        if (th && typeof th.registerTemplate === 'function') return th.registerTemplate(t) !== false;
                    } catch (e) { /* 忽略 */ }
                    return false;
                };
                const undo = () => {
                    const th = host().theme;
                    try {
                        if (th && typeof th.unregisterTemplate === 'function') th.unregisterTemplate(t.id);
                    } catch (e) { /* 忽略 */ }
                };
                addContribution(manifest.id, { activate: apply, deactivate: undo, dispose: undo });
                return {
                    ok: true,
                    id: String(t.id),
                    /** 临时切到这套主题（记住切换前的那套，供 restore() 还原） */
                    use() {
                        try { return host().theme?.useTemplate?.(t.id) ?? null; } catch (e) { return null; }
                    },
                    /** 还原到 use() 之前用户用的那套主题 */
                    restore() {
                        try { return host().theme?.restoreTemplate?.() ?? null; } catch (e) { return null; }
                    },
                };
            },
        };
    }

    /* `host.unlock(id, detail)` —— 解锁一条**宿主已定义**的成就（面板、持久化、判定都在宿主），
     * 插件只负责在合适的时机上报；id 不在宿主清单里时返回 false。 */
    function achievementsHostApi() {
        return {
            unlock(id, detail) {
                const ac = host().achievements;
                try {
                    return Boolean(ac && typeof ac.unlock === 'function' && ac.unlock(id, detail));
                } catch (e) { return false; }
            },
        };
    }

    /* `host.desktopWindow` —— 桌面壳（WebView2 宿主）的原生置顶窗。壳只提供通用协议
     * （开/关一个 id 标识的透明置顶窗，url/尺寸由插件给，壳不认识任何插件），页面之间的
     * 数据同步由插件自己用 BroadcastChannel 做（同壳同 WebView2 用户目录，天然同源）。
     * 纯浏览器环境 available() 为 false：调用方必须自带兜底（如桌宠的 Document PiP）。 */
    function desktopWindowHostApi() {
        const bridge = () => {
            try { return host().shellBridge; } catch (e) { return null; }
        };
        return {
            desktopWindow: {
                /** 当前页面是否跑在桌面壳里。false 时 open/close 都是空操作并返回 false。 */
                available() {
                    return Boolean(bridge());
                },
                /** 开（或替换）一个透明置顶窗：{id, url, width, height}。id 相同则旧窗先静默关掉。
                 * url 必须是本机服务地址，壳会拒绝其它来源（窗口要与主页面同源才能互通）。 */
                open(spec) {
                    const b = bridge();
                    const s = spec || {};
                    if (!b || !s.id || !s.url) return false;
                    return b.post({
                        type: 'mod-window-open',
                        id: String(s.id),
                        url: String(s.url),
                        width: Number(s.width) || 300,
                        height: Number(s.height) || 400,
                    });
                },
                /** 关掉自己开的窗（id 不存在时壳侧忽略）。 */
                close(id) {
                    const b = bridge();
                    if (!b || !id) return false;
                    return b.post({ type: 'mod-window-close', id: String(id) });
                },
                /** 把主窗口带到前台（置顶窗被其它应用挡住主窗时用）。 */
                focusMain() {
                    const b = bridge();
                    if (!b) return false;
                    return b.post({ type: 'mod-window-focus-main' });
                },
                /** 订阅「窗被用户/系统关闭」事件：cb(id)。返回退订函数。 */
                onClosed(cb) {
                    const b = bridge();
                    if (!b || typeof b.onMessage !== 'function') return () => {};
                    return b.onMessage((data) => {
                        try {
                            if (data && data.type === 'mod-window-closed' && data.id) cb(String(data.id));
                        } catch (e) { /* 单个回调出错不影响其它订阅者 */ }
                    });
                },
            },
        };
    }

    /* `host.appUi.openAppSettings()` —— 打开宿主「设置」面板：插件自己的弹出菜单/浮层要给用户
     * 一个到设置的入口（如桌宠透明窗的菜单），自己摸设置页的全局函数会绕开它的开合状态机。 */
    function appUiHostApi() {
        return {
            appUi: {
                /** 打开宿主设置面板。返回 false = 宿主没有该能力（旧版宿主）。 */
                openAppSettings() {
                    const f = host().openAppSettings;
                    try {
                        if (typeof f === 'function') { f(); return true; }
                    } catch (e) { /* 忽略 */ }
                    return false;
                },
            },
        };
    }

    /* `host.agentTools.register(spec, exec)` —— 把一个工具注册进 Agent 工具注册表（ElainaOps），模型可以像调
     * 内置工具一样调它。通道完全开放（不设确认层，安装即信任），本层负责三件事：
     * ① spec 预校验并给出可读 reason；② exec 过 guardModAsync 进该插件的故障预算（反复炸自动停用）；
     * ③ 贡献生命周期：停用摘除工具（模型工具清单里消失）、重新启用挂回（工厂不重跑）、卸载真删。 */
    function agentToolsHostApi({ manifest, name: regName, log }) {
        const label = String((manifest && manifest.name) || manifest.id || regName || '');
        /** localName → { spec, exec, tool }；activate 挂回时按这份重挂，不依赖插件再次调用 register */
        const registered = new Map();
        let contributionAdded = false;
        const bridge = () => {
            try { return host().agentTools; } catch (e) { return null; }
        };

        const attachAll = () => {
            const b = bridge();
            if (!b) return;
            for (const item of registered.values()) {
                try {
                    if (typeof ElainaOps !== 'undefined' && ElainaOps.get(item.tool)) continue;   // 已挂上（幂等）
                    const r = b.register(manifest.id, regName, label, item.spec, item.exec);
                    if (!r.ok) log('warn', '工具 ' + item.tool + ' 挂回失败：' + (r.reason || ''));
                } catch (e) { /* 单个工具挂不回不影响其它 */ }
            }
        };
        const detachAll = () => {
            const b = bridge();
            if (!b) return;
            for (const item of registered.values()) {
                try { b.unregister(item.tool); } catch (e) { /* 忽略 */ }
            }
        };
        const disposeAll = () => { detachAll(); registered.clear(); };

        return {
            agentTools: {
                /**
                 * 注册一个 Agent 工具。
                 * @param {object} spec `{ name, desc, schema?, manual? }` —— name 为 ASCII snake_case；
                 *   desc 是发给模型的描述。manual 可选 string|()=>string，agent_help 里下发。
                 * @param {Function} exec `(args, ctx) => {ok, text}|string`，ctx = `{ access, traceItem }`。
                 * @returns `{ ok, tool, name, unregister() }` 或 `{ ok:false, reason }`。
                 */
                register(spec, exec) {
                    const b = bridge();
                    if (!b) return { ok: false, reason: '宿主没有 agentTools 桥（版本过旧或脚本未加载）' };
                    const s = (spec && typeof spec === 'object') ? spec : {};
                    const localName = String(s.name || '').trim();
                    if (!/^[A-Za-z][A-Za-z0-9_]*$/.test(localName)) {
                        return { ok: false, reason: '工具名必须是 ASCII snake_case（字母开头）：' + localName };
                    }
                    if (!String(s.desc || '').trim()) return { ok: false, reason: '工具必须带 desc（模型靠它决定要不要调）' };
                    if (typeof exec !== 'function') return { ok: false, reason: '工具必须带执行函数' };
                    // 异常进本插件故障预算；确认门与结果归一化由桥补（guard 的兜底返回值已满足归一化形状）
                    const guarded = (args, ctx) => guardModAsync(
                        manifest.id, '插件工具 ' + localName + ' 执行',
                        () => exec(args, ctx),
                        { ok: false, text: '插件工具执行失败：' + localName + '（原因已记到插件卡片）' },
                    );
                    const handle = b.register(manifest.id, regName, label, s, guarded);
                    if (!handle.ok) return handle;
                    registered.set(localName, { spec: s, exec: guarded, tool: handle.tool });
                    if (!contributionAdded) {
                        addContribution(manifest.id, { activate: attachAll, deactivate: detachAll, dispose: disposeAll });
                        contributionAdded = true;
                    }
                    return handle;
                },
            },
        };
    }

        return { openFolderHostApi, dragSortHostApi, themeHostApi, achievementsHostApi, desktopWindowHostApi, appUiHostApi, agentToolsHostApi };
    };
})();

// ===== 原 mods-host.js =====
/* 宿主桥 / 存储 / host API 构造：host() / modsStorageApi() / getHostCore() / getHostExtras()（懒加载 + 依赖注入）。 */
(function () {
    'use strict';

    window.ElainaModsHost = function (deps) {
        const {
            resolveModAsset, modDir, getModRoot, registerService, openModSettings,
            hasModSettings, registerSlot, slotImpls, injectStyleLink,
            promptHintText, promptHints, ensurePromptHintContribution,
            guardModAsync, guardMod, bus, isAppReady, addContribution, dispatch,
            HOST_CAPABILITIES, bindFlatDragSort, getAppReadyDetail,
        } = deps;
    /* 宿主内部接口（`window.ElainaHost`）—— 插件系统的唯一宿主依赖面。本文件不直接摸 `handleUserInput`、
     * `renderMessageText`、`state` 这些宿主内部名字，一律经这张表取，宿主改名时插件才不会在运行到那一步才炸。 */
    function host() {
        try { return window.ElainaHost || {}; } catch (e) { return {}; }
    }

    /* 宿主声明的能力清单（`host.has(name)` 的合法参数）。固定白名单而不是 `typeof window[name]`：
     * 探测任意全局名等于把 window 上的一切（含别的插件的私有全局名）都变成插件 API；加项时它必须是**宿主**能力。 */
    let _modsStorage = null;
    function modsStorageApi() {
        if (!_modsStorage) _modsStorage = window.createModsStorage(typeof Store === 'undefined' ? null : Store);
        return _modsStorage;
    }
    function readModStorage() { return modsStorageApi().readModStorage(); }
    function writeModStorage(all) { return modsStorageApi().writeModStorage(all); }
    function createModStorage(modId) { return modsStorageApi().createModStorage(modId); }
    function migrateLegacyModStorage() { return modsStorageApi().migrateLegacyModStorage(); }

    let _hostCore = null;
    function getHostCore() {
        if (!_hostCore) {
            _hostCore = window.ElainaModsHostCore({
                host, resolveModAsset, modDir,
                getModRoot,
                registerService, openModSettings, hasModSettings, createModStorage,
                registerSlot, slotImpls, injectStyleLink, promptHintText, promptHints,
                ensurePromptHintContribution, guardModAsync, bus,
                isAppReady, addContribution, dispatch,
                HOST_CAPABILITIES, guardMod, getAppReadyDetail,
            });
        }
        return _hostCore;
    }

    let _hostExtras = null;
    function getHostExtras() {
        if (!_hostExtras) {
            _hostExtras = window.ElainaModsHostExtras({ bindFlatDragSort, host, addContribution, guardModAsync });
        }
        return _hostExtras;
    }

        return { host, readModStorage, writeModStorage, createModStorage, migrateLegacyModStorage, getHostCore, getHostExtras };
    };
})();
