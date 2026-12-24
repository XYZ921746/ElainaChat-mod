// 原生（Capacitor APK）插件接口：mod 的安装 / 列表 / 删除走 Capacitor Filesystem，保证服务未就绪时也能管理插件；依赖 core-native.js 的 nativeFs / 字节工具。
'use strict';

// 插件管理接口在电脑版由 Go 服务端（server/internal/httpapi/packages.go）提供；APK 页面走这里的原生实现（离线可用），服务端同一套接口也在，只是不在转发清单里。存放位置是应用数据目录下的 mods/<id>/；安全规则（路径穿越 / 绝对路径 / 危险扩展名 / 体积上限）两端各写实现，判定标准必须一致。

/** 插件 id 白名单（与 server/internal/plugin 的 modIDRe 同一形状） */
const NATIVE_MOD_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
/** 危险扩展名（对齐 server/internal/zipx/zipx.go 的 blockedExt 核心集：本机可执行 / 服务端脚本）。mod 允许 .js —— 它本来就是代码，与电脑版 unzip({ allowScripts: true }) 的取舍一致。 */
const NATIVE_MOD_BLOCKED_EXT = new Set([
    '.exe', '.dll', '.bat', '.cmd', '.com', '.scr', '.msi', '.sh', '.ps1',
    '.html', '.htm', '.xhtml', '.hta', '.svg',
]);
/** 插件安装路径上允许落盘的危险扩展名（白名单语义，与 server/internal/zipx/zipx.go 的 pluginExt 同一张表：插件确实要带自己的面板页，如 galgame 的 panel.html）。缺了这条豁免，手机端会静默跳过这些文件：插件照常加载、唯独面板 404。落盘位置是 app 私有目录，比电脑版静态目录更封闭。 */
const NATIVE_MOD_PLUGIN_EXTS = new Set(['.html', '.htm']);
/** 单个插件解压后的体积上限（与 server/internal/packages/packages.go 的 maxPackageBytes 一致：64MB）。两端数值必须同源，否则同一个 30MB 的包电脑能装、手机装不上，用户无从理解。 */
const NATIVE_MOD_MAX_BYTES = 64 * 1024 * 1024;

/** 归一化插件 id：剥掉 zip 文件名里常见的版本尾巴（与 server/internal/packages/packages.go 的 normalizeModID 同一形状：只剥至少两段的版本号 -1.2.3 / -1.2.3.4）。刻意不剥 -2 —— my-mod-2.zip 的「2」可能是作者编号而不是版本号，剥了两端会不一致；packages.go 的 normalizeModID 有完整论证。 */
function nativeNormalizeModId(raw) {
    let s = String(raw || '').trim().replace(/\.zip$/i, '');
    const m = s.match(/^(.+?)-\d+(?:\.\d+)+$/);
    if (m && m[1] && NATIVE_MOD_ID_RE.test(m[1])) s = m[1];
    return s;
}

/** 有效扩展名判定（原样移植 server/internal/zipx/zipx.go 的 EffectiveExt —— 安全规则两端必须同语义）。不能直接 lastIndexOf('.')：
 * NTFS ADS 与尾点 / 尾空格能把 .html 伪装成看不出来（shell.html::$DATA / shell.html. / shell.html␠ 都会放行）；先截掉第一个 : 之后的部分、再剥尾部 [. ] 就能拦下。 */
function nativeEffectiveExt(name) {
    let s = String(name || '');
    const colon = s.indexOf(':');
    if (colon >= 0) s = s.slice(0, colon);           // 剥 ADS 流名（x.html::$DATA → x.html）
    s = s.replace(/[. ]+$/, '');                      // 剥尾点/尾空格（x.html. → x.html）
    const dot = s.lastIndexOf('.');
    return dot >= 0 ? s.slice(dot).toLowerCase() : '';
}

/** 取插件数据目录（Directory.Data）下的 mods/ 相对路径前缀 */
const NATIVE_MODS_DIR = 'mods';

/** 读插件目录里的 manifest.json，返回归一化后的清单条目（字段对齐 server/internal/plugin 的 Module） */
async function nativeReadModManifest(fs, dir, modId) {
    let m = null;
    try {
        const r = await fs.readFile({ path: `${NATIVE_MODS_DIR}/${modId}/manifest.json`, directory: dir, encoding: 'utf8' });
        m = JSON.parse(String(r && r.data || '{}'));
    } catch (e) { /* 没有 manifest：给最小可用清单（与电脑版 readManifest 一致） */ }
    const declared = m && typeof m.id === 'string' ? m.id.trim() : '';
    const id = (declared && NATIVE_MOD_ID_RE.test(declared)) ? declared : modId;
    return {
        id,
        dir: modId,
        name: (m && m.name) || id,
        version: (m && m.version) || '',
        description: (m && m.description) || '',
        entry: (m && m.entry) || 'index.js',
        scripts: Array.isArray(m && m.scripts) ? m.scripts.filter((s) => typeof s === 'string' && s) : [],
        styles: Array.isArray(m && m.styles) ? m.styles : [],
        // 默认关闭（与 web/js/mods.js 的 isModEnabled 同语义）：只有显式写 "defaultEnabled": true 才算默认开 —— 插件会改动界面，不该在用户不知情时生效。
        defaultEnabled: (m && m.defaultEnabled === true),
        after: Array.isArray(m && m.after) ? m.after : [],
        hidden: m ? m.hidden === true : false,
        hasManifest: Boolean(m),
    };
}

