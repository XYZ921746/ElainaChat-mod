// 前端结构检查：DOM 引用、内联脚本语法、Store 键白名单、消息渲染。
// 测的都是前端源码的静态结构，共享 readFrontend()；每段用例各自作用域跑、断言经 ctx.ok 记账。
// 用法：node scripts/check-frontend.mjs

import { readFileSync, readdirSync, existsSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { readFrontend } from './frontend-sources.mjs';
import { runChecks, ROOT } from './check-harness.mjs';
import { extractFunction, extractClass, stripComments, makeVmSandbox } from './check-source.mjs';
import { findFullyOverriddenRules, findOverriddenDeclarations } from './css-layers.mjs';
import vm from 'node:vm';

const HTML_FILE = path.join(ROOT, 'web', 'index.html');
const JS_DIR = path.join(ROOT, 'web', 'js');

// 1. DOM 引用落地
// 没有构建期检查，getElementById 写错只会运行时炸成 null 属性错误；在打开浏览器之前先报出来。

/**
 * 用花括号配对取出一段对象字面量的内容：
 * 正则会被缩进/嵌套干扰（非贪婪匹配在嵌套对象处提前停），配对扫描对两者免疫。
 */
function extractBalancedObject(text, startMarker) {
    const start = text.indexOf(startMarker);
    if (start < 0) return null;
    const open = text.indexOf('{', start);
    if (open < 0) return null;
    let depth = 0;
    for (let i = open; i < text.length; i++) {
        const ch = text[i];
        // 跳过字符串/模板串里的花括号（映射表的值是 getElementById('x')，含引号）
        if (ch === '"' || ch === "'" || ch === '`') {
            const q = ch; i++;
            while (i < text.length && text[i] !== q) { if (text[i] === '\\') i++; i++; }
            continue;
        }
        if (ch === '{') depth++;
        else if (ch === '}') { depth--; if (depth === 0) return text.slice(open + 1, i); }
    }
    return null;
}

async function caseDomRefs(c) {
    // id 定义在 index.html，但 getElementById 调用散在 web/js/*.js —— 必须读整个前端
    const html = readFrontend();

    const htmlIds = new Set();
    for (const m of html.matchAll(/\sid\s*=\s*["']([^"']+)["']/g)) htmlIds.add(m[1]);
    // 运行时动态创建的 id（前端自己 appendChild 出来的）也要算进来
    for (const m of html.matchAll(/\.id\s*=\s*["']([A-Za-z][\w-]*)["']/g)) htmlIds.add(m[1]);
    for (const m of html.matchAll(/setAttribute\(\s*["']id["']\s*,\s*["']([^"']+)["']/g)) htmlIds.add(m[1]);

    const problems = [];

    const getByIdRe = /getElementById\(\s*["']([^"']+)["']\s*\)/g;
    const seenById = new Map();
    for (const m of html.matchAll(getByIdRe)) {
        const id = m[1];
        if (htmlIds.has(id)) continue;
        const line = html.slice(0, m.index).split('\n').length;
        if (!seenById.has(id)) seenById.set(id, line);
    }
    for (const [id, line] of seenById) {
        problems.push(`第 ${line} 行：getElementById('${id}') —— HTML 里没有这个 id`);
    }

    const mapBody = extractBalancedObject(html, 'const elements = {');
    if (mapBody == null) {
        problems.push('没找到 elements 映射表（花括号配对失败，需要检查本脚本）');
    } else {
        const definedKeys = new Set();
        for (const m of mapBody.matchAll(/^\s*([A-Za-z_$][\w$]*)\s*:/gm)) definedKeys.add(m[1]);

        // 读写都算：elements.xxx 只要在代码里被引用，映射表里就得有这个键（赋值给不存在的键同样是引用落地失败）
        const usedKeys = new Map();
        for (const m of html.matchAll(/elements\.([A-Za-z_$][\w$]*)/g)) {
            const key = m[1];
            if (definedKeys.has(key)) continue;
            const line = html.slice(0, m.index).split('\n').length;
            if (!usedKeys.has(key)) usedKeys.set(key, line);
        }
        for (const [key, line] of usedKeys) {
            problems.push(`第 ${line} 行：elements.${key} —— 映射表里没有这个键`);
        }
        console.log(`  elements 映射表：定义了 ${definedKeys.size} 个元素。`);
    }

    console.log(`  HTML 中的 id 共 ${htmlIds.size} 个。`);
    c.ok(problems.length === 0, '所有 DOM 引用都能落地',
        problems.length ? `\n      · ${problems.join('\n      · ')}` : '');
}

// 2. 内联脚本语法
// 内联 <script> 没有构建期语法检查，写错一个括号要等页面白屏才发现；用 vm.SourceTextModule 真正解析一遍。

async function caseInlineScripts(c) {
    const vm = await import('node:vm');
    const SourceTextModule = vm.SourceTextModule;
    // 缺 --experimental-vm-modules 时 SourceTextModule 是 undefined，同一个报错会被每个文件各报一遍
    if (typeof SourceTextModule !== 'function') {
        // 提示写进断言名里：检查器的 c 只有 ok()，没有单独的"备注"通道
        c.ok(true, '跳过语法检查（需 node --experimental-vm-modules 才可用 vm.SourceTextModule）');
        return;
    }
    const html = readFileSync(HTML_FILE, 'utf8');

    const errors = [];
    let checked = 0;

    const check = (code, label) => {
        checked++;
        try {
            // eslint-disable-next-line no-new
            new SourceTextModule(code, { identifier: label });
        } catch (e) {
            errors.push(`${label}: ${e.message}`);
        }
    };

    for (const m of html.matchAll(/<script(?![^>]*\bsrc=)[^>]*>([\s\S]*?)<\/script>/g)) {
        const code = m[1];
        if (!code.trim()) continue;
        const line = html.slice(0, m.index).split('\n').length;
        check(code, `index.html 内联脚本(第 ${line} 行起)`);
    }

    if (readdirSync) {
        for (const f of readdirSync(JS_DIR).filter((n) => n.endsWith('.js')).sort()) {
            check(readFileSync(path.join(JS_DIR, f), 'utf8'), `web/js/${f}`);
        }
    }

    c.ok(checked > 0, `解析了 ${checked} 段脚本`, checked ? '' : '一段都没找到');
    c.ok(errors.length === 0, '★ 所有脚本语法正确',
        errors.length ? `\n      · ${errors.join('\n      · ')}` : '');
}

// 3. Store DATA_KEYS 白名单 ↔ 实际使用的键
// setItem 只对白名单里的键入队推送写进 data/，其余键只写内存缓存（"生效了，刷新就回去"）。

async function caseStoreKeys(c) {
    const storeSrc = readFileSync(path.join(JS_DIR, 'store.js'), 'utf8');

    // 从 store.js 源码解析 DATA_KEYS 白名单（不维护第二份清单）
    const keysBlock = storeSrc.match(/DATA_KEYS\s*=\s*\[[\s\S]*?\]/);
    c.ok(Boolean(keysBlock), 'store.js 里能解析到 DATA_KEYS 数组');
    const whitelist = new Set();
    if (keysBlock) {
        for (const m of keysBlock[0].matchAll(/'([^']+)'/g)) whitelist.add(m[1]);
    }
    c.ok(whitelist.size >= 10, '白名单解析出 ' + whitelist.size + ' 个键（应 ≥10）');

    const files = readdirSync(JS_DIR).filter((f) => f.endsWith('.js'))
        .map((f) => path.join(JS_DIR, f));
    const html = readFileSync(HTML_FILE, 'utf8');

    const missing = new Set();     // 用了但不在白名单
    let literalCalls = 0;
    for (const [fp, src] of files.map((f) => [f, readFileSync(f, 'utf8')])) {
        for (const m of src.matchAll(/Store\.setItem\(\s*'([^']+)'/g)) {
            literalCalls++;
            if (!whitelist.has(m[1])) missing.add(path.basename(fp) + ' → ' + m[1]);
        }
    }
    for (const m of html.matchAll(/Store\.setItem\(\s*'([^']+)'/g)) {
        literalCalls++;
        if (!whitelist.has(m[1])) missing.add('index.html(内联) → ' + m[1]);
    }
    c.ok(literalCalls >= 5, '扫到 ' + literalCalls + ' 处字面量 setItem 调用');
    c.ok(missing.size === 0,
        '★ 所有字面量 setItem 的键都在 DATA_KEYS 白名单里（不会刷新即丢）',
        missing.size ? [...missing].join('；') : '');

    for (const k of ['elaina_mods_order', 'elaina_mods_groups', 'elaina_mods_group_of',
        'elaina_mods_top_order', 'elaina_live2d_model_order', 'elaina_announce_read']) {
        c.ok(whitelist.has(k), '白名单包含 ' + k);
    }
}

// 4. 消息渲染（Markdown + LaTeX）
// 安全：模型输出一律当纯文本，先转义再拼标签（边界由 readme-view.js 的 renderChat 统一提供）；
// 回落：渲染器 / katex 缺失时静默降级为纯文本转义，不抛错不白屏。

async function caseMessageRender(c) {
    const html = readFrontend();
    const ui = readFileSync(path.join(JS_DIR, 'ui.js'), 'utf8');
    const view = readFileSync(path.join(JS_DIR, 'readme-view.js'), 'utf8');
    const mods = readFileSync(path.join(JS_DIR, 'mods-host.js'), 'utf8')
        + '\n' + readFileSync(path.join(JS_DIR, 'mods.js'), 'utf8');

    c.ok(/function renderMessageText/.test(ui), 'ui.js 里有 renderMessageText');
    c.ok(/ElainaReadme/.test(ui) && /renderChat\(/.test(view), '★ 消息与说明共用 readme-view.js 的自写渲染器');
    c.ok(!/window\.marked/.test(ui) && !/<script src="\/vendor\/marked\//.test(html),
        '★ 不再依赖 marked（它一律把输入当 HTML 解析）');
    c.ok(/window\.katex/.test(ui), '使用 katex 做公式渲染');
    // katex 必须 defer：同步脚本会卡住 HTML 解析到下载完，而公式渲染有纯文本降级。
    c.ok(/<script defer src="\/vendor\/katex\/katex\.min\.js">/.test(html),
        '★ index.html 以 defer 引入 katex（同步脚本会卡首屏解析）');
    c.ok(/katex\.min\.css/.test(html), 'index.html 引入 katex 样式');

    c.ok(/function esc\(s\)/.test(view) && /replace\(\/&\/g, '&amp;'\)/.test(view),
        '★ 渲染器自带转义（先转义再拼标签）');
    c.ok(!/innerHTML\s*=/.test(view), '★ 渲染器不把字符串直接塞 innerHTML');
    c.ok(/function safeHref/.test(view) && /\^\(https\?:\|mailto:\)\/i/.test(view),
        '★ 链接只放行 http / https / mailto（javascript: / data: 降级为纯文本）');

    c.ok(/if \(!R \|\| typeof R\.renderChat !== 'function'\) return escapeHtml\(raw\);/.test(ui),
        '★ 渲染器缺失时回落纯文本');
    c.ok(/catch \(e\) \{ return escapeHtml\(raw\); \}/.test(ui), '★ 渲染器抛错时回落纯文本');
    c.ok(/window\.katex && typeof window\.katex\.renderToString === 'function'/.test(ui), '★ katex 缺失时跳过公式渲染');
    c.ok(/\/\\\$\\\$\(\[\\s\\S\]\+\?\)\\\$\\\$\//.test(ui), '★ 公式占位符在渲染前挖出（$$ 优先于 $）');

    c.ok(/\(\^\|\\n\)\\s\*/.test(view) && /\\\|\)/.test(view),
        '★ hasMd 检测覆盖表格（上游漏了，表格会原样露出管道符）');
    c.ok(/function inlineEmphasis/.test(view), '★ 行内强调与链接共用一套转义（代码块里的标记不被误伤）');

    const callSites = (ui.match(/renderMessageText\(message\.text\)/g) || []).length;
    c.ok(callSites >= 2, '两处消息渲染都改用 renderMessageText（用户气泡 + AI 气泡）', 'count=' + callSites);
    c.ok(!/whitespace-pre-wrap">\$\{escapeHtml\(message\.text\)\}/.test(ui),
        '★ 旧的纯文本渲染已被替换（否则 Markdown 不生效）');

    c.ok(/<scene>/.test(ui), '剥离独占行的 <scene> 标记');
    c.ok(/syncSceneHint|__galgameSceneHint|sceneHint/.test(mods) || /setPromptHint/.test(mods),
        'mod 系统提供 system 提示词注入（场景切换指令靠它送达模型）');
}

/** 检查工具自身：样本含参数默认值 {}、字符串 '}'、模板串 ${}，源码抽取必须能处理真实 JS */
async function caseCheckSourceTools(c) {
    const sample = [
        'function plain(a) { return a; }',
        "async function defaults(opts = {}, cb = () => {}) { const s = '}'; return s; }",
        'function tpl(v) { return \u0060x${v ? \'{}\' : \'}\'}y\u0060; }',
        'function re(x) { return /filename="?([^";]+)"?/.test(x) && /}{/.test(x); }',
        'function nested(v) { return \u0060a${v ? \u0060b${v}\u0060 : \'c\'}d\u0060; }',
        "class Foo extends Bar { m() { return '}'; } }",
    ].join('\n');

    const fn = extractFunction(sample, 'defaults');
    c.ok(fn.startsWith('async function defaults(') && fn.includes("const s = '}'") && fn.trim().endsWith('}'),
        '★ extractFunction：async + 默认参数 {} + 字符串里的 } 都能完整取出', JSON.stringify(fn));

    const tpl = extractFunction(sample, 'tpl');
    c.ok(tpl.includes('x${v ?') && tpl.trim().endsWith('}'),
        '★ extractFunction：模板串里的 ${} 不影响花括号配对', JSON.stringify(tpl));

    const reFn = extractFunction(sample, 're');
    c.ok(reFn.includes('/filename="?([^";]+)"?/') && reFn.includes('/}{/') && reFn.trim().endsWith('}'),
        '★ extractFunction：正则字面量里的引号/花括号不会带跑配对', JSON.stringify(reFn));

    const nested = extractFunction(sample, 'nested');
    c.ok(nested.includes('\u0060a${v ?') && nested.includes('d\u0060; }') && nested.trim().endsWith('}'),
        '★ extractFunction：模板串里的嵌套模板 / ${} 不会提前截断', JSON.stringify(nested));

    const cls = extractClass(sample, 'Foo');
    c.ok(cls.startsWith('class Foo') && cls.includes("return '}'") && cls.trim().endsWith('}'),
        '★ extractClass：类体内的字符串 } 不会截断', JSON.stringify(cls));

    const stripped = stripComments('// line\nconst x=1; /* block */\nconst y=2;');
    c.ok(stripped.includes('const x=1;') && stripped.includes('const y=2;') && !stripped.includes('//') && !stripped.includes('/*'),
        'stripComments：去掉行注释与块注释，保留代码');

    const sandbox = makeVmSandbox({ x: 2 });
    c.ok(vm.runInContext('x + 3', sandbox) === 5, 'makeVmSandbox：提供可执行的 VM 上下文');

    // 元检查：不允许检查脚本再各自复制这份工具（复制品正是花括号 bug 的来源）
    const scriptDir = path.join(ROOT, 'scripts');
    const offenders = readdirSync(scriptDir)
        .filter((f) => f.endsWith('.mjs') && f !== 'check-source.mjs')
        .filter((f) => /function\s+extractFn|function\s+extractClassFrom|const\s+stripCommentsOf\s*=/.test(readFileSync(path.join(scriptDir, f), 'utf8')));
    c.ok(offenders.length === 0, '★ 检查脚本不再各自实现 extractFn / extractClass / stripComments', offenders.join(', '));
}

// 6. CSS 分层：基础样式层里不得有「注定输给覆盖层」的声明
// base.css 先加载，覆盖层在后且普遍带 html.rd 前缀与 !important；同权重靠后者胜，
// 基础层里有些声明永远轮不到生效（看着能改、改了没反应），应在写下时就被挡住。
async function caseCssLayers(c) {
    const html = readFileSync(HTML_FILE, 'utf8');
    c.ok(!/<style[\s>]/.test(html), '★ index.html 里没有内联 <style>（样式统一住 web/css/）');

    const order = [...html.matchAll(/<link rel="stylesheet" href="\/css\/([^"]+)">/g)].map((m) => m[1]);
    const layers = ['themes.css', 'achievements.css', 'redesign.css', 'layout-full.css', 'pages-luxe.css'];
    // tailwind.css 必须收口：.hidden 等工具类要压过组件类自带的 display（同权重靠后胜）。
    c.ok(order[0] === 'base.css' && order[order.length - 1] === 'tailwind.css' && layers.every((f) => order.indexOf(f) > 0),
        '★ 加载顺序：base.css 打头，四份覆盖层在其后，tailwind.css 收口', order.join(' → '));

    const layerCss = readFileSync(path.join(ROOT, 'web', 'css', 'base.css'), 'utf8');
    const external = layers.map((f) => ({ file: f, css: readFileSync(path.join(ROOT, 'web', 'css', f), 'utf8') }));

    const deadRules = findFullyOverriddenRules(layerCss, external);
    c.ok(deadRules.length === 0,
        '★ 基础样式层里没有整条被覆盖层压掉的规则（删了也看不出差别，改了更看不出）',
        deadRules.slice(0, 5).map((d) => 'L' + d.line + ' ' + d.selector).join(' | '));

    // 整条规则没死，里面的某条声明仍可能死 —— 那正是"改了这里没反应"的最小单位。
    const deadDecls = findOverriddenDeclarations(layerCss, external);
    c.ok(deadDecls.length === 0,
        '★ 基础样式层里没有注定输给覆盖层的声明（' + deadDecls.length + ' 处）',
        deadDecls.slice(0, 5).map((d) => 'L' + d.line + ' ' + d.selector + ' { ' + d.prop + ' }').join(' | '));

    // 自测：注释后的声明不能被丢掉，否则带 z-index 的规则会被误判为死规则
    const synthetic = findFullyOverriddenRules(
        '.x { /* 说明：z-index 必须压过别的层 */ z-index: 9 !important; color: red; }',
        [{ file: 'x.css', css: 'html.rd .x { color: blue !important; }' }]
    );
    c.ok(synthetic.length === 0, '★ 自测：注释后面的声明不会被丢掉（否则会误删带 z-index 的规则）', JSON.stringify(synthetic));
    const overridden = findFullyOverriddenRules(
        '.y { color: red; }',
        [{ file: 'x.css', css: 'html.rd .y { color: blue !important; }' }]
    );
    c.ok(overridden.length === 1, '自测：真被整条覆盖的规则能被认出来', JSON.stringify(overridden));

    // 自测：只死一半的规则要报出**那一条声明**，不能把整条规则算死
    const halfDead = findOverriddenDeclarations(
        '.z { color: red; flex: none; }',
        [{ file: 'x.css', css: 'html.rd .z { color: blue !important; }' }]
    );
    c.ok(halfDead.length === 1 && halfDead[0].prop === 'color',
        '自测：只被覆盖一部分的规则只报被覆盖的声明', JSON.stringify(halfDead));
}

/** router.js 的包装依赖入口脚本先于它加载、init.js 在它之后：顺序一变，页面切换就会静默不写 URL。 */
async function caseRouterLoadOrder(c) {
    const html = readFileSync(HTML_FILE, 'utf8');
    const order = [...html.matchAll(/<script[^>]*\bsrc="\/js\/([^"]+)"/g)].map((m) => m[1]);
    const at = (name) => order.indexOf(name);
    const router = at('router.js');
    c.ok(router >= 0, 'index.html 引入 router.js');
    c.ok(router < at('init.js'),
        '★ router.js 必须排在 init.js 之前（init 末尾调用 applyInitial）');
    // 这些文件承载 router.js 包装的入口；晚于 router.js 加载会让包装捕不到原函数，地址栏静默不同步。
    const wrappedIn = ['favorites.js', 'settings.js', 'diary.js', 'memory-page.js',
        'ui.js', 'conversations.js', 'achievements.js', 'mod-market.js'];
    const late = wrappedIn.filter((name) => at(name) < 0 || at(name) > router);
    c.ok(late.length === 0,
        'router.js 在被包装入口之后加载',
        late.join('、') + ' 未在 router.js 之前引入');
}

// 7. 前后端错误边界（AGENTS.md D24）
// 这条边界只有写成可判定的检查才守得住 —— 否则下一次"顺手加一句提示"就把页签导航
// 又写回 Go 里，而那句话会随界面改动变成谎言。
async function caseErrorBoundary(c) {
    const SERVER_DIR = path.join(ROOT, 'server', 'internal');
    const goFiles = [];
    const walk = (dir) => {
        for (const entry of readdirSync(dir, { withFileTypes: true })) {
            const full = path.join(dir, entry.name);
            if (entry.isDirectory()) walk(full);
            else if (entry.name.endsWith('.go') && !entry.name.endsWith('_test.go')) goFiles.push(full);
        }
    };
    walk(SERVER_DIR);

    // 允许写用户导航文案的例外（读者分别是模型 / 服务端自渲染的登录页）。
    // 只列实际会命中的文件 —— 空例外等于给将来的违规留后门，所以新加例外必须有命中的
    // 理由，并在 AGENTS.md D24 的例外说明里同步。
    // plugin/host.go 已不在例外里：它的失败原因落在插件卡片上（给用户读），
    // 而前端已按 PLUGIN_NOT_ENABLED 生成了同一句文案 —— 后端那份是 D24 第五条禁止的重复。
    const NAV_COPY_EXCEPTIONS = {
        'httpapi/agent.go': 'agentDisabledMessage 会随工具结果回灌给模型读',
        'httpapi/pcui.go': 'activity 端点的关闭说明随结果回给调用方 / 模型读',
        'httpapi/server.go': '登录响应由服务端自渲染的 login.go 直接显示',
    };

    // 例外清单必须每条都真命中：留一条不命中的例外，等于给将来的违规开一个静默放行的口子。
    for (const [rel, why] of Object.entries(NAV_COPY_EXCEPTIONS)) {
        const full = path.join(SERVER_DIR, rel);
        let src = '';
        try { src = readFileSync(full, 'utf8'); } catch { src = ''; }
        const hit = src.split('\n').some((line) => !line.trim().startsWith('//')
            && [...line.matchAll(/"([^"\n]*)"/g)].some((m) => /设置\s*(→|->)\s*/.test(m[1])));
        c.ok(hit, `例外「${rel}」确实命中导航文案（否则该例外应删除）`, why);
    }

    const offenders = [];
    for (const file of goFiles) {
        const rel = path.relative(SERVER_DIR, file).replace(/\\/g, '/');
        if (NAV_COPY_EXCEPTIONS[rel]) continue;
        readFileSync(file, 'utf8').split('\n').forEach((line, index) => {
            if (line.trim().startsWith('//')) return;
            // 只看字符串字面量：注释里讨论页签不算违规。
            const literals = [...line.matchAll(/"([^"\n]*)"/g)].map((m) => m[1]);
            if (literals.some((text) => /设置\s*(→|->)\s*/.test(text))) {
                offenders.push(rel + ':' + (index + 1));
            }
        });
    }
    c.ok(offenders.length === 0,
        '★ 后端不写用户导航文案（D24：页面路径是前端知识）',
        offenders.join('、'));

    // 前端必须优先读码：顺序写反了，后端给码也白给。
    const coreChat = readFileSync(path.join(JS_DIR, 'core-chat.js'), 'utf8');
    c.ok(/const explicitCode = String\(payload\?\.code \|\| ''\)\.trim\(\);\s*\n\s*if \(explicitCode\) return explicitCode;/
        .test(coreChat), '★ 前端优先读服务端给的 code，读不到才按文本反猜（D24）');

    // 代理出口必须把 payload 传下去：丢在中间层等于让码在链路里消失。
    const coreRelay = readFileSync(path.join(JS_DIR, 'core-relay.js'), 'utf8');
    c.ok(/inferApiErrorCode\(status, result\?\.payload \|\| null, message\)/.test(coreRelay),
        '★ 代理出口把 payload（含 code）传给错误分类（D24）');

    // 请求层只能有一份：超时/中止的区分写错一处，就会把"用户点停止"当成超时静默吞掉。
    const requestLayer = readFileSync(path.join(JS_DIR, 'request-json.js'), 'utf8');
    c.ok(/async function fetchWithTimeout\(/.test(requestLayer), '统一请求层存在');
    c.ok(!/async function fetchWithTimeout\(/.test(readFileSync(path.join(JS_DIR, 'asr.js'), 'utf8')),
        '★ fetchWithTimeout 只有一份实现（asr.js 不再重复定义）');

    // 服务端插件的装载失败必须落到插件页：只写日志的话，用户启用了插件、接口却 404，
    // 界面上一句话都没有（D20 要求"说清楚：哪个插件、为什么、下一步做什么"）。
    const pluginsJs = readFileSync(path.join(JS_DIR, 'plugins.js'), 'utf8');
    c.ok(/data\.serverRoutes|routes\s*=\s*data\.serverRoutes/.test(pluginsJs),
        '★ 插件页读取服务端半边装载状态（serverRoutes）');
    c.ok(/PLUGIN_NOT_ENABLED/.test(pluginsJs) && /PLUGIN_ALREADY_INSTALLED/.test(pluginsJs),
        '★ 插件页按服务端给的码选措辞（D24）');
}

// 密钥输入框不能用 type=password：Chrome 的密码管理器会把 password 字段的值当站点密码
// 保存，旁边最近的文本框还会被当成用户名（API Key 会进浏览器密码库并随账号同步）。
// 真正的访问密码字段（authNewPwd / authNewPwd2）仍用 password —— 让浏览器保存它属于正常需求。
async function caseSecretInputs(c) {
    const files = [HTML_FILE, ...readdirSync(JS_DIR).filter((n) => n.endsWith('.js')).map((n) => path.join(JS_DIR, n))];
    const passwordIds = [];
    const tags = [];
    for (const file of files) {
        const text = readFileSync(file, 'utf8');
        for (const m of text.matchAll(/<input\b[^>]*>/g)) {
            const tag = m[0];
            tags.push(tag);
            if (!/\btype\s*=\s*["']password["']/.test(tag)) continue;
            passwordIds.push((tag.match(/\bid\s*=\s*["']([^"']+)["']/) || [])[1] || '(无 id)');
        }
    }
    // 访问密码字段（设置 / 修改 / 清除 / 局域网接收 / 手机启动解锁）用 password 是正常的：
    // 它们本来就是让浏览器记住的登录密码。除这些之外的 password 字段一律违规 —— API Key 不能这么存。
    const ACCESS_PASSWORD_IDS = new Set([
        'authNewPwd', 'authNewPwd2', 'authClearPwd', 'lanReceivePwd', 'elainaUnlockPwd',
    ]);
    c.ok(passwordIds.every((id) => ACCESS_PASSWORD_IDS.has(id)),
        '只有访问密码字段用 type=password（密钥字段用 text + CSS 掩码）',
        passwordIds.join(', '));
    c.ok(tags.some((tag) => /\bclass\s*=\s*["'][^"']*\bsecret-input\b/.test(tag)),
        '密钥输入框带 secret-input 掩码类');
    const css = readFileSync(path.join(ROOT, 'web', 'css', 'base.css'), 'utf8');
    c.ok(/\.secret-input\s*\{[^}]*-webkit-text-security\s*:\s*disc/.test(css),
        'secret-input 有 -webkit-text-security: disc 掩码');
}

// 8. 类型检查（JSDoc + tsc --noEmit）
// 只对带 // @ts-check 的文件生效（checkJs 默认关），不产出任何文件。
// tsc 按 AGENTS.md D23 放仓库外（%TOOLS%/10-typescript）：没有工具链时环境性跳过。
async function caseTypeCheck(c) {
    const toolsDir = process.env.ELAINA_TOOLS_DIR || path.join(ROOT, '..', 'ElainaChat-tools');
    const tscBin = [
        process.env.ELAINA_TSC || '',
        path.join(toolsDir, '10-typescript', 'node_modules', 'typescript', 'bin', 'tsc'),
    ].filter(Boolean).find((p) => existsSync(p));
    if (!tscBin) {
        c.ok(true, '（环境性跳过）未找到 typescript：安装到 %TOOLS%/10-typescript 或设 ELAINA_TSC 后跑 tsc --noEmit');
        return;
    }
    c.ok(existsSync(path.join(ROOT, 'jsconfig.json')), 'jsconfig.json 存在');
    const res = spawnSync(process.execPath, [tscBin, '-p', path.join(ROOT, 'jsconfig.json'), '--noEmit'], {
        cwd: ROOT, encoding: 'utf8', timeout: 180000,
    });
    const out = String(res.stdout || '') + String(res.stderr || '');
    c.ok(res.status === 0, '★ tsc --noEmit 通过（jsconfig 指向的 @ts-check 文件无类型错误）',
        out.trim() ? out.trim().split('\n').slice(0, 12).join('\n') : (res.error ? String(res.error) : ''));
}

await runChecks({
    title: '前端结构（DOM 引用 / 内联脚本 / Store 键 / 消息渲染）',
    usage: 'node scripts/check-frontend.mjs',
    cases: [
        { name: 'DOM 引用落地', fn: caseDomRefs },
        { name: '内联脚本语法', fn: caseInlineScripts },
        { name: 'Store 键白名单', fn: caseStoreKeys },
        { name: '消息渲染', fn: caseMessageRender },
        { name: '路由加载顺序', fn: caseRouterLoadOrder },
        { name: '检查工具自身（源码抽取）', fn: caseCheckSourceTools },
        { name: 'CSS 分层（基础层不得被覆盖层压掉）', fn: caseCssLayers },
        { name: '前后端错误边界（D24）', fn: caseErrorBoundary },
        { name: '密钥输入框掩码', fn: caseSecretInputs },
        { name: '类型检查（JSDoc + tsc --noEmit）', fn: caseTypeCheck },
    ],
});