/** 递归列一个插件目录下的文件（相对路径），给清单生成用 */
async function nativeListModFiles(fs, dir, modId, relPath = '', depth = 0) {
    if (depth > 6) return [];
    const base = `${NATIVE_MODS_DIR}/${modId}`;
    let listing;
    try { listing = await fs.readdir({ path: relPath ? base + '/' + relPath : base, directory: dir }); }
    catch (e) { return []; }
    const out = [];
    for (const f of (listing.files || [])) {
        const rel = relPath ? relPath + '/' + f.name : f.name;
        if (f.type === 'directory') out.push(...await nativeListModFiles(fs, dir, modId, rel, depth + 1));
        else out.push(rel);
    }
    return out;
}

/** 扫描数据目录的 mods/，生成清单（形状对齐 server/internal/packages 的 ScanMods 输出） */
async function nativeListPlugins(fs, dir) {
    let entries;
    try { entries = await fs.readdir({ path: NATIVE_MODS_DIR, directory: dir }); }
    catch (e) { return []; }   // 没装过任何插件 = 正常空态
    // 只认目录（安全审计 #16）：type 缺失时把文件也当目录，会为它造出幽灵清单条目；那就退一步用 stat 确认，stat 失败的跳过。
    const ids = [];
    for (const e of (entries.files || [])) {
        if (!e.name || e.name === 'index.json') continue;
        if (e.type === 'directory') { ids.push(e.name); continue; }
        if (e.type) continue;
        try {
            const st = await fs.stat({ path: `${NATIVE_MODS_DIR}/${e.name}`, directory: dir });
            if (!st || st.type === 'directory') ids.push(e.name);
        } catch (e2) { /* 读不到的条目跳过 */ }
    }
    const list = [];
    for (const id of ids) {
        try { list.push(await nativeReadModManifest(fs, dir, id)); } catch (e) { /* 跳过坏目录 */ }
    }
    return list;
}

/** 把插件目录递归删掉（卸载） */
async function nativeDeletePlugin(fs, dir, modId) {
    if (!NATIVE_MOD_ID_RE.test(modId)) throw new Error('插件名不合法：' + modId);
    const dirName = await nativeResolveModDir(fs, dir, modId);
    if (!dirName) throw new Error('没有找到插件「' + modId + '」的目录（可能已经被删掉了）');
    await fs.rmdir({ path: `${NATIVE_MODS_DIR}/${dirName}`, directory: dir, recursive: true });
}

/** 把 manifest 里声明的 id 解析成磁盘上的真实目录名（对应电脑版 FindModDirByID）。
    两者可以不一致：安装包目录常带版本号（birthday-1.1.0 里 manifest.id 是 birthday），
    用 id 直接拼路径会读不到 README、也删不掉插件。先试同名目录，再扫清单按 id 比对。 */
async function nativeResolveModDir(fs, dir, modId) {
    try {
        const st = await fs.stat({ path: `${NATIVE_MODS_DIR}/${modId}`, directory: dir });
        if (st && st.type === 'directory') return modId;
    } catch (e) { /* 没有同名目录，继续按 id 扫 */ }
    const list = await nativeListPlugins(fs, dir);
    const hit = list.find((m) => m && m.id === modId);
    return hit ? String(hit.dir || '') : '';
}

/** 读插件自带的说明文件（对应电脑版 GET /api/plugins/:id/readme）。白名单与 server/internal/packages/packages.go 的 readmeNames 是同一张表 —— 两端行为分叉（「电脑上读得到、手机上读不到」）是最难排查的一类问题。Capacitor FS 没有便宜的「先 stat 再读」，读出来再查长度效果相同。 */
const NATIVE_README_NAMES = ['README.md', 'readme.md', 'README.txt', 'readme.txt', 'README', '说明.md'];

async function nativeReadModReadme(fs, dir, modId) {
    if (!NATIVE_MOD_ID_RE.test(modId)) return { ok: false, message: '插件名不合法' };
    // 前端传的是 manifest.id，磁盘目录可能带版本号，必须先解析成真实目录。
    const dirName = await nativeResolveModDir(fs, dir, modId);
    if (!dirName) return { ok: false, message: '没有找到插件「' + modId + '」的目录（可能已经被删掉了）' };
    for (const name of NATIVE_README_NAMES) {
        let text;
        try {
            const r = await fs.readFile({ path: `${NATIVE_MODS_DIR}/${dirName}/${name}`, directory: dir, encoding: 'utf8' });
            text = String(r && r.data || '');   // Capacitor readFile 回 {data}，不是裸字符串
        } catch (e) { continue; }
        if (text.length > 256 * 1024) {
            return { ok: false, message: '说明文件过大（超过 256KB），已拒绝读取' };
        }
        return { ok: true, name, text };
    }
    // 与电脑版同一句话：前端要区分"没有 README"与"读取失败"
    return { ok: false, message: '该插件没有 README 文件' };
}

/** 从内存里的 zip 安装插件到数据目录（对应电脑版 installFromBuffer）。unzipBrowser 只管「解开」，这里管全部安全判定与落盘，逐条对齐 server/internal/packages/packages.go 的 InstallMod：id 白名单、先清空旧目录、剥单层顶层目录、不安全名 + 危险扩展名、解压总体积封顶。 */
async function nativeInstallPlugin(buf, rawName) {
    const fs = nativeFs();
    if (!fs) throw new Error('文件系统插件不可用');
    const dir = (fs.Directory && fs.Directory.Data) ? fs.Directory.Data : 'DATA';

    // 原始 zip 体积上限（安全审计 #14）：先挡超大包 —— 解压炸弹会把 WebView 内存吃满，入口处先卡总量是最便宜的兜底，与电脑版 readRawBody 的上传上限同量级。
    if (!buf || buf.length < 22) throw new Error('不是有效的 zip 文件');
    if (buf.length > NATIVE_MOD_MAX_BYTES) {
        throw new Error('插件包超过 ' + Math.round(NATIVE_MOD_MAX_BYTES / 1024 / 1024) + 'MB 上限');
    }

    const modId = nativeNormalizeModId(rawName);
    if (!NATIVE_MOD_ID_RE.test(modId)) throw new Error('插件名不合法：' + rawName);

    const files = await unzipBrowser(buf);
    if (!files.length) throw new Error('zip 为空或无法解析');

    // ① 先在内存里判定全部条目，全部通过才动文件系统（写了一半失败留下的半套比不装更难排查）；先把条目名统一成正斜杠，否则 a\b.js 形态的包在电脑被平铺、在手机会多套一层目录（安全审计差异 #2-part1）。
    for (const f of files) f.name = String(f.name).replace(/\\/g, '/');
    const topCandidates = new Set(files.map((f) => f.name.split('/')[0]));
    const stripTop = topCandidates.size === 1 && files.every((f) => f.name.includes('/'));
    const plan = [];
    let total = 0;
    let skipped = 0;
    for (const f of files) {
        let rel = f.name;
        if (stripTop) rel = rel.slice(rel.indexOf('/') + 1);
        if (!rel || rel.endsWith('/')) continue;
        // 不安全名：绝对路径 / `..` 穿越（对齐 server 的 isUnsafeEntryName）
        if (rel.startsWith('/') || /^[A-Za-z]:/.test(rel) || rel.split('/').includes('..')) { skipped++; continue; }
        // 危险扩展名：用 effectiveExt 语义 —— 直接 lastIndexOf('.') 会被 x.html::$DATA / x.html. / x.html␠ 三种 Windows 写法绕过
        const ext = nativeEffectiveExt(rel.split('/').pop() || '');
        // 插件豁免（NATIVE_MOD_PLUGIN_EXTS）优先于黑名单：.html 对普通包是危险扩展名，对插件是「自带面板页」，与电脑版 PLUGIN_EXTS 同语义
        if (NATIVE_MOD_BLOCKED_EXT.has(ext) && !NATIVE_MOD_PLUGIN_EXTS.has(ext)) { skipped++; continue; }
        total += f.data.length;
        if (total > NATIVE_MOD_MAX_BYTES) throw new Error('插件解压后超过 ' + Math.round(NATIVE_MOD_MAX_BYTES / 1024 / 1024) + 'MB 上限');
        plan.push({ rel, data: f.data });
    }
    if (!plan.length) throw new Error('zip 内没有可用文件');

    // ② 读 manifest（先在内存里解析出真实 id —— 目录名以它为准，对齐电脑版「manifest.id 是权威身份」的约定）
    let manifestEntry = null;
    const mfFile = plan.find((p) => p.rel === 'manifest.json')
        || plan.find((p) => p.rel.endsWith('/manifest.json'));
    if (mfFile) {
        try {
            const parsed = JSON.parse(new TextDecoder('utf-8').decode(mfFile.data));
            const declared = parsed && typeof parsed.id === 'string' ? parsed.id.trim() : '';
            const finalId = (declared && NATIVE_MOD_ID_RE.test(declared)) ? declared : modId;
            manifestEntry = { parsed, finalId };
        } catch (e) { /* manifest 坏了按"没有 manifest"装，行为与电脑版一致 */ }
    }
    const finalId = manifestEntry ? manifestEntry.finalId : modId;

    // ③ 防顶替（安全审计 #11，本表最重的一条）：manifest.id 可以把安装目录重定向到另一个名字，不设防则「装 A 静默清空并顶替已装的 B」成立；目标目录已存在且不是本次 zip 来源名时拒绝安装。
    const base = `${NATIVE_MODS_DIR}/${finalId}`;
    if (finalId !== modId) {
        let existsAlready = false;
        try { await fs.stat({ path: base, directory: dir }); existsAlready = true; } catch (e) { /* 不存在 */ }
        if (existsAlready) {
            throw new Error(`插件 ${finalId} 已存在（与安装包名 ${modId} 不同）。请先在插件页删除它，再安装这个包。`);
        }
    }

    // ④ 清空旧目录（重装语义）→ 逐文件写入
    await fs.rmdir({ path: base, directory: dir, recursive: true }).catch(() => {});
    let written = 0;
    for (const p of plan) {
        await nativeWriteFile(`${base}/${p.rel}`, dir, p.data);
        written++;
    }
    return { id: finalId, written, skipped };
}

/** 插件接口的原生分发（形状对齐 nativeLive2dFetch） */
async function nativePluginsFetch(url, options) {
    const method = ((options && options.method) || 'GET').toUpperCase();
    const fs = nativeFs();
    // 一律走 makeRes 出口（check-native-response 的硬约束：所有 return 都要走 makeRes/json）—— 裸对象会缺字段，调用方 readJsonSafe 第一行 await res.text() 直接 TypeError。
    const makeRes = (status, obj) => ({
        ok: status >= 200 && status < 300,
        status,
        json: async () => obj,
        text: async () => JSON.stringify(obj),
    });
    const json = (obj) => makeRes(200, obj);
    if (!fs) return makeRes(500, { ok: false, message: '文件系统插件不可用' });
    const dir = (fs.Directory && fs.Directory.Data) ? fs.Directory.Data : 'DATA';
    try {
        // 列表：形状对齐电脑版 GET /api/plugins（前端 refreshModsList 只用 plugins 数组）
        if (url === '/api/plugins' && method === 'GET') {
            const plugins = await nativeListPlugins(fs, dir);
            return json({ ok: true, plugins, generatedAt: new Date().toISOString() });
        }
        // 安装：请求体是 zip 原始字节（与电脑版同一条协议）
        if (url.startsWith('/api/plugins/install') && method === 'POST') {
            const rawName = (() => {
                try { return decodeURIComponent((url.split('?')[1] || '').replace(/^name=/, '')) || 'plugin.zip'; }
                catch (e) { return 'plugin.zip'; }
            })();
            const body = options && options.body;
            if (!body) return makeRes(400, { ok: false, message: '无文件' });
            const buf = new Uint8Array(body instanceof Blob ? await body.arrayBuffer() : await new Response(body).arrayBuffer());
            const r = await nativeInstallPlugin(buf, rawName);
            return json({ ok: true, id: r.id, files: r.written, skipped: r.skipped, message: `已安装 ${r.id}（${r.written} 个文件）` });
        }
        // 说明（README）：对齐电脑版 GET /api/plugins/:id/readme；漏了这条手机端点「查看说明」直接网络失败。
        const readmeMatch = String(url).match(/^\/api\/plugins\/([^/]+)\/readme$/);
        if (readmeMatch && method === 'GET') {
            const r = await nativeReadModReadme(fs, dir, decodeURIComponent(readmeMatch[1]));
            return json(r);
        }
        // 删除：对齐电脑版 DELETE /api/plugins/:id
        const delMatch = String(url).match(/^\/api\/plugins\/([^/]+)$/);
        if (delMatch && method === 'DELETE') {
            const modId = decodeURIComponent(delMatch[1]);
            await nativeDeletePlugin(fs, dir, modId);
            return json({ ok: true, deleted: modId });
        }
        return makeRes(404, { ok: false, message: 'Not found（手机端未实现该接口）' });
    } catch (err) {
        return makeRes(500, { ok: false, message: err.message || String(err) });
    }
}

// 原生模式下拦截 /api/live2d/ 与 /api/plugins/ 请求；本地服务就绪后按前缀清单转发一部分接口，
// 未进清单的走各原生实现（store/data 等由各自用绝对 __nodeBase 直连，不经过这里）。
if (IS_NATIVE_APP) {
    const nativeOrigFetch = window.fetch.bind(window);

    // 本地服务转发。转发清单 = 固定清单（日志 / 鉴权接口，bootstrap 自己实现）+ 动态清单（已装载插件的路由前缀，来自 /api/ping 的 modRoutes）；固定清单可以写死，插件路由不能，只能按服务报告的清单转发。
    // store / data / LAN 由各自用绝对 __nodeBase 直连（见 store.js / backup.js），不进这张表。
    // /api/auth/ 必须在表里：页面在 https://localhost，相对路径会打到 WebView 自己的静态服务上，
    // 拿回来的是 index.html（表现为 JSON 解析报 Unexpected token '<'）。手机上访问密码同时是
    // 局域网共享的凭据，这条转发断了，「设置访问密码」整块就是死的。
    // /api/provider/ 是服务商代理（搜索 / 语音合成 / 语音识别）：音频响应是二进制，
    // 必须由内嵌 Go 服务出，页面这边没有等价实现。
    // /api/market/ 是商店索引（多源兜底 + 缓存在服务端）；/api/app/update 是版本检查（版本比较在服务端）。
    // /api/plugins/fetch-install 是市场安装（下载与 zip 完整性检查在服务端）：APK 没有等价的原生实现，
    // 必须转发，否则市场安装整体 404。
    const NODE_FIXED_PREFIXES = ['/api/logs/', '/api/client-log', '/api/mods/status', '/api/memory/', '/api/auth/', '/api/provider/', '/api/announcements', '/api/secrets', '/api/market/', '/api/app/update', '/api/plugins/fetch-install', '/api/external/'];
    // 只由内嵌服务实现的端点（APK 没有等价原生实现）：转发不可用（node 掉线 / 未就绪）时
    // 必须明确回 503。否则请求落到 WebView 静态服务，页面把 index.html 当 200 空数据用，
    // 报出来的是「商店源不可用」这类伪原因，真正的故障（内嵌服务没起来）被藏掉。
    const NODE_ONLY_PATHS = ['/api/plugins/fetch-install', '/api/app/update', '/api/market/', '/api/external/'];
    // 转发超时：普通请求 30s，上传放宽到 5 分钟（200MB 上限按慢网络也要走得完）；调用方自带 AbortSignal 时透传。
    const NODE_TIMEOUT_MS = 30000;
    const NODE_UPLOAD_TIMEOUT_MS = 300000;
    let nodeFailCount = 0;
    let nodeDown = false;

    /** 段边界匹配：/api/live2d 命中 /api/live2d/...，不命中 /api/live2dfoo */
    function nodeRouteHit(u) {
        for (const p of NODE_FIXED_PREFIXES) {
            if (u === p || u.startsWith(p.endsWith('/') ? p : p + '/')) return true;
        }
        const modRoutes = Array.isArray(window.__nodeRoutePrefixes) ? window.__nodeRoutePrefixes : [];
        for (const p of modRoutes) {
            if (typeof p !== 'string') continue;
            if (u === p || u.startsWith(p + '/')) return true;
        }
        return false;
    }

    /** 与 nodeRouteHit 同规则的段边界匹配，用于「只能由内嵌服务实现」的端点 */
    function nodeOnlyHit(path) {
        for (const p of NODE_ONLY_PATHS) {
            if (path === p || path.startsWith(p.endsWith('/') ? p : p + '/')) return true;
        }
        return false;
    }

    /** 连续失败后确认 node 是否真掉线：ping 通 = 只是瞬时抖动，重置计数；ping 不通 = 掉线，停用转发（不清 __nodeBase —— 万一是误判，下次启动还能恢复；本会话内让请求明确走本地实现，而不是每次白等 30s 超时）。 */
    async function markNodeDownIfDead() {
        try {
            const res = await nativeOrigFetch(window.__nodeBase + '/api/ping', withNodeAuth({ cache: 'no-store' }));
            if (res.ok) { nodeFailCount = 0; return; }
        } catch (e) { /* ping 也失败 → 掉线 */ }
        nodeDown = true;
        window.__nodeRoutePrefixes = [];
        console.warn('[Native] 内嵌服务连续失败且 ping 不通，已停用转发（本次会话走本地实现，重启应用可恢复）');
    }

    /**
     * 给本机服务的请求补上凭据头。token 由 Java 侧生成、经 ElainaNode.status() 交到页面，
     * 同机别的 App 拿不到（它读不到另一个 App 的进程内存，也进不了 Capacitor 桥）。
     * 集中在这一处注入：调用点散在 store.js / backup.js / 各处探针，逐个加必漏。
     */
    function withNodeAuth(init) {
        const token = window.__nodeToken;
        if (!token) return init || {};
        const headers = new Headers((init && init.headers) || {});
        if (!headers.has('Authorization')) headers.set('Authorization', 'Bearer ' + token);
        return { ...(init || {}), headers };
    }
    // 同源其它模块（store.js 的同步 XHR、backup.js、server-health.js）也要补同一个头。
    // 挂一个函数而不是让他们各自读 __nodeToken：token 为空时「不带头」这一判断只有一处。
    window.__nodeAuthHeaders = (extra) => {
        const token = window.__nodeToken;
        const out = Object.assign({}, extra || {});
        if (token && !out.Authorization) out.Authorization = 'Bearer ' + token;
        return out;
    };

    /** 把一条 /api/* 请求原样透传给回环服务。body/headers/method 一律不动（上传是原始 File 字节，转 JSON 就废了） */
    async function forwardToNode(u, options) {
        const opts = options || {};
        const init = withNodeAuth(opts);
        if (init.signal) return nativeOrigFetch(window.__nodeBase + u, init);
        const isUpload = u === '/api/live2d/upload' || u.startsWith('/api/live2d/upload');
        const controller = new AbortController();
        const timer = setTimeout(() => controller.abort(),
            isUpload ? NODE_UPLOAD_TIMEOUT_MS : NODE_TIMEOUT_MS);
        try {
            return await nativeOrigFetch(window.__nodeBase + u, { ...init, signal: controller.signal });
        } finally {
            clearTimeout(timer);
        }
    }

    // navigator.sendBeacon 补丁（只劫持 /api/client-log）：sendBeacon 不走 window.fetch，拦截器拦不到，相对地址在手机上必然 404。
    // 不能换成 fetch(…, keepalive)（请求体上限 64KiB 且全局共享，Blob + application/json 还会触发预检而页面卸载时来不及）；用 text/plain、按字节分批 ≤48KiB、串行冲刷。
    const nativeOrigBeacon = typeof navigator.sendBeacon === 'function'
        ? navigator.sendBeacon.bind(navigator) : null;
    let beaconKick = null;
    if (nativeOrigBeacon) {
        const BEACON_QUEUE_MAX = 100;
        const BEACON_BATCH_BYTES = 48 * 1024;
        const beaconQueue = [];
        let beaconDroppedCount = 0;
        let beaconBusy = false;
        const beaconEncoder = new TextEncoder();

        const beaconEnqueue = (items) => {
            for (const it of items) {
                while (beaconQueue.length >= BEACON_QUEUE_MAX) {
                    beaconQueue.shift();
                    beaconDroppedCount++;
                }
                beaconQueue.push({
                    level: String((it && it.level) || 'log'),
                    text: String((it && it.text) || ''),
                    page: String((it && it.page) || ''),
                });
            }
        };

        async function beaconFlush() {
            if (beaconBusy) return;
            beaconBusy = true;
            try {
                while (beaconQueue.length && window.__nodeBase && !nodeDown) {
                    const batch = [];
                    let bytes = 2;          // JSON 骨架 "{}" 与分隔符的余量
                    while (beaconQueue.length) {
                        const itemBytes = beaconEncoder.encode(JSON.stringify(beaconQueue[0])).length + 1;
                        if (batch.length && bytes + itemBytes > BEACON_BATCH_BYTES) break;
                        bytes += itemBytes;
                        batch.push(beaconQueue.shift());
                    }
                    try {
                        await forwardToNode('/api/client-log', {
                            method: 'POST',
                            headers: { 'Content-Type': 'text/plain' },
                            body: JSON.stringify({ items: batch }),
                            keepalive: true,
                        });
                    } catch (e) {
                        nodeFailCount++;                 // beacon 失败同样是 node 故障的信号
                        beaconQueue.unshift(...batch);   // 本批塞回去，下轮再试
                        break;
                    }
                }
                if (beaconDroppedCount > 0) {
                    console.warn('[Native] 前端日志队列溢出，丢弃了 ' + beaconDroppedCount + ' 条最旧记录');
                    beaconDroppedCount = 0;
                }
            } finally {
                beaconBusy = false;
            }
        }

        /** 异步解出 beacon 载荷里的 items 入队（sendBeacon 是同步签名，内容只能异步读） */
        const queueBeaconPayload = (data) => {
            Promise.resolve().then(async () => {
                let text = '';
                if (typeof data === 'string') text = data;
                else if (data && typeof data.text === 'function') text = await data.text();
                else return;
                let items = null;
                try {
                    const parsed = JSON.parse(text);
                    items = parsed && Array.isArray(parsed.items) ? parsed.items : null;
                } catch (e) { items = null; }
                if (items && items.length) {
                    beaconEnqueue(items);
                    beaconFlush();
                }
            }).catch(() => { /* 上报链路绝不能影响应用本身 */ });
        };

        beaconKick = beaconFlush;

        navigator.sendBeacon = function (url, data) {
            const path = typeof url === 'string' ? url.split('?')[0] : '';
            if (path === '/api/client-log') {
                queueBeaconPayload(data);   // 未就绪时入队，就绪后由 __nodeReadyPromise 触发冲刷
                return true;
            }
            return nativeOrigBeacon(url, data);
        };
    }

    window.fetch = async (input, options) => {
        const u = typeof input === 'string' ? input : String((input && input.url) || input);
        // 本地服务转发：命中清单（固定清单 + 插件路由）且服务就绪。只对绝对路径匹配 —— http(s):// 与 _capacitor_file_ 的完整 URL 一律放行，别劫持引擎 / 图片请求。
        if (window.__nodeBase && !nodeDown && u.startsWith('/api/') && nodeRouteHit(u)) {
            try {
                const res = await forwardToNode(u, options);
                nodeFailCount = 0;
                return res;
            } catch (e) {
                nodeFailCount++;
                // /api/live2d/ 有原生兜底 → 运行中也回落；其它前缀没有本地实现，回落只会掩盖真实故障 → 原样抛回调用方。
                if (u === '/api/live2d' || u.startsWith('/api/live2d/')) {
                    console.warn('[Native] 转发内嵌服务失败，回落本地实现:', u, (e && e.message) || e);
                    return nativeLive2dFetch(u, options || {});
                }
                if (nodeFailCount >= 3) await markNodeDownIfDead();
                throw e;
            }
        }
        if (u.startsWith('/api/live2d/')) return nativeLive2dFetch(u, options || {});
        // 插件管理（安装 / 列表 / 删除 / 说明）：手机版在这里原生实现；只拦已知前缀，其余照常放行，不然 store.js 等处的真实请求会被误劫持。
        // /api/plugins/fetch-install 不在这里拦：它由内嵌服务实现（下载与完整性检查在服务端），已进转发清单；
        // 若在这里被原生分支截走，node 在线时也会拿到「手机端未实现该接口」的 404。
        if (u === '/api/plugins' || u.startsWith('/api/plugins/install')
            || (u !== '/api/plugins/fetch-install' && /^\/api\/plugins\/[^/]+$/.test(u))
            || /^\/api\/plugins\/[^/]+\/readme$/.test(u)) {
            return nativePluginsFetch(u, options || {});
        }
        // 只由内嵌服务实现的端点：转发不可用（node 掉线 / 未就绪）时明确报错，
        // 别让它们落到 WebView 静态服务上拿回 index.html —— 页面会把 200 的 HTML 当空数据，
        // 报出的是「商店源不可用」这类伪原因，真正的故障被藏掉。查询串不参与匹配。
        const barePath = u.split('?')[0];
        if (u.startsWith('/api/') && nodeOnlyHit(barePath)) {
            const message = barePath === '/api/plugins/fetch-install'
                ? '内嵌服务当前不可用，暂时无法从商店安装插件'
                : (barePath.startsWith('/api/market/')
                    ? '内嵌服务当前不可用，暂时无法读取商店索引'
                    : '内嵌服务当前不可用，暂时无法检查更新');
            return {
                ok: false,
                status: 503,
                json: async () => ({ ok: false, message }),
                text: async () => JSON.stringify({ ok: false, message }),
            };
        }
        return nativeOrigFetch(input, options);
    };

    // 本地服务就绪链（独立链，不复用播种 / 插件根那两条）：start() → 轮询 status 到 ready → 缓存 base → 再探插件路由清单。
    // 两段必须分开：base 一到手就赋值，数据面（/api/store 等）立刻可用；路由清单只影响「哪些 /api 前缀转发给插件」，
    // 等它会把首屏卡在一个与首屏无关的探针后面（探针上限 10s，插件装载慢时首屏白等）。
    window.__nodeReadyPromise = (async () => {
        try {
            // Capacitor 插件是异步注入到 window.Capacitor.Plugins 的，页面脚本执行时常常还没注册完；一上来就取会拿到 undefined，于是「插件不可用」被吞掉、只剩 status 轮询 —— 先等它出现（最多 5 秒）。
            const node = await waitForNodePlugin(5000);
            if (!node || typeof node.start !== 'function' || typeof node.status !== 'function') {
                throw new Error('ElainaNode 插件不可用（构建未启用本地服务）');
            }
            await node.start();   // 幂等；只调一次，不依赖停止后重启（行为未验证）
            const startedAt = Date.now();
            let state = null;
            // 就绪轮询间隔从 200ms 收到 50ms：这段在首屏关键路径上（拿不到 base 就读不到数据），
            // 服务通常几百毫秒就起来，200ms 间隔平均白等 100ms。20 秒上限不变，只是探得更勤。
            while (Date.now() - startedAt < 20000) {
                state = await node.status();
                if (state && state.ready && Number(state.port) > 0) break;
                if (state && state.started === false && state.lastError) {
                    throw new Error(String(state.lastError));
                }
                await new Promise((resolve) => setTimeout(resolve, 50));
            }
            if (!(state && state.ready && Number(state.port) > 0)) {
                throw new Error('等内嵌服务就绪超时（20s）');
            }
            const base = 'http://127.0.0.1:' + Number(state.port);
            // token 与 base 同时放行：两者缺一都拿不到数据，晚一步就会有一批 401。
            window.__nodeToken = typeof state.token === 'string' ? state.token : '';
            if (!window.__nodeToken) {
                console.warn('[Native] 内嵌服务没有下发凭据（构建未带 token），本机 API 只靠 Origin 判定');
            }
            // 先放行数据面：这一步之后 store.js 的 waitNodeBase 立刻拿到 base，首屏不再等插件。
            window.__nodeBase = base;
            window.__nodeRoutePrefixes = [];
            window.__nodeModStatic = [];
            console.log('[Native] 内嵌服务已就绪 ' + base + '（插件路由探测中）');
            // 路由清单必须等结论：HTTP listen 返回后就能 accept，而 loadAll 在它之后，先到的 ping 必然看到空清单，
            // 当终态缓存就永远是空的。探到之后原地替换数组（引用不变，已转发过的请求不受影响）。
            const routes = await waitForNodeRoutes(base);
            window.__nodeRoutePrefixes = routes.modRoutes;
            window.__nodeModStatic = routes.modStatic;
            console.log('[Native] 插件路由清单就绪'
                + (routes.modRoutes.length ? '：' + routes.modRoutes.join(' ') : '（无插件路由）'));
        } catch (e) {
            console.warn('[Native] 内嵌服务不可用（已回落本地实现）', (e && e.message) || e);
        }
    })();

    /** 等 Capacitor 把 ElainaNode 插件注册进来（超时返回 null，不是错误）。
     *  插件由原生侧异步注入，页面脚本求值时通常还没到。这里用「先查一次 + 短间隔轮询」：
     *  注入完成没有事件可监听（Capacitor 不广播），只能轮询；但间隔从 100ms 收到 20ms，
     *  因为这段等待在首屏关键路径上 —— 平均白等时间从 50ms 降到 10ms，
     *  且注入恰好发生在轮询边界时不会再多等一整个间隔。 */
    function waitForNodePlugin(timeoutMs) {
        const deadline = Date.now() + timeoutMs;
        return new Promise((resolve) => {
            const tick = () => {
                const plugin = window.Capacitor?.Plugins?.ElainaNode;
                if (plugin && typeof plugin.start === 'function') { resolve(plugin); return; }
                if (Date.now() >= deadline) { resolve(null); return; }
                setTimeout(tick, 20);
            };
            tick();
        });
    }

    /** 轮询 /api/ping 直到 mod 装载有结论。两种「没有」必须分开：字段不存在 → 本版 bootstrap 无 mod 装载能力，空清单就是终态（预期，不 warn）；字段存在但 10s 内没变 true → 装载卡住 / 崩了，缓存空清单 + warn 一行（此时插件路由全走原生兜底，功能仍在，但值得看一眼日志）。 */
    async function waitForNodeRoutes(base) {
        const deadline = Date.now() + 10000;
        let sawField = false;
        while (Date.now() < deadline) {
            let info = null;
            try {
                const res = await nativeOrigFetch(base + '/api/ping', withNodeAuth({ cache: 'no-store' }));
                if (res.ok) info = await res.json();
            } catch (e) { /* 还没 listen 完 / 瞬时失败，继续轮询 */ }
            if (info) {
                if (!('modsLoaded' in info)) {
                    return { modRoutes: [], modStatic: [] };
                }
                sawField = true;
                if (info.modsLoaded === true) {
                    return {
                        modRoutes: Array.isArray(info.modRoutes)
                            ? info.modRoutes.filter((p) => typeof p === 'string') : [],
                        modStatic: Array.isArray(info.modStatic) ? info.modStatic : [],
                    };
                }
            }
            await new Promise((resolve) => setTimeout(resolve, 200));
        }
        if (sawField) console.warn('[Native] mod 装载未在 10s 内给出结论，本次按原生兜底');
        return { modRoutes: [], modStatic: [] };
    }

    // 就绪的第一件事：把攒着的前端日志冲出去（启动最初几秒的报错恰是最需要的）
    window.__nodeReadyPromise.then(() => { if (beaconKick) beaconKick(); });

    // 掉线横幅的探针在服务恢复后会广播 backend-revived：nodeDown 是本会话永久的，
    // 不在这里复位的话，横幅消失了但数据请求仍不走内嵌服务、插件路由也还是空清单。
    // 探针走 __nodeBase 绝对地址，不经过被停用的转发，能先于转发层发现恢复。
    window.addEventListener('elaina:backend-revived', () => {
        if (!window.__nodeBase) return;
        nodeDown = false;
        nodeFailCount = 0;
        void waitForNodeRoutes(window.__nodeBase).then((routes) => {
            window.__nodeRoutePrefixes = routes.modRoutes;
            window.__nodeModStatic = routes.modStatic;
        });
    });
}
if (IS_NATIVE_APP) {
    // 顺序不能反：先建目录并拿到 base URL（nativeModelRootReady），再种内置模型；暴露成 Promise，好让模型列表在种完之前等一下。
    window.__nativeSeedPromise = initNativeLive2dStorage()
        .then(seedBundledLive2dModels)
        .catch((e) => { console.warn('[Native] 内置模型初始化失败', e); });

    // 插件根目录（mods.js 加载器用）。刻意不复用 __nativeSeedPromise：那个串着内置 Live2D 模型的播种（95 个文件、40MB），插件加载若等它首屏会白等一次。
    // 产出 window.__nativeModBase（_capacitor_file_/…/files/mods/）：mods.js 拿它替换 /mods/ 根并逐段编码 —— 这里绝不能再 encodeURIComponent（双重编码 404）；失败保持 undefined，回落桌面根但不白屏。
    window.__nativeModsRootPromise = (async () => {
        try {
            const f = nativeFs();
            if (!f) throw new Error('Filesystem 插件不可用');
            const d = (f.Directory && f.Directory.Data) ? f.Directory.Data : 'DATA';
            // mkdir 对已存在的目录会抛错（OS-PLUG-FILE-0010 "already exists"，即便传了 recursive: true）：这里抛 → getUri 不执行 → __nativeModBase 一直 undefined → mods.js 回落桌面根 → 所有插件都不加载；只放过「已存在」这一类错误。
            try {
                await f.mkdir({ path: NATIVE_MODS_DIR, directory: d, recursive: true });
            } catch (mkdirError) {
                if (!/exist/i.test(String((mkdirError && mkdirError.message) || mkdirError))) throw mkdirError;
            }
            const res = await f.getUri({ path: NATIVE_MODS_DIR, directory: d });
            if (window.Capacitor.convertFileSrc) {
                window.__nativeModBase = window.Capacitor.convertFileSrc(res.uri) + '/';
            } else {
                window.__nativeModBase = res.uri + '/';
            }
            console.log('[Native] 插件目录:', window.__nativeModBase);
        } catch (e) {
            console.warn('[Native] 插件目录初始化失败（插件加载会回落桌面根）', e);
        }
    })();
}
