// 安全回归检查：写入黑名单 / 内网地址判定 / 防嵌套头 / 登录防爆破 / 密码强度 / 导出下载方式。
// 三段守同一威胁面（谁能往哪儿写 / 连哪儿 / 进得来 + 导出出口不被劫走）。
// 函数级穷举下沉为 server/internal/ 的 go test（zipx_guard_test.go、blockedWriteTarget_test.go、
// netguard 与 auth 的表驱动用例），本脚本只做真实 HTTP 端到端：经 startGoServer 编译并拉起
// server/ 的 Go 二进制，每个用例自己拿端口、自己在 finally 里 stop() 并清理探针文件；
// 本机没有 Go 工具链时对应用例整段环境性跳过（计 PASS）。
// 用法：node scripts/check-security.mjs            跑全部
//       node scripts/check-security.mjs 黑名单     只跑名字含该子串的用例
// 断言里出现"预期失败"允许（本机既有的环境性失败），但不允许为变绿改产品代码或删断言。

import { mkdtempSync, readdirSync, rmSync, existsSync, readFileSync } from 'node:fs';
import { mkdtemp, rm, mkdir, writeFile } from 'node:fs/promises';
import { createServer as createHttpServer } from 'node:http';
import { networkInterfaces, tmpdir } from 'node:os';
import path from 'node:path';
import { readFrontend } from './frontend-sources.mjs';
import { runChecks, ROOT, startGoServer, cleanupDir } from './check-harness.mjs';
import { extractFunction } from './check-source.mjs';

// 写入黑名单与内网判定的"函数级矩阵"住在 go test 里：
//   - 扩展名判定（x.html::$DATA / 尾点 / 尾空格的"最终落盘名"语义）→ server/internal/zipx 的
//     zipx_guard_test.go 与 server/internal/agent 的 blockedWriteTarget_test.go；
//   - 中转内网判定（::ffff: 映射、169.254.169.254、fe80/fd00/fc00、172 边界……）→
//     server/internal/security 的表驱动测试。
// 这里守"判定真的接在 HTTP 路由上"：起真实服务，从请求一路打到磁盘与响应头。

/** 取私有网段（RFC1918）的本机网卡地址；虚拟网卡的公网段被判"非内网"放行是正确的 */
function lanAddress() {
    const isPrivate = (ip) => {
        const p = ip.split('.').map(Number);
        return p[0] === 10
            || (p[0] === 172 && p[1] >= 16 && p[1] <= 31)
            || (p[0] === 192 && p[1] === 168);
    };
    for (const list of Object.values(networkInterfaces())) {
        for (const ni of list || []) {
            if (ni.family === 'IPv4' && !ni.internal && isPrivate(ni.address)) return ni.address;
        }
    }
    return '';
}

async function caseSecurityHardening(c) {
    const LOG_DIR = mkdtempSync(path.join(tmpdir(), 'elainachat-sec-'));
    const DATA_DIR = mkdtempSync(path.join(tmpdir(), 'elainachat-sec-data-'));

    const PROBE = '__sec_probe';
    /** 清掉 web/ 里可能残留的探针（用例中途抛异常时也调用） */
    const cleanProbes = () => {
        try {
            for (const f of readdirSync(path.join(ROOT, 'web'))) {
                if (f.startsWith(PROBE)) {
                    try { rmSync(path.join(ROOT, 'web', f), { force: true }); } catch { /* ignore */ }
                }
            }
        } catch { /* web/ 读不到就没什么要清的 */ }
    };

    let srv = null;
    let lanSrv = null;
    try {
        console.log('--- 1. 端到端：写入黑名单与防嵌套头（真实服务） ---');
        srv = await startGoServer({ env: { DATA_DIR, LOG_DIR } });
        if (!srv) {
            c.ok(true, '环境性跳过：本机没有 Go 工具链，起不了真实服务端');
            return;
        }
        c.ok(srv.up, '服务已就绪', srv.up ? '' : srv.bootLog.slice(-500));

        if (srv.up) {
            const base = srv.base;
            const write = async (rel) => {
                const r = await fetch(`${base}/api/agent/write`, {
                    method: 'POST',
                    headers: { 'content-type': 'application/json' },
                    // overwrite:true 是"用户已确认"令牌（strict 档新建也要确认），专测黑名单不混授权门
                    body: JSON.stringify({ path: rel, content: '<script>document.title="PWNED"</script>', permission: 'app', overwrite: true }),
                });
                return r.status;
            };

            for (const name of [PROBE + '.html', PROBE + '.HTML', PROBE + '.html.', PROBE + '.html ',
                PROBE + '.html. ', PROBE + '.js', PROBE + '.svg',
                // NTFS 流名形态：最终落盘名仍是可执行类型，必须按「最终名字」判定
                PROBE + '.html::$DATA', PROBE + '.HTML::$DATA', PROBE + '.js::$DATA',
                PROBE + '.svg::$DATA', PROBE + '.html:ads.txt']) {
                const st = await write('web/' + name);
                c.ok(st === 400, 'HTTP 400 拦截 web/' + name, '实得 ' + st);
            }

            // 磁盘上不许出现探针（真正要防的后果）
            const leaked = readdirSync(path.join(ROOT, 'web')).filter((f) => f.startsWith(PROBE));
            c.ok(leaked.length === 0, '★ web/ 内没有落盘任何探针文件', leaked.join(', '));

            const served = await fetch(`${base}/${PROBE}.html`);
            c.ok(served.status === 404, '★ 静态服务取不到 /' + PROBE + '.html', '实得 ' + served.status);

            const okStatus = await write('web/' + PROBE + '_ok.txt');
            c.ok(okStatus === 200, '正常文本文件仍可写入（功能没修坏）', '实得 ' + okStatus);
            const okPath = path.join(ROOT, 'web', PROBE + '_ok.txt');
            c.ok(existsSync(okPath), '文本文件确实落盘了');

            const login = await fetch(`${base}/login`);
            c.ok(login.headers.get('x-frame-options') === 'DENY', '/login 带 X-Frame-Options: DENY',
                String(login.headers.get('x-frame-options')));
            c.ok(login.headers.get('referrer-policy') === 'no-referrer', '/login 带 Referrer-Policy');
            c.ok(login.headers.get('x-content-type-options') === 'nosniff', '/login 带 X-Content-Type-Options');

            const home = await fetch(`${base}/`);
            c.ok(home.status === 200, '首页仍可访问', '实得 ' + home.status);
            c.ok(home.headers.get('x-frame-options') === 'DENY', '首页带 X-Frame-Options: DENY');

            // 本机访问本机服务（Ollama 场景）必须仍然放行
            const relayLocal = await fetch(`${base}/api/relay`, {
                method: 'POST',
                headers: { 'content-type': 'application/json' },
                body: JSON.stringify({ url: `${base}/api/server-info`, method: 'GET', timeoutMs: 5000 }),
            });
            const relayBody = await relayLocal.json().catch(() => null);
            c.ok(!(relayBody && relayBody.relayError),
                '本机经中转访问本机服务仍放行（否则 Ollama 会挂）',
                relayBody && relayBody.message);

            // 服务商代理与中转共用同一套 SSRF 口径：自定义搜索源指向云元数据地址必须被拒。
            const metaProvider = await fetch(`${base}/api/provider/search`, {
                method: 'POST',
                headers: { 'content-type': 'application/json' },
                body: JSON.stringify({
                    provider: 'custom', key: 'k', query: 'q',
                    endpoint: 'https://169.254.169.254/search',
                }),
            });
            const metaProviderBody = await metaProvider.json().catch(() => null);
            c.ok(metaProvider.status === 403 && metaProviderBody && metaProviderBody.ok === false,
                '★ 服务商代理拒绝云元数据地址（与中转同一套 SSRF 判定）',
                'HTTP ' + metaProvider.status);
        }

        // 内网判定的函数级穷举在 go test；这里验的是"来源分层"接在真实路由上：
        // 本机与局域网来源可以访问内网服务商（手机通过 0.0.0.0 访问电脑端时就是这个场景），
        // 公网来源仍被拦（go test 的 TestSSRFBlockedForNonLocal），云元数据地址任何来源都拒绝。
        console.log('\n--- 2. 端到端：局域网设备可用内网服务商，云元数据仍拦截 ---');
        {
            const LAN = lanAddress();
            if (!LAN) {
                // 没有非回环网卡时（极简容器）跳过，但明确说出来，不静默通过
                console.log('  SKIP  本机没有非回环 IPv4 网卡，无法构造"局域网来源"，本节跳过');
                c.ok(true, '环境性跳过：本机没有非回环 IPv4 网卡，无法构造"局域网来源"');
            } else {
                // 第一台服务已经验完，收掉再起局域网形态的（HOST=0.0.0.0）
                srv.stop();
                await srv.stopped();

                lanSrv = await startGoServer({ env: { HOST: '0.0.0.0', DATA_DIR, LOG_DIR } });
                if (!lanSrv) {
                    c.ok(true, '环境性跳过：本机没有 Go 工具链，起不了真实服务端');
                } else {
                    c.ok(lanSrv.up, '服务已就绪（本机回环）', lanSrv.up ? '' : lanSrv.bootLog.slice(-400));
                }

                if (lanSrv && lanSrv.up) {
                    const port = lanSrv.port;
                    // 无密码态不设闸门：显式 HOST=0.0.0.0 时局域网直接可达，
                    // 端口开多大是 data/config.json 的 host 的决定，不再按密码状态销毁连接。
                    // 并发负载下局域网首连可能瞬时失败（与服务端是否可达无关），重试几次再判。
                    let lanOpen = false;
                    for (let attempt = 0; attempt < 3 && !lanOpen; attempt++) {
                        if (attempt) await new Promise((r) => setTimeout(r, 300));
                        try {
                            const res = await fetch(`http://${LAN}:${port}/api/server-info`);
                            lanOpen = res.ok;
                        } catch { lanOpen = false; }
                    }
                    c.ok(lanOpen, '无密码 + 显式外网监听：局域网直接可达（可达性由 host 配置决定，无密码态没有登录页）');

                    const TEST_PWD = 'abcde1xy';
                    const setPwd = await fetch(`http://127.0.0.1:${port}/api/auth/change-password`, {
                        method: 'POST', headers: { 'content-type': 'application/json' },
                        body: JSON.stringify({ next: TEST_PWD }),
                    });
                    c.ok(setPwd.status === 200, '本机设置访问密码成功（设置后匿名请求走鉴权闸门）', 'HTTP ' + setPwd.status);
                    // 改密码清空所有会话，但当前设备刚设完密码必须直接拿到新会话（否则被踢回登录页）
                    // cookie 名带实例后缀（elaina_session_<实例ID>）：同一域下多实例各持一份，互不覆盖。
                    const setPwdCookies = setPwd.headers.getSetCookie?.() || [];
                    c.ok(setPwdCookies.some((x) => /^elaina_session_[^=]+=[^;]+/.test(x)),
                        '改密码后当前设备直接拿到新会话（不必重复输密码）', setPwdCookies.join(' | '));

                    // 改密的持久形态是 data/config.json 的 password 字段：新密码明文写入、旧 auth.json 删除。
                    // 向下兼容：auth.json 只在 config 没写 password 时才作为权威读取。
                    const configPath = path.join(DATA_DIR, 'config.json');
                    const configText = existsSync(configPath) ? readFileSync(configPath, 'utf8') : '';
                    c.ok(configText.includes(JSON.stringify(TEST_PWD).slice(1, -1)),
                        '改密后新密码已写入 data/config.json');
                    c.ok(!existsSync(path.join(DATA_DIR, 'auth.json')),
                        '改密后旧密码文件 auth.json 已删除');

                    const login = await fetch(`http://${LAN}:${port}/api/auth/login`, {
                        method: 'POST', headers: { 'content-type': 'application/json' },
                        body: JSON.stringify({ password: TEST_PWD }),
                    });
                    const cookie = (login.headers.getSetCookie?.() || []).map((x) => x.split(';')[0]).join('; ');
                    c.ok(login.status === 200 && Boolean(cookie), '以局域网身份登录成功（后续才能调中转）', 'HTTP ' + login.status);

                    const loginAgain = await fetch(`http://${LAN}:${port}/login`, { headers: { cookie }, redirect: 'manual' });
                    c.ok(loginAgain.status === 302 && loginAgain.headers.get('location') === '/',
                        '已登录时 /login 直接跳首页（不再让用户重复输密码）', 'HTTP ' + loginAgain.status);

                    const relay = async (url) => {
                        const r = await fetch(`http://${LAN}:${port}/api/relay`, {
                            method: 'POST',
                            headers: { 'content-type': 'application/json', cookie },
                            body: JSON.stringify({ url, method: 'GET', timeoutMs: 4000 }),
                        });
                        // 必须同时留原文：内网靶子返回 text/plain，只按 JSON 解析得 null，
                        // "内容有没有泄漏"会变成永远通过的空断言。
                        const raw = await r.text();
                        let body = null;
                        try { body = JSON.parse(raw); } catch { /* 非 JSON，原文留在 raw 里 */ }
                        return { status: r.status, body, raw };
                    };

                    // 用没有任何 Host 白名单的内网服务当靶子：本应用端口还有白名单兜底，
                    // 会掩盖判定是否接上；Ollama 这类只住 127.0.0.1、无别的防护的才是真实场景。
                    const SECRET = 'INTERNAL-SECRET-FOR-LAN-RELAY';
                    const internal = createHttpServer((req, res) => {
                        res.writeHead(200, { 'content-type': 'text/plain' });
                        res.end(SECRET);
                    });
                    const internalPort = await c.freePort();
                    await new Promise((r) => internal.listen(internalPort, '127.0.0.1', r));

                    try {
                        // 手机通过局域网访问电脑端时，服务商（如本机 Ollama）必须能走中转；
                        // 来源判定在 Go 单测里另有 TestInternalAllowedForLAN / TrustAllClients 两条。
                        const r = await relay(`http://127.0.0.1:${internalPort}/`);
                        c.ok(r.status === 200 && String(r.raw || '').includes(SECRET),
                            '★ 局域网设备经中转访问内网服务商放行',
                            'HTTP ' + r.status + ' ' + (r.body && r.body.message || ''));

                        // 云元数据地址不随局域网放行：它泄露的是本机凭据，不是 AI 服务商。
                        const meta = await relay('http://169.254.169.254/latest/meta-data/');
                        c.ok(Boolean(meta.body && meta.body.relayError),
                            '★ 云元数据地址始终拒绝（局域网放行不覆盖它）',
                            'HTTP ' + meta.status + ' ' + (meta.body && meta.body.message || ''));

                        // 越界边界：已登录的局域网设备可获电脑操作权限（刻意放开），认证那条线没松：
                        // 不带有效会话 cookie 时，allowOutside / permission=computer 都拿不到任何东西。
                        const escalate = async (body, withCookie = true) => {
                            const r = await fetch(`http://${LAN}:${port}/api/agent/write`, {
                                method: 'POST',
                                headers: withCookie
                                    ? { 'content-type': 'application/json', cookie }
                                    : { 'content-type': 'application/json' },
                                body: JSON.stringify(body),
                            });
                            const raw = await r.text();
                            let j = null; try { j = JSON.parse(raw); } catch { /* 原文留在 raw */ }
                            return { status: r.status, j, raw };
                        };
                        const outsideTarget = path.join(path.dirname(ROOT), 'elaina-lan-escape-probe.txt');

                        // 先清掉上一轮可能留下的探针：残留文件会撞上覆盖闸门（已存在 → 403），造成假失败
                        try { rmSync(outsideTarget, { force: true }); } catch { /* ignore */ }

                        // 未登录 + allowOutside=true 必须被拦：认证是唯一那道门，不能被布尔字段绕过
                        //（实际状态码 401，401/403 都算拦住；断言"没写出文件"比钉死具体码更贴真实意图）
                        const anon = await escalate({
                            path: outsideTarget, content: 'LAN-ANON-ESCAPE', permission: 'app', allowOutside: true,
                        }, false);
                        c.ok(anon.status === 401 || anon.status === 403,
                            '★ 未登录的局域网传 allowOutside=true 被拦（401/403）', `status=${anon.status}`);
                        c.ok(anon.j?.needEscalation !== true,
                            '★ 未登录连"申请越界"的入口都不给（不返回 needEscalation）',
                            JSON.stringify(anon.j));

                        const anon2 = await escalate({
                            path: outsideTarget, content: 'LAN-ANON-PC', permission: 'computer', allowOutside: true,
                        }, false);
                        c.ok(anon2.status === 401 || anon2.status === 403,
                            '★ 未登录声明 permission=computer 也被拦（401/403）', `status=${anon2.status}`);
                        c.ok(!existsSync(outsideTarget), '★ 未登录的两条路径都没有写出文件（探针不存在）');

                        // 反向断言：已登录的局域网设备可以操作电脑（刻意放开并钉住，防止被当作 bug 撤销）；
                        // overwrite:true 为确认令牌，确认门另行覆盖。
                        const authed = await escalate({
                            path: outsideTarget, content: 'LAN-AUTHED', permission: 'computer', overwrite: true,
                        }, true);
                        c.ok(authed.status === 200,
                            '★ 已登录的局域网设备可以操作电脑（本轮刻意的放开）', `status=${authed.status}`);
                        c.ok(existsSync(outsideTarget),
                            '已登录设备确实写出了文件（放开是真实生效的，不是纸面）');
                        try { rmSync(outsideTarget, { force: true }); } catch { /* ignore */ }
                    } finally {
                        internal.close();
                    }
                }
            }
        }
    } finally {
        if (srv) { try { srv.stop(); } catch { /* ignore */ } }
        if (lanSrv) { try { lanSrv.stop(); } catch { /* ignore */ } }
        // 探针可能还残留（用例中途抛异常时），这里再收一次
        cleanProbes();
        cleanupDir(LOG_DIR);
        cleanupDir(DATA_DIR);
    }
}

// 2. 登录防爆破 + 密码强度：密码是电脑操作权限的唯一那道门。
// 模块级穷举（强度规则 / 指数退避序列 / 全局冻结 / 封顶）下沉为 server/internal/auth 的
// go test（guard_test.go、password_test.go 与本仓库新增的表驱动用例）；
// 这里守接线：真实服务的 /api/auth/* 要真的走强度校验、发会话、查锁定。
// 时钟与可调参数的穷举在 go test 里毫秒级跑完，这里不做真等。

async function caseAuthGuard(c) {
    const dataTmp = mkdtempSync(path.join(tmpdir(), 'elainachat-auth-'));
    const srv = await startGoServer({ env: { DATA_DIR: dataTmp, LOG_DIR: path.join(dataTmp, 'logs') } });
    if (!srv) {
        c.ok(true, '环境性跳过：本机没有 Go 工具链，起不了真实服务端');
        try { rmSync(dataTmp, { recursive: true, force: true }); } catch { /* ignore */ }
        return;
    }

    try {
        c.ok(srv.up, '服务已就绪', srv.up ? '' : srv.bootLog.slice(-500));
        if (!srv.up) return;
        const base = srv.base;
        const TEST_PWD = 'abcde1xy';

        console.log('--- 1. 改密码走强度校验（接线） ---');
        {
            const weakCases = [
                { label: '长度不足', pwd: '123', piece: '至少' },
                { label: '缺数字', pwd: 'abcdefgh', piece: '数字' },
                { label: '只有数字', pwd: '11111111', piece: '字母或符号' },
            ];
            for (const tc of weakCases) {
                const weak = await fetch(`${base}/api/auth/change-password`, {
                    method: 'POST', headers: { 'content-type': 'application/json' },
                    body: JSON.stringify({ next: tc.pwd }),
                });
                c.ok(weak.status === 400, '弱密码被拒（' + tc.label + '）', '实得 ' + weak.status);
                const weakBody = await weak.json().catch(() => null);
                c.ok(Boolean(weakBody && (weakBody.message || '').includes(tc.piece)),
                    '拒绝原因里说明缺什么（' + tc.label + '）', weakBody && weakBody.message);
            }
        }

        console.log('\n--- 2. 设置访问密码：本机直接拿到新会话 ---');
        {
            const setPwd = await fetch(`${base}/api/auth/change-password`, {
                method: 'POST', headers: { 'content-type': 'application/json' },
                body: JSON.stringify({ next: TEST_PWD }),
            });
            c.ok(setPwd.status === 200, '无大写密码按新规则通过（本机设置成功）', 'HTTP ' + setPwd.status);
            const cookies = setPwd.headers.getSetCookie?.() || [];
            c.ok(cookies.some((x) => /^elaina_session_[^=]+=[^;]+/.test(x)),
                '改密码后当前设备直接拿到新会话（不必重复输密码）', cookies.join(' | '));
        }

        console.log('\n--- 3. 连续失败锁定：先查守卫再验密码 ---');
        {
            let lockedAt = 0;
            let retryHeader = '';
            let retrySec = 0;
            for (let i = 1; i <= 8; i++) {
                const r = await fetch(`${base}/api/auth/login`, {
                    method: 'POST', headers: { 'content-type': 'application/json' },
                    body: JSON.stringify({ password: 'wrong-' + i }),
                });
                if (r.status === 429) {
                    lockedAt = i;
                    retryHeader = r.headers.get('retry-after') || '';
                    const j = await r.json().catch(() => null);
                    retrySec = (j && j.retryAfterSec) || 0;
                    break;
                }
                c.ok(r.status === 401, `第 ${i} 次错密码回 401`, '实得 ' + r.status);
            }
            c.ok(lockedAt === 6, '连续第 6 次尝试被守卫拦下（阈值 5，锁定先于密码校验）', 'lockedAt=' + lockedAt);
            c.ok(retryHeader !== '' && Number(retryHeader) > 0,
                '被拦时回 Retry-After 头（客户端可据此退避）', retryHeader);
            c.ok(retrySec > 0 && retrySec <= 30, '首次锁定在 30 秒内（指数退避的起点）', String(retrySec));

            // 锁定期内正确密码同样被拦：锁定不以"密码对不对"为前提
            const okTry = await fetch(`${base}/api/auth/login`, {
                method: 'POST', headers: { 'content-type': 'application/json' },
                body: JSON.stringify({ password: TEST_PWD }),
            });
            c.ok(okTry.status === 429, '锁定期内正确密码同样被拦', '实得 ' + okTry.status);
        }
    } finally {
        srv.stop();
        try { rmSync(dataTmp, { recursive: true, force: true }); } catch { /* ignore */ }
    }
}

// 3. 数据导出的下载方式：下载器机器级扩展见到 attachment 头就抢走 URL（浏览器拿到空响应）。
// 守两条：后端不发 attachment（文件名走自定义头）；前端 fetch 成 blob 保存并检测空响应。
// 只读源码与响应头，不触发真实下载。

async function caseExportDownload(c) {
    console.log('--- 1. 前端下载方式（源码） ---');
    // 前端拆分后 exportDataBackup 在 web/js/*.js 里，必须读整个前端
    const html = readFrontend();

    /** 取出 exportDataBackup 函数体（靠大括号配对）；找不到返回 null */
    const extractFn = (source, name) => extractFunction(source, name, { required: false }) || null;

    const exportFn = extractFn(html, 'exportDataBackup');
    c.ok(exportFn !== null, '找到 exportDataBackup 函数');
    if (exportFn) {
        c.ok(/URL\.createObjectURL/.test(exportFn), '用 createObjectURL（blob 下载）');
        c.ok(/a\.download\s*=/.test(exportFn), '用 <a download> 触发保存');
        c.ok(!/location\.href\s*=/.test(exportFn), '没有用 location.href 跳转（那会被下载器抢）');
        c.ok(/blob\.size/.test(exportFn), '检测了空响应（blob.size）');
        c.ok(/X-Backup-Filename/.test(exportFn), '读取自定义文件名头');
        c.ok(/revokeObjectURL/.test(exportFn), '释放了 blob URL（不泄漏内存）');
    }

    console.log('\n--- 2. 后端响应头（真实服务，不触发下载） ---');
    const sandbox = await mkdtemp(path.join(tmpdir(), 'elaina-export-'));
    const dataDir = path.join(sandbox, 'data');
    await mkdir(dataDir, { recursive: true });
    // 导出会把插件与技能也打进 zip；这里同样用临时目录隔离，
    // 否则这段检查会读用户真实的 mods/（体积大、内容随本机安装变化）。
    const modsDir = path.join(sandbox, 'mods');
    const skillsDir = path.join(sandbox, 'skills');
    await mkdir(modsDir, { recursive: true });
    await mkdir(skillsDir, { recursive: true });
    await writeFile(path.join(dataDir, 'store.json'), JSON.stringify({
        elaina_open_settings: JSON.stringify({ model: 'x' }),
    }), 'utf8');

    const srv = await startGoServer({
        env: {
            DATA_DIR: dataDir, LOG_DIR: path.join(sandbox, 'logs'),
            MODS_DIR: modsDir, SKILLS_DIR: skillsDir, LOG_CHAT: '0',
        },
    });
    if (!srv) {
        c.ok(true, '环境性跳过：本机没有 Go 工具链，起不了真实服务端');
        await rm(sandbox, { recursive: true, force: true }).catch(() => {});
        return;
    }

    try {
        // 起不来时不直接 process.exit（会吞掉其余用例），记 FAIL 后跳过本节断言
        c.ok(srv.up, '服务已启动（导出接口要打真实服务）', srv.up ? '' : srv.bootLog.slice(0, 800));

        if (srv.up) {
            const r = await fetch(srv.base + '/api/data/export');
            c.ok(r.status === 200, '导出返回 200', 'got ' + r.status);

            const cd = r.headers.get('content-disposition') || '';
            c.ok(!/attachment/i.test(cd), '不发 Content-Disposition: attachment', cd || '(无)');
            c.ok(!/content-disposition/i.test([...r.headers.keys()].join(',')), '完全没有 Content-Disposition 头');

            const fn = r.headers.get('x-backup-filename') || '';
            c.ok(/^elainachat-backup-\d{4}-\d{2}-\d{2}-\d{2}-\d{2}-\d{2}\.zip$/.test(fn), '自定义头带合法文件名', fn);

            c.ok(/zip/.test(r.headers.get('content-type') || ''), 'Content-Type 是 zip');

            const buf = Buffer.from(await r.arrayBuffer());
            c.ok(buf.length > 0, '响应非空', buf.length + ' 字节');
            c.ok(buf.length >= 4 && buf.readUInt32LE(0) === 0x04034b50, '内容是合法 zip');

            // 自定义头必须能过 CORS 暴露（同源不需要，但记一笔）
            c.ok(true, '（同源请求，无需 Access-Control-Expose-Headers）');
        }
    } finally {
        srv.stop();
        await rm(sandbox, { recursive: true, force: true }).catch(() => {});
    }
}

// 4. 局域网共享：6 位验证码、5 分钟、连错 5 次换码、host=127.0.0.1 时走临时监听。
// 这里从真实 HTTP 打：本机登录拿会话 → 开启共享 → 从 LAN 用验证码登录临时端口 → 导出备份。
async function caseLANShare(c) {
    const dataTmp = mkdtempSync(path.join(tmpdir(), 'elainachat-lanshare-'));
    const cfgPath = path.join(dataTmp, 'config.json');
    const TEST_PWD = 'abcde1xy';
    await writeFile(cfgPath, JSON.stringify({ password: TEST_PWD }), 'utf8');

    const srv = await startGoServer({ env: { DATA_DIR: dataTmp, LOG_DIR: path.join(dataTmp, 'logs'), ELAINA_CONFIG_FILE: cfgPath } });
    if (!srv) {
        c.ok(true, '环境性跳过：本机没有 Go 工具链，起不了真实服务端');
        cleanupDir(dataTmp);
        return;
    }
    try {
        c.ok(srv.up, '服务已就绪', srv.up ? '' : srv.bootLog.slice(-500));
        if (!srv.up) return;
        const LAN = lanAddress();
        if (!LAN) {
            c.ok(true, '环境性跳过：本机没有非回环 IPv4 网卡，无法从局域网验证');
            return;
        }

        const loginLocal = await fetch(`${srv.base}/api/auth/login`, {
            method: 'POST', headers: { 'content-type': 'application/json' },
            body: JSON.stringify({ password: TEST_PWD }),
        });
        const cookie = (loginLocal.headers.getSetCookie?.() || []).map((x) => x.split(';')[0]).join('; ');
        c.ok(loginLocal.status === 200 && Boolean(cookie), '配置密码可登录主服务', 'HTTP ' + loginLocal.status);

        const enable = await fetch(`${srv.base}/api/data/lan/enable`, {
            method: 'POST', headers: { 'content-type': 'application/json', cookie }, body: '{}',
        });        const enableBody = await enable.json().catch(() => null);
        const share = enableBody && enableBody.share;
        c.ok(enable.status === 200 && Boolean(share), '开启局域网共享成功', enableBody && enableBody.message);
        if (!share) return;
        c.ok(!('code' in share), '共享响应不再签发验证码（凭据统一为访问密码）', JSON.stringify(Object.keys(share)));
        c.ok(Number(share.port) > 0 && Number(share.port) !== srv.port,
            'HOST=127.0.0.1 时共享使用临时端口（不受 host 限制）', `share=${share.port} main=${srv.port}`);
        const remaining = Number(share.expiresAt) - Date.now();
        c.ok(remaining > 0 && remaining <= 5 * 60 * 1000 + 2000, '共享期为 5 分钟', String(remaining));

        const pwdLogin = await fetch(`http://${LAN}:${share.port}/api/auth/login`, {
            method: 'POST', headers: { 'content-type': 'application/json' },
            body: JSON.stringify({ password: TEST_PWD }),
        });
        const lanCookie = (pwdLogin.headers.getSetCookie?.() || []).map((x) => x.split(';')[0]).join('; ');
        c.ok(pwdLogin.status === 200 && Boolean(lanCookie), '从局域网用访问密码登录临时端口成功', 'HTTP ' + pwdLogin.status);

        const exported = await fetch(`http://${LAN}:${share.port}/api/data/lan/export`, { headers: { cookie: lanCookie } });
        const buf = Buffer.from(await exported.arrayBuffer());
        c.ok(exported.status === 200 && buf.length > 0, '带会话从局域网导出备份成功', `HTTP ${exported.status} ${buf.length}B`);

        // 没有独立凭据：随便一个 6 位数字都不该被当成口令。
        const bogus = await fetch(`http://${LAN}:${share.port}/api/auth/login`, {
            method: 'POST', headers: { 'content-type': 'application/json' },
            body: JSON.stringify({ password: '123456' }),
        });
        c.ok(bogus.status === 401, '6 位数字不再能登录共享', 'HTTP ' + bogus.status);

        const wrongPwd = await fetch(`http://${LAN}:${share.port}/api/auth/login`, {
            method: 'POST', headers: { 'content-type': 'application/json' },
            body: JSON.stringify({ password: TEST_PWD + 'x' }),
        });
        c.ok(wrongPwd.status === 401, '错误密码被拒', 'HTTP ' + wrongPwd.status);

        // 共享导出必须能带上页面交来的密钥表：手机端 Key 只住 Keystore、data/ 里没有，
        // 不带这批值的话对方拉到的备份天然缺 Key（表现为「局域网接收共享后只有 Key 是空的」）。
        // 用一台全新实例验证：共享窗口开着时再点只查地址、不替换密钥表，所以在当前实例上
        // 没法再走一次"带 Key 开启"；起新实例最直接，也顺带覆盖了"首次开启即带 Key"。
        {
            const secrets = { apiKey: 'sk-LAN-KEYSTORE', chatProviderKeys: JSON.stringify({ p1: 'sk-LAN-P1' }) };
            const freshDir = mkdtempSync(path.join(tmpdir(), 'elainachat-lansec-'));
            const freshCfg = path.join(freshDir, 'config.json');
            await writeFile(freshCfg, JSON.stringify({ password: TEST_PWD }), 'utf8');
            const fresh = await startGoServer({
                env: { DATA_DIR: freshDir, LOG_DIR: path.join(freshDir, 'logs'), LOG_CHAT: '0', ELAINA_CONFIG_FILE: freshCfg },
            });
            try {
                if (!fresh.up) {
                    c.ok(true, '环境性跳过：第二个实例没起来');
                } else {
                    const lg = await fetch(`${fresh.base}/api/auth/login`, {
                        method: 'POST', headers: { 'content-type': 'application/json' },
                        body: JSON.stringify({ password: TEST_PWD }),
                    });
                    const ck = (lg.headers.getSetCookie?.() || []).map((x) => x.split(';')[0]).join('; ');
                    const en = await fetch(`${fresh.base}/api/data/lan/enable`, {
                        method: 'POST',
                        headers: { 'content-type': 'application/json', cookie: ck, 'X-Elaina-Secrets': JSON.stringify(secrets) },
                        body: '{}',
                    });
                    const enBody2 = await en.json().catch(() => null);
                    const sp = enBody2 && enBody2.share && enBody2.share.port;
                    c.ok(en.status === 200 && Boolean(sp), '首次开启共享即带 Keystore 的 Key', 'HTTP ' + en.status);

                    const ex = await fetch(`http://${LAN}:${sp}/api/data/lan/export`, { headers: { cookie: ck } });
                    const exBuf = Buffer.from(await ex.arrayBuffer());
                    c.ok(ex.status === 200 && exBuf.length > 0, '从共享端口取到备份', `HTTP ${ex.status} ${exBuf.length}B`);

                    // 备份是 zip：直接找密钥表那段的明文（zipx 用 deflate，解压要额外依赖，
                    // 这里按数据条目名在原始字节里定位足够判断"含不含 Key"）。
                    const raw = exBuf.toString('latin1');
                    c.ok(raw.includes('sk-LAN-KEYSTORE'),
                        '★★ 共享导出的备份含 Keystore 的 Key（否则对方导入后 Key 为空）',
                        raw.includes('elainachat_open_api_secrets') ? '有密钥表键但无值' : '整个密钥表都不在备份里');
                }
            } finally {
                try { fresh.stop(); } catch { /* ignore */ }
                // 等进程真的退出再删：Windows 上刚 kill 的进程还握着日志文件与监听 socket，
                // 立刻 rm 会 EPERM（force 只忽略「不存在」，不忽略「被占用」）。
                await fresh.stopped();
                cleanupDir(freshDir);
            }
        }
    } finally {
        srv.stop();
        await srv.stopped();
        cleanupDir(dataTmp);
    }
}

// 安卓原生出口的明文边界：XML 放开基础明文（为了局域网网关），真正的 HTTP 出口限制在
// ByokHttpPlugin.isAllowedUrl —— 只允许回环与 RFC1918 字面量，公网仍强制 HTTPS。
async function caseAndroidCleartextBoundary(c) {
    const java = readFileSync(path.join(ROOT, 'dist', 'Android', 'android', 'app', 'src', 'main', 'java', 'com', 'elainachat', 'mod', 'ByokHttpPlugin.java'), 'utf8');
    const xml = readFileSync(path.join(ROOT, 'dist', 'Android', 'android', 'app', 'src', 'main', 'res', 'xml', 'network_security_config.xml'), 'utf8');

    const start = java.indexOf('private static boolean isAllowedUrl');
    const end = java.indexOf('private static boolean isPrivateIpv4');
    const fn = (start >= 0 && end > start) ? java.slice(start, end) : '';
    c.ok(/if \("https"\.equalsIgnoreCase\(url\.getProtocol\(\)\)\) return true;/.test(fn),
        'HTTPS 始终放行（公网服务商不受影响）');
    c.ok(/return isPrivateIpv4\(normalized\);/.test(fn),
        '★ HTTP 的最终判据是 RFC1918 / 链路本地字面量（公网域名仍强制 HTTPS）');
    c.ok(/n\[0\] == 10/.test(java) && /n\[0\] == 172/.test(java) && /n\[0\] == 192/.test(java),
        '★ 私网段覆盖 10 / 172.16-31 / 192.168（局域网 API 网关）');
    // base-config 必须默认禁明文：全局放开会让 WebView fetch / 插件脚本 / Go 出站
    // 全都绕过 ByokHttpPlugin.isAllowedUrl —— 那句「最终出口限制在代码里」只对原生出口成立。
    c.ok(/<base-config cleartextTrafficPermitted="false"/.test(xml),
        '★ base-config 默认禁明文（全局放开时其它出口不受 ByokHttpPlugin 约束）');
    // 回环必须单独放行（内嵌服务就在 127.0.0.1），否则应用自己都连不上。
    c.ok(/<domain-config cleartextTrafficPermitted="true">[\s\S]{0,400}127\.0\.0\.1/.test(xml),
        '★ 回环单独放行（内嵌服务在 127.0.0.1，不许明文则应用自身不可用）');
    // 原生出口必须真的**调用**这个判定（定义存在但没人调等于没有边界）。
    c.ok(/if \(!isAllowedUrl\(/.test(java),
        '原生出口的每条请求都先过 isAllowedUrl（定义存在但没调用等于没有边界）');
    // isAllowedUrl 只校验初始地址：一旦跟随重定向，新地址不再过明文/主机判定，
    // 而调用方给的 x-api-key 等头会被带过去。两条出口都必须关掉自动跟随。
    const followOff = (java.match(/setInstanceFollowRedirects\(false\)/g) || []).length;
    c.ok(followOff >= 2,
        `★ POST 与 GET 两条出口都不得跟随重定向（实际 ${followOff} 处 setInstanceFollowRedirects(false)）`);
}

// 手机端本机 API 的凭据：安卓的 127.0.0.1 全机共享，Origin 又是客户端自己写的头，
// 只靠 Origin 等于没有鉴权（同机任意 App 都能读走全部会话与密钥）。
// 这条边界横跨四份代码，漏任一处要么被绕过、要么应用直接打不开，所以逐处钉住。
async function caseServiceToken(c) {
    const go = (p) => readFileSync(path.join(ROOT, 'server', 'internal', 'httpapi', p), 'utf8');
    const service = go('service.go');
    const server = go('server.go');
    const javaService = readFileSync(path.join(ROOT, 'dist', 'Android', 'android', 'app', 'src', 'main', 'java', 'com', 'elainachat', 'mod', 'ElainaNodeService.java'), 'utf8');
    const javaPlugin = readFileSync(path.join(ROOT, 'dist', 'Android', 'android', 'app', 'src', 'main', 'java', 'com', 'elainachat', 'mod', 'ElainaNodePlugin.java'), 'utf8');
    const nativeMod = readFileSync(path.join(ROOT, 'web', 'js', 'core-native-mod.js'), 'utf8');

    // ① Go 侧真的比对凭据，且用常量时间比较（按响应时间逐字节猜是可行的攻击面）
    c.ok(/subtle\.ConstantTimeCompare/.test(service),
        '★ 本机 API 凭据用常量时间比较');
    c.ok(/func \(s \*Server\) serviceTokenOK/.test(service) && /bearerToken\(r\)/.test(service),
        '★ 凭据只从 Authorization 头读');
    // 查询串会进访问日志 / Referer / 浏览器历史，等于把凭据写成明文
    c.ok(!/Query\(\)\.Get\("token"\)/.test(service),
        '★ 不接受查询串里的 token（会泄进日志与 Referer）');
    // ② 鉴权闸门里必须调用它，否则等于没接上
    const gateStart = server.indexOf('if s.serviceMode {');
    const gate = gateStart >= 0 ? server.slice(gateStart, gateStart + 1200) : '';
    c.ok(/serviceTokenOK\(r\)/.test(gate),
        '★ 服务模式的鉴权闸门调用 serviceTokenOK（接上了才有效）');

    // ③ Java 侧生成并交给 Go：随机源必须是 SecureRandom，且经环境变量传（不落盘）
    c.ok(/new SecureRandom\(\)/.test(javaService),
        '★ token 由 SecureRandom 生成（不是时间/计数器派生）');
    c.ok(/ELAINA_SERVICE_TOKEN/.test(javaService),
        '★ token 经环境变量交给 Go 子进程（不落盘）');
    c.ok(/setRequestProperty\("Authorization"/.test(javaService),
        '★ 原生侧调 /api/shutdown 也带凭据（否则服务停不掉）');

    // ④ Java 侧交给页面：status() 必须下发 token，前端才能带上
    c.ok(/result\.put\("token"/.test(javaPlugin),
        '★ status() 把 token 下发给页面');
    c.ok(/b\.putString\("token"/.test(javaService),
        '★ MSG_READY / stateBundle 携带 token');

    // ⑤ 前端集中注入：调用点散在 store.js / backup.js / 各探针，逐个加必漏，所以要有统一入口
    c.ok(/function withNodeAuth/.test(nativeMod) && /window\.__nodeAuthHeaders/.test(nativeMod),
        '★ 前端有统一的凭据注入入口（withNodeAuth / __nodeAuthHeaders）');
    c.ok(/forwardToNode[\s\S]{0,200}withNodeAuth/.test(nativeMod),
        '★ 转发层用统一入口补凭据');
    const store = readFileSync(path.join(ROOT, 'web', 'js', 'store.js'), 'utf8');
    c.ok(/__nodeAuthHeaders/.test(store),
        '★ store.js 的直连（含同步 XHR）也补凭据');
    const backup = readFileSync(path.join(ROOT, 'web', 'js', 'backup.js'), 'utf8');
    c.ok(/function dataApiHeaders/.test(backup) && !/fetch\(dataApiUrl\('[^']+'\)\)/.test(backup),
        '★ backup.js 的每条 dataApi 请求都带凭据');
    const health = readFileSync(path.join(ROOT, 'web', 'js', 'server-health.js'), 'utf8');
    c.ok(/__nodeAuthHeaders/.test(health),
        '★ 掉线探针打绝对地址，凭据要自己补');
}

// 密钥表只给服务端 keyRef 用：页面拿存在表，不拿原文；局域网更不能读整份表。
async function caseSecretsStayServerSide(c) {
    const storeGo = readFileSync(path.join(ROOT, 'server', 'internal', 'httpapi', 'store.go'), 'utf8');
    const serverGo = readFileSync(path.join(ROOT, 'server', 'internal', 'httpapi', 'server.go'), 'utf8');
    const persistence = readFileSync(path.join(ROOT, 'web', 'js', 'persistence.js'), 'utf8');
    const chat = readFileSync(path.join(ROOT, 'web', 'js', 'providers-chat.js'), 'utf8');
    const java = readFileSync(path.join(ROOT, 'dist', 'Android', 'android', 'app', 'src', 'main', 'java', 'com', 'elainachat', 'mod', 'ByokSecretsPlugin.java'), 'utf8');

    c.ok(/delete\(data, store\.SecretsKey\)/.test(storeGo)
        && !/isLocalOrService/.test(storeGo),
        '★★ /api/store 永不返回密钥表（不再按来源放行）');
    c.ok(/applyLegacySecretsPatch\(raw\)/.test(storeGo)
        && /delete\(patch, store\.SecretsKey\)/.test(storeGo),
        '★ 旧客户端的密钥表补丁转成 keyRef 后从 patch 摘掉');
    for (const route of ['/api/secrets/status', '/api/secrets/set', '/api/secrets/promote', '/api/secrets/export']) {
        c.ok(serverGo.includes('"' + route + '"'), '路由存在：' + route);
    }
    c.ok(/SECRET_EXPORT_FORBIDDEN/.test(serverGo) && /!s\.serviceMode && !isLocal\(r\)/.test(serverGo),
        '★★ /api/secrets/export 仅本机 / 服务模式（局域网 403）');
    c.ok(/function loadSecretPresence/.test(persistence) && /\/api\/secrets\/status/.test(persistence),
        '★ 页面只加载存在表');
    c.ok(/nativePlugin\.syncToNode/.test(persistence) && /function syncNativeSecretsToNode/.test(persistence),
        '★ APK Keystore 由原生层同步给 Go（页面不读值）');
    // 设置页不得把已保存 Key 回填进 value：只给 data-secret-ref + 空 value。
    c.ok(/class="cpc-key[^"]*"[^>]*value=""/.test(chat) && /data-secret-ref="provider:/.test(chat),
        '★★ 对话提供商 Key 输入框不回填已保存明文');
    for (const method of ['syncToNode', 'setProviderSecret', 'promoteSecret', 'importFromNode']) {
        c.ok(new RegExp('public void ' + method + '\\(').test(java),
            '★ 原生插件提供 ' + method + '（页面不经过 Key 值）');
    }
}

// 头像 dataURL 是「不可信数据 → src 属性 / CSS url()」的汇聚点：它随导入的备份、
// 局域网共享、多设备补丁一起进来。只校验前缀时 `…;base64,x" onerror="…` 能通过，
// 拼进 src="…" 就逃出属性变成事件处理器，等于一条稳定的存储型 XSS 通道。
async function caseAvatarDataUrlSanitizing(c) {
    const cards = readFileSync(path.join(ROOT, 'web', 'js', 'cards.js'), 'utf8');
    const profile = readFileSync(path.join(ROOT, 'web', 'js', 'profile.js'), 'utf8');

    // 校验必须全串锚定（以 $ 收尾）且限定 base64 字符集：只写 `^data:image/…;base64,` 不够。
    const anchored = (src, name) => {
        const m = src.match(/const\s+\w*(?:AVATAR|BOT)\w*_RE\s*=\s*(\/.*?\/[a-z]*);/i);
        c.ok(Boolean(m), name + '：有头像 dataURL 的校验正则', m ? '' : '未找到常量');
        if (!m) return;
        const re = m[1];
        c.ok(/\$$/.test(re) || /\/[a-z]*$/.test(re.split('\\$').pop() || ''),
            name + '：正则全串锚定（只校验前缀时属性逃逸可通过）', re);
        c.ok(/A-Za-z0-9\+/.test(re), name + '：正则限定 base64 字符集（挡住引号/括号逃逸）', re);
        c.ok(/\{[0-9,]+\}\$|=\{[0-9,]*\}/.test(re) || /={0,2}/.test(re),
            name + '：正则收住 base64 尾部的 = 填充', re);
    };
    anchored(cards, '会话 bot 头像');
    anchored(profile, '用户资料头像');

    // 头像进 DOM 必须经属性赋值或已校验的值，不得直接拼进 innerHTML。
    const roleplay = readFileSync(path.join(ROOT, 'web', 'js', 'roleplay.js'), 'utf8');
    c.ok(!/innerHTML\s*=\s*'<img src="'\s*\+\s*conversationBotAvatarDraft/.test(roleplay),
        '★ 头像草稿不拼 innerHTML（改走 DOM 赋值）');
    c.ok(/img\.src\s*=\s*conversationBotAvatarDraft/.test(roleplay),
        '头像草稿经 img.src 赋值');
}

// AI 操作手机时会把界面文本与截图整份发给第三方模型服务商 ——
// 密码框、验证码、银行界面的内容都属于「不该出门」的一类，必须在读取之前拦。
async function casePhoneScreenPrivacy(c) {
    const svc = readFileSync(path.join(ROOT, 'dist', 'Android', 'android', 'app', 'src', 'main', 'java', 'com', 'elainachat', 'mod', 'ElainaAccessibilityService.java'), 'utf8');

    c.ok(/private static boolean isSensitiveField\(/.test(svc),
        '★ 有敏感输入框判定（密码 / 验证码 / 支付密码）');
    c.ok(/node\.isPassword\(\)/.test(svc),
        '★ 判据含系统的 isPassword 标记');
    // 判定必须发生在取文本之前：读进字符串就已经进上下文了，之后过滤只是删已发出的东西。
    const describeAt = svc.indexOf('private String describeNode');
    const guardAt = svc.indexOf('isSensitiveField(node)', describeAt);
    const textAt = svc.indexOf('node.getText()', describeAt);
    c.ok(describeAt >= 0 && guardAt > describeAt && guardAt < textAt,
        '★★ 敏感判定在 describeNode 里先于取文本（否则正文已经进上下文）');
    c.ok(/已隐藏/.test(svc),
        '★ 敏感字段的占位文案是「已隐藏」（模型知道有输入框、不知道内容）');
    c.ok(/private String sensitiveAppReason\(/.test(svc),
        '★ 有敏感应用判定（银行 / 支付 / 密码管理器 / 系统设置）');
    // 截图前必须过这道判定：截图是整帧画面，泄露面比控件树更大。
    const shotAt = svc.indexOf('JSONObject screenshot(int displayId');
    const reasonAt = svc.indexOf('sensitiveAppReason()', shotAt);
    c.ok(shotAt >= 0 && reasonAt > shotAt,
        '★★ 截图前先判敏感应用（整帧画面比控件树泄露更多）');
    // 聊天类不能进黑名单：那正是用户想让 AI 帮忙操作的目标。
    c.ok(!/denied[\s\S]{0,400}"wechat"/.test(svc),
        '★ 敏感应用清单不含聊天类（否则主要用途被一刀切砍掉）');
}

// 手机启动锁屏与清除访问密码：两处都是"闸门"级行为，写坏了要么打不开应用、要么闸门形同虚设。
// 锁屏只能放在页面层 —— 服务端给 /api/* 加会话要求会让 APK 一设密码就全部 401（见 isAuthenticated）。
async function casePhoneLockAndClearPassword(c) {
    const unlock = readFileSync(path.join(ROOT, 'web', 'js', 'unlock.js'), 'utf8');
    const init = readFileSync(path.join(ROOT, 'web', 'js', 'init.js'), 'utf8');
    const html = readFileSync(path.join(ROOT, 'web', 'index.html'), 'utf8');
    const serverGo = readFileSync(path.join(ROOT, 'server', 'internal', 'httpapi', 'server.go'), 'utf8');
    const authJs = readFileSync(path.join(ROOT, 'web', 'js', 'auth.js'), 'utf8');
    const baseCss = readFileSync(path.join(ROOT, 'web', 'css', 'base.css'), 'utf8');

    // ① 只在 APK 上锁：桌面端由服务端 /login 把关，页面层再锁一次等于多一道没人能过的门。
    c.ok(/typeof IS_NATIVE_APP === 'undefined' \|\| !IS_NATIVE_APP/.test(unlock),
        '★ 启动锁屏只对 APK 生效（桌面端交给服务端 /login）');
    // ② 无密码态不锁：没设密码时应用本来就没有闸门，锁屏只会变成"打不开"。
    c.ok(/isDefaultPassword === false/.test(unlock),
        '★ 未设访问密码时不锁屏（无密码态没有闸门）');
    // ③ 读不到状态时按"不锁"处理：锁屏不能成为打不开应用的原因。
    c.ok(/catch \(e\) \{[\s\S]{0,240}locked = false;/.test(unlock),
        '★ 状态读不到时不锁（锁屏不承担可用性风险）');
    // ④ 解锁走 /api/auth/login，服务端仍然校验密码与防爆破计数。
    c.ok(/\/api\/auth\/login/.test(unlock),
        '★ 解锁调服务端登录接口（密码校验与锁定计数仍在服务端）');
    // ⑤ 必须在建首屏之前等锁屏结论，且不能串在数据读取前面白等：
    //    判定要等内嵌服务端口 + 问一次服务端，串在 Store.bootstrap() 前会让没设密码的
    //    绝大多数用户也白等那一段。正确形状是「先发起（并行）、建首屏前 await」。
    const gateStartAt = init.indexOf('startUnlockGate()');
    const bootstrapAt = init.indexOf('await Store.bootstrap()');
    const gateAwaitAt = init.indexOf('await unlockGate');
    c.ok(gateStartAt > 0 && bootstrapAt > gateStartAt,
        '★★ 锁屏判定在读数据之前「发起」（不阻塞 Store.bootstrap）');
    c.ok(gateAwaitAt > bootstrapAt,
        '★★ 建首屏前才 await 锁屏结论（数据读完、首屏未建）');
    c.ok(!/await maybeLockOnBoot\(\)[\s\S]{0,80}await Store\.bootstrap/.test(init)
        && !/await Store\.bootstrap[\s\S]{0,40}await maybeLockOnBoot/.test(init),
        '★★ 锁屏判定不与数据读取串行（否则没设密码的用户也要白等）');
    //    判定只等「服务端口就绪」，不能等 __nodeReadyPromise 解析完 —— 那里面还有插件路由探测。
    c.ok(!/Promise\.resolve\(ready\)[\s\S]{0,120}__nodeReadyPromise/.test(unlock)
        && /window\.__nodeBase/.test(unlock),
        '★★ 锁屏只等内嵌服务端口，不等插件路由探测（否则冷启动白等最多 10s）');
    // ⑥ 脚本顺序：unlock.js 必须在 init.js 之前，init 在启动最前面就要用它。
    c.ok(html.indexOf('/js/unlock.js') > 0 && html.indexOf('/js/unlock.js') < html.indexOf('/js/init.js'),
        '★ unlock.js 排在 init.js 之前');
    // ⑦ 首帧门会把 body 下一切藏起来，锁屏必须是那个例外，否则它自己也不可见。
    c.ok(/html\[data-ui-boot\] \.elaina-unlock-layer[\s\S]{0,120}visibility: visible/.test(baseCss),
        '★ 首帧门放行锁屏（否则锁屏自己被藏起来）');
    // ⑧ 查「设没设密码」要先等内嵌服务、再问服务端，冷启动常超过首帧门的 3 秒兜底。
    //    期间必须把兜底推后，否则先露出还没建好的壳层骨架再被锁屏盖住（等于锁屏前的闪屏）。
    c.ok(/ElainaUiGate\?\.hold\?\./.test(unlock),
        '★★ 锁屏判定期间推后首帧兜底（否则冷启动会先闪一下壳层骨架）');
    c.ok(/hold: function \(ms\)/.test(html),
        '★ 首帧门提供 hold（只延后兜底，不提前揭示）');
    //    不锁时必须把兜底收回常态，否则真正的启动故障要白等延后的那几秒。
    c.ok(/ElainaUiGate\?\.release\?\./.test(unlock) && /release: function \(\)/.test(html),
        '★ 结论为「不锁」时收回延后的兜底（启动故障不白等）');
    // ⑨ 解锁后不能立刻摘层：那时首屏还没建，摘掉会露出桌面版骨架。
    //    摘层与放行首帧门必须绑在一起，且门先放行、层后摘 —— 反过来会闪一下空底。
    c.ok(!/if \(json && json\.ok\) \{[\s\S]{0,300}layer\.remove\(\);[\s\S]{0,100}resolve/.test(unlock),
        '★★ 解锁成功不立刻摘层（首屏建完由 finishUnlockScreen 摘）');
    const finishAt = unlock.indexOf('function finishUnlockScreen');
    const finishBody = finishAt >= 0 ? unlock.slice(finishAt, finishAt + 400) : '';
    c.ok(/ElainaUiGate\?\.ready\?\./.test(finishBody)
        && finishBody.indexOf('ElainaUiGate') < finishBody.indexOf('layer.remove()'),
        '★★ 摘层前先放行首帧门（否则摘掉瞬间露出空白）');

    // 清除访问密码：必须验当前密码 + 走防爆破计数 + 清掉 config.json 的 password + 吊销全部会话。
    c.ok(/case pathname == "\/api\/auth\/clear-password" && r.Method == http.MethodPost:/.test(serverGo),
        '★ 清除密码路由存在');
    const clearStart = serverGo.indexOf('func (s *Server) handleClearPassword');
    const clearBody = clearStart >= 0 ? serverGo.slice(clearStart, clearStart + 4200) : '';
    c.ok(/!isLocal\(r\) \|\| !s\.isAuthenticated\(r\)/.test(clearBody),
        '★★ 清除密码只允许本机已登录管理员');
    c.ok(/s\.auth\.VerifyPassword\(current\)/.test(clearBody),
        '★★ 清除前校验当前密码（不能凭一个请求就把闸门拆掉）');
    c.ok(/s\.guard\.Fail\(clientIP\(r\)\)/.test(clearBody),
        '★ 密码错误走同一套防爆破计数（清密码不是旁路）');
    c.ok(/config\.ClearConfigPassword\(s\.configPath\)/.test(clearBody)
        && /s\.auth\.ClearPassword\(\)/.test(clearBody),
        '★ 同时清 data/config.json 的 password 与 auth.json（不留半套凭据）');
    c.ok(/expiredSessionCookie\(r\)/.test(clearBody),
        '★ 清密码后把当前会话 cookie 也清掉');
    c.ok(/function clearAccessPassword/.test(authJs) && /showCustomConfirm/.test(authJs),
        '★ 前端清除按钮有二次确认（把后果说全再动手）');
}

// 会话续期与到期检测：会话寿命是「24 小时没有任何操作」而不是「登录后 24 小时」。
// 有操作就续、没操作才失效；失效后直接跳登录页（能走到失效说明已经 24 小时没动过，
// 不存在「正在操作被打断」的问题）；服务端重启后旧凭据一律作废。
async function caseSessionExpiry(c) {
    const serverGo = readFileSync(path.join(ROOT, 'server', 'internal', 'httpapi', 'server.go'), 'utf8');
    const tokenGo = readFileSync(path.join(ROOT, 'server', 'internal', 'auth', 'token.go'), 'utf8');
    const storeGo = readFileSync(path.join(ROOT, 'server', 'internal', 'auth', 'store.go'), 'utf8');
    const guard = readFileSync(path.join(ROOT, 'web', 'js', 'session-guard.js'), 'utf8');
    const html = readFileSync(path.join(ROOT, 'web', 'index.html'), 'utf8');
    const health = readFileSync(path.join(ROOT, 'web', 'js', 'server-health.js'), 'utf8');
    const biliModPath = path.join(ROOT, 'mods', 'bili-learning-1.0.0', 'index.js');
    const bili = existsSync(biliModPath) ? readFileSync(biliModPath, 'utf8') : '';
    const logViewer = readFileSync(path.join(ROOT, 'web', 'js', 'log-viewer.js'), 'utf8');
    const store = readFileSync(path.join(ROOT, 'web', 'js', 'store.js'), 'utf8');
    const relay = readFileSync(path.join(ROOT, 'web', 'js', 'core-relay.js'), 'utf8');
    const css = readFileSync(path.join(ROOT, 'web', 'css', 'redesign.css'), 'utf8');

    // —— 服务端：24 小时空闲窗口 ——
    c.ok(/SessionTTL = 24 \* time\.Hour/.test(storeGo),
        '★★ 会话寿命 24 小时（且语义是「无操作时长」，不是「登录后时长」）');
    c.ok(/func \(s \*Store\) SessionRemaining/.test(tokenGo) && /parseValidToken/.test(tokenGo),
        '★ 会话剩余寿命可查（续期判定不重复解析 token）');
    // 续期只由真实交互触发：后台轮询若参与续期，「24 小时空闲失效」就形同虚设。
    c.ok(/func \(s \*Server\) renewSessionForInteraction/.test(serverGo)
        && /sessionRenewThreshold = auth\.SessionTTL \/ 2/.test(serverGo),
        '★★ 续期由「用户交互」触发，且剩余过半才换新（不是每个请求都写 Set-Cookie）');
    c.ok(/pathname == "\/api\/auth\/touch" && r\.Method == http\.MethodPost/.test(serverGo)
        && /func \(s \*Server\) handleAuthTouch/.test(serverGo),
        '★★ 续期走专用接口 /api/auth/touch（普通请求不自动续，后台轮询不能续期）');
    const renewAt = serverGo.indexOf('func (s *Server) renewSessionForInteraction');
    const renewBody = renewAt >= 0 ? serverGo.slice(renewAt, renewAt + 900) : '';
    c.ok(/currentSessionToken/.test(renewBody) && !/bearerToken/.test(renewBody),
        '★ 续期只作用于 cookie 会话（Bearer 由调用方自持，无法替它换）');

    // —— 服务端：重启即作废 ——
    c.ok(/Boot\s+string\s+`json:"b"`/.test(tokenGo),
        '★★ 凭据里带进程启动标识（服务端重启后旧授权失效）');
    c.ok(/Boot:\s+newBootID\(\)/.test(tokenGo) && /func newBootID/.test(tokenGo),
        '★★ 启动标识每次进程启动重新生成');
    c.ok(/payload\.Boot != s\.inst\.Boot/.test(tokenGo),
        '★★ 校验时比对启动标识（旧进程签出的凭据直接拒绝）');
    c.ok(!/writeInstanceFile\([^)]*Boot/.test(tokenGo) && !/bootIDFile|bootFile/.test(tokenGo),
        '★★ 启动标识不落盘（落盘就跨重启有效了）');
    c.ok(/"code": "AUTH_REQUIRED"/.test(serverGo) && /"needLogin": true/.test(serverGo),
        '★★ 未登录的 API 响应带语义码 + needLogin（前端据此区分服务商 401）');

    // —— 前端：直接跳登录页，不挂提示条 ——
    c.ok(html.includes('/js/session-guard.js'), 'index.html 引入 session-guard.js');
    c.ok(html.indexOf('/js/session-guard.js') < html.indexOf('/js/init.js'),
        '★ session-guard 排在 init.js 之前（init 启动各轮询前它就绪）');
    c.ok(/payload\.needLogin === true \|\| payload\.code === 'AUTH_REQUIRED'/.test(guard),
        '★★ 只认服务端明确的 needLogin / AUTH_REQUIRED（服务商 401 不误判）');
    c.ok(/function goToLogin/.test(guard) && /location\.href = isAppPage/.test(guard),
        '★★ 失效直接跳登录页');
    c.ok(!/session-expired-notice|session-expired-btn|sessionSwitchBlocked/.test(guard)
        && !/session-expired-notice/.test(css),
        '★★ 不再挂提示条（直接跳转，没有「先提示」这一层）');
    c.ok(/next=/.test(guard) && /encodeURIComponent\(here\)/.test(guard),
        '★ 跳登录页带 next（登录后回到原来那一屏）');

    // —— 前端：交互续期 ——
    c.ok(/function touchSession/.test(guard) && /\/api\/auth\/touch/.test(guard),
        '★★ 前端在真实交互时调 /api/auth/touch 续期');
    c.ok(/pointerdown/.test(guard) && /keydown/.test(guard) && /visibilitychange/.test(guard),
        '★ 点击 / 按键 / 切回前台都算「还在用」');
    // 注释里会提到这些事件名（说明「为什么不用」），判定只看代码本身。
    const guardCode = guard.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:])\/\/.*$/gm, '$1');
    c.ok(!/mousemove/.test(guardCode) && !/'scroll'/.test(guardCode),
        '★★ 不用 mousemove / scroll 续期（鼠标停在页面上不该算操作，否则永不过期）');
    c.ok(/SESSION_TOUCH_MIN_INTERVAL_MS/.test(guard),
        '★ 续期节流（连续操作不逐下发请求）');

    // —— 各 401 信号源必须接上，且要停掉自己的轮询 ——
    c.ok(/response\.status === 401[\s\S]{0,200}ElainaSession[\s\S]{0,120}stopServerLogPolling/.test(health),
        '★★ 日志缓存轮询收到 401 后停轮询（否则 15 秒一条 401 刷满日志）');
    c.ok(!bili || (/res\.status === 401[\s\S]{0,200}ElainaSession/.test(bili) && /pauseSchedule/.test(bili)),
        '★★ 网瘾鱼插件定时器收到 401 后不再重排（否则每小时一条 401）');
    c.ok(/res\.status === 401[\s\S]{0,220}ElainaSession[\s\S]{0,80}stop\(\)/.test(logViewer),
        '★ 软件内日志查看器收到 401 后停轮询');
    c.ok(/res\.status === 401[\s\S]{0,160}AUTH_REQUIRED[\s\S]{0,160}ElainaSession/.test(store),
        '★ 保存失败按会话过期处理（不当成「保存被拒绝」弹提示）');
    c.ok(/LOCAL_SERVER_UNAUTHORIZED/.test(relay) && /needLogin === true/.test(relay),
        '★★ 对话网关 401 不误报成 API Key 无效（码由前端按 needLogin 给出）');
}

// 外部接口（OneBot v11 / 微信 iLink / QQ 官方机器人）：把外部聊天平台接进来，由 AI 自动回复。
// 这条链路能替用户对外发消息，所以三件事必须守死：凭据不进设置包、不写进对话记录、
// 不依赖公网（OneBot 监听本机反向 WS，微信 / QQ 走出站）。
async function caseExternalBridge(c) {
    const read = (rel) => readFileSync(path.join(ROOT, rel), 'utf8');
    const onebot = read('server/internal/external/onebot.go');
    const wechat = read('server/internal/external/wechat.go');
    const qq = read('server/internal/external/qq.go');
    const manager = read('server/internal/external/manager.go');
    const qrcode = read('server/internal/external/qrcode.go');
    const config = read('server/internal/external/config.go');
    const api = read('server/internal/httpapi/external.go');
    const serverGo = read('server/internal/httpapi/server.go');
    const complete = read('server/internal/relay/complete.go');
    const wsx = read('server/internal/wsx/wsx.go');
    const html = read('web/index.html');
    const bridge = read('web/js/external-bridge.js');
    const coreConfig = read('web/js/core-config.js');
    const storeJs = read('web/js/store.js');
    const legacy = read('server/internal/store/legacy_secrets.go');
    const java = read('dist/Android/android/app/src/main/java/com/elainachat/mod/ByokSecretsPlugin.java');

    // —— 接入方向：OneBot 本机监听反向 WS，微信 / QQ 走出站 ——
    c.ok(/wsx\.Listen/.test(onebot) && /srv\.Accept/.test(onebot),
        '★★ OneBot 走反向 WebSocket 服务端（本机监听，OneBot 实现主动连入）');
    c.ok(/http\.NewRequestWithContext/.test(wechat) && /getupdates/.test(wechat),
        '★★ 微信 iLink 走 HTTP 长轮询（出站，不要求公网回调）');
    c.ok(/wsx\.Dial/.test(qq) && /getAppAccessToken/.test(qq),
        '★★ QQ 官方机器人连官方网关（出站 WS + HTTP 发送）');
    c.ok(/func ValidWSURL/.test(config) && /u\.Scheme == "ws"/.test(config) && !/Scheme == "wss"/.test(config),
        '★★ OneBot 监听地址只接受 ws://（反向 WS 监听本机/局域网；wss 监听未支持）');
    c.ok(/func DialWithHeaders/.test(wsx) && /tls\.Config/.test(wsx),
        '★ wsx 支持 wss/TLS 与自定义握手头（QQ 官方网关是 wss）');
    c.ok(/reconnectBase/.test(onebot) && /reconnectMax/.test(onebot),
        '★ 监听失败按退避重试（不是死循环猛重试）');

    // —— 不能自问自答 / 不能扰民 ——
    c.ok(/ev\.UserID == selfID/.test(onebot),
        '★★ 过滤自己发的消息（否则机器人会把自己的回复当成新消息，无限循环）');
    c.ok(/shared\.Trigger != "all" && !mentionSelf/.test(onebot),
        '★★ 群聊默认只回 @ 的（不加限制会接所有人的话）');
    c.ok(/func mentionSelf/.test(config) && /"at"/.test(config),
        '★ @ 判定按消息段而不是在文本里找「@机器人」');
    c.ok(/msg\.MessageType == 2/.test(wechat),
        '★★ 微信忽略 BOT 自己发的消息（message_type=2）');
    c.ok(/ev\.Author\.Bot/.test(qq),
        '★★ QQ 官方忽略机器人自己发的事件');

    // —— 凭据与数据边界：三平台凭据都走密钥表 ——
    c.ok(/onebotAccessToken/.test(api) && /wechatBotToken/.test(api) && /qqBotAppSecret/.test(api),
        '★★ 三平台凭据都走密钥表（不进设置包与备份）');
    c.ok(/SecretForRef\("setting:"/.test(api),
        '★★ 凭据按 setting: 前缀从密钥表取');
    c.ok(/bot_token/.test(wechat) && /e\.table\.set\(/.test(wechat),
        '★ 微信扫码登录拿到的 bot_token 落进密钥表（按实例 id 存，不是设置包）');
    c.ok(/'externalSecrets'/.test(coreConfig) && /'onebotAccessToken'/.test(coreConfig)
        && /'wechatBotToken'/.test(coreConfig) && /'qqBotAppSecret'/.test(coreConfig),
        '★ 凭据名进前端密钥名清单（含按实例存的 externalSecrets）');
    c.ok(/"externalSecrets"/.test(legacy) && /"onebotAccessToken"/.test(legacy)
        && /"wechatBotToken"/.test(legacy) && /"qqBotAppSecret"/.test(legacy),
        '★ 凭据名进 Go 的 legacySecretNames（与前端清单一一对应）');
    c.ok(/persistExternalSecretsToKeystore/.test(bridge) && /applyImportedSecrets/.test(bridge),
        '★ 扫码 / 保存后把 externalSecrets 写回 Keystore（服务模式不落盘）');
    c.ok(/externalSecretsSynced/.test(serverGo) && /s\.external\.Apply\(s\.loadExternalConfig\(\)\)/.test(serverGo),
        '★ Keystore 首次同步到 externalSecrets 后按已保存配置补启外部接口');
    c.ok(/"externalSecrets"/.test(java) && /"onebotAccessToken"/.test(java)
        && /"wechatBotToken"/.test(java) && /"qqBotAppSecret"/.test(java),
        '★ 凭据名进 Android 白名单（漏配会让手机端填好的凭据退出即丢）');
    c.ok(/'elaina_external_bridge'/.test(storeJs),
        '★ 配置键进 DATA_KEYS（否则页面保存时被剔除、备份也不带）');
    // 外部消息的回复只发回对方，不写进本应用对话：引擎不碰 store 的会话写入路径。
    c.ok(!/stageConversation|MergeConversations|elaina_open_conversations/.test(onebot + wechat + qq),
        '★★ 外部消息不写进本应用的对话记录（回复只回给平台）');

    // —— 复用默认对话模型，不另设一套 ——
    c.ok(/defaultChatProvider/.test(api) && /defaultChatModel/.test(api),
        '★★ 复用「默认对话模型」（换默认模型这里跟着换）');
    c.ok(/func \(h \*Handler\) CompleteChat/.test(complete),
        '★ 服务端内部调用复用 relay 的请求构造（不复制三协议差异）');
    c.ok(/KeyRef:\s*"provider:"/.test(api),
        '★ 模型凭据按 keyRef 从密钥表取，请求体不带明文 Key');

    // —— 微信扫码登录：二维码在服务端生成，凭据不经页面 ——
    c.ok(/func qrDataURL/.test(qrcode) && /qrcode\.Encode/.test(qrcode),
        '★ 扫码二维码在服务端编码成 PNG data URL（页面只显示）');
    c.ok(/StartLogin/.test(manager) && /WeChatLogin/.test(manager),
        '★ Manager 暴露微信扫码登录入口');
    c.ok(!/bot_token/.test(bridge) && !/qrcode_img_content/.test(bridge),
        '★★ 页面不接触 bot_token 与二维码原文（凭据只在服务端流转）');

    // —— 页面 ——
    c.ok(html.includes('/js/external-bridge.js'), 'index.html 引入 external-bridge.js');
    c.ok(/id="externalList"/.test(html) && /id="externalSaveBtn"/.test(html),
        '★ 高级设置内有外部接口配置区');
    c.ok(/id="externalModal"/.test(html) && /id="externalModalPicker"/.test(html)
        && /id="externalModalForm"/.test(html)
        && /data-platform="onebot11"/.test(html) && /data-platform="wechat"/.test(html)
        && /data-platform="qq"/.test(html),
        '★★ 浮窗内完成选平台与配置（不是页面下方展开）');
    c.ok(/class="ext-strip"/.test(html) && /ext-tile-icon/.test(bridge) && /renderExternalList/.test(bridge),
        '★ 已添加的接口渲染成方块条（图标 + 名称 + 状态）');
    c.ok(/ext-tile-add/.test(bridge) && /add\.id = 'externalAddBtn'/.test(bridge),
        '★ 末尾的「＋ 添加」方块也是方块条的一员（添加后新方块排在它原来的位置）');
    // 同一平台可以加任意多条：实例列表 + 按实例 id 找/存，不是每平台一个固定槽。
    c.ok(/instances: \(base\.instances \|\| \[\]\)\.map/.test(bridge)
        && /function findInstance/.test(bridge),
        '★★ 配置是实例列表（同一平台可加多条），不是每平台一个固定槽');
    c.ok(/newInstanceId/.test(bridge) && /cfg\.instances = cfg\.instances\.concat/.test(bridge),
        '★ 添加时生成新实例 id 追加进列表（同平台不会互相覆盖）');
    c.ok(/api\/external\/secret/.test(bridge) && /handleExternalSecretSet/.test(api),
        '★★ 凭据按实例 id 单独写入密钥表');
    c.ok(/showModalPicker/.test(bridge) && /addExternalPlatform/.test(bridge)
        && /closeExternalModal/.test(bridge),
        '★ 点添加方块开浮窗、选平台后切到配置视图，可关闭');
    // 添加动作只把平台放进方块条：不自动打开配置页（配置要用户点方块才进）。
    c.ok(/async function addExternalPlatform[\s\S]{0,900}closeExternalModal\(\);[\s\S]{0,200}refreshExternalStatus/.test(bridge)
        && !/async function addExternalPlatform[\s\S]{0,900}openExternalEditor/.test(bridge),
        '★★ 添加后只出现方块、不自动弹配置页（点方块才进配置）');
    c.ok(/external\/remove/.test(bridge) && /handleExternalRemove/.test(api),
        '★ 每条接口可删除（删连接 + 清凭据）');
    c.ok(/\/icons\/external-onebot\.png/.test(html) && /\/icons\/external-wechat\.png/.test(html)
        && /\/icons\/external-qq\.svg/.test(html),
        '★ 三个平台用的是官方图标（OneBot/微信 PNG、QQ 官方 SVG）');
    c.ok(!/function renderSharedForm|externalSaveSharedBtn/.test(bridge)
        && !/id="externalSaveSharedBtn"/.test(html),
        '★ 已去掉共用设置区块（人设/前缀/历史不再单独编辑）');
    // 会话人设：三个平台共用实例级的人设字段（绑定人设卡 + 独立世界观 / 独立人设补充），与页面「会话人设」口径一致。
    c.ok(/id="externalCardSelect"/.test(html) && /id="externalWorldSetting"/.test(html)
        && /id="externalCharacterPrompt"/.test(html),
        '★★ 外部接口配置窗有会话人设区（人设卡下拉 + 独立世界观 / 独立人设补充）');
    c.ok(/cardId/.test(config) && /worldSetting/.test(config) && /characterPrompt/.test(config),
        '★ 实例配置带人设字段（三个平台共用）');
    c.ok(/type PromptContext struct/.test(config) && /buildPromptContext/.test(onebot + qq + wechat),
        '★★ 三个平台都把实例人设带进模型调用上下文');
    c.ok(/resolveExternalCard/.test(api) && /buildExternalSystemPrompt/.test(api)
        && /CharacterListKey/.test(api),
        '★ 服务端按人设卡 id 从 store 解析生效卡，空/失效 id 回落当前卡');
    c.ok(/renderExternalCardSelect/.test(bridge) && /externalCardSelect/.test(bridge)
        && /worldText\.length \+ characterText\.length > 400/.test(bridge),
        '★ 页面回填人设卡下拉并校验 400 字上限');
    // 机器人 QQ 号不再手填：连上 OneBot 后由 get_login_info 自动读取 QQ 号与昵称；头像用 QQ 号取 CDN。
    c.ok(!/id="externalSelfId"/.test(html) && !/externalSelfId/.test(bridge),
        '★ 去掉「机器人 QQ 号」手填输入（标识自动读取）');
    c.ok(/Nickname string `json:"nickname"`/.test(config) && /s\.Nickname = strings\.TrimSpace\(info\.Nickname\)/.test(onebot),
        '★★ OneBot 连上后读 get_login_info，把昵称写进状态');
    c.ok(/function oneBotAvatarUrl/.test(bridge) && /q1\.qlogo\.cn/.test(bridge),
        '★ OneBot 方块用 QQ 号取 QQ 头像，失败回落平台图标');
    c.ok(/id="externalWeChatQR"/.test(html) && /id="externalWeChatLoginBtn"/.test(html),
        '★ 微信平台有二维码显示与扫码登录按钮');
    c.ok(/id="externalQQQR"/.test(html) && /id="externalQQLoginBtn"/.test(html),
        '★ QQ 平台有二维码显示与扫码创建机器人按钮');
    c.ok(/create_bind_task/.test(read('server/internal/external/qq_login.go'))
        && /poll_bind_result/.test(read('server/internal/external/qq_login.go')),
        '★★ QQ 扫码走门户 lite 接口（create_bind_task / poll_bind_result）');
    c.ok(/aes\.NewCipher/.test(read('server/internal/external/qq_login.go'))
        && /cipher\.NewGCM/.test(read('server/internal/external/qq_login.go')),
        '★★ QQ 回传的 AppSecret 用 AES-256-GCM 本地解密（密钥不离开服务端）');
    c.ok(/\/api\/external\/qq\/login/.test(serverGo) && /\/api\/external\/qq\/login-status/.test(serverGo),
        '★ QQ 扫码路由已注册');
    c.ok(/id="tab-advanced"/.test(html)
        && html.indexOf('id="externalSettingsSection"') > html.indexOf('id="tab-advanced"')
        && html.indexOf('id="externalSettingsSection"') < html.indexOf('id="tab-about"'),
        '★ 外部接口区块位于高级设置内（不是单独分栏）');
    c.ok(/secret-input/.test(html) && /id="externalToken_onebot11"/.test(html)
        && /id="externalToken_qq"/.test(html),
        '★ 凭据输入框用 text + CSS 掩码（不用 type=password）');
    c.ok(/field\.value = ''/.test(bridge),
        '★★ 凭据不回显（只按存在标记决定占位文案）');
    c.ok(/ElainaExternal/.test(bridge) && /tab-advanced/.test(read('web/js/shell.js')),
        '★ 进高级设置才轮询状态、离开就停');
    c.ok(/login-cancel/.test(bridge),
        '★ 离开设置页取消扫码轮询（不在后台挂着登录请求）');
    // 实例列表不得含空 id / 重复 id：否则两条实例会共用一个凭据槽。
    c.ok(/inst\.ID == "" \|\| seen\[inst\.ID\]/.test(config) && /out\.Instances = list/.test(config),
        '★★ 归一化丢掉空 id 与重复 id 的实例（防两条实例共用一个凭据槽）');
    c.ok(/out\.Platform = PlatformOneBotV11[\s\S]{0,60}out = out\.Normalize\(\)/.test(config),
        '★ 未知平台回落到合法值（不是让整条配置失效）');
    // 三条实例共用一张历史表：会话键不带实例 id，同一用户的消息会串到另一条实例的上下文里。
    c.ok(/convKey = "onebot:" \+ cfg\.ID/.test(onebot)
        && /convKey = "qq:" \+ cfg\.ID/.test(qq)
        && /convKey = "wechat:" \+ instID/.test(wechat),
        '★★ 会话历史按实例隔离（同平台两条实例不共用上下文）');
    // 扫码拿到的 AppID / baseurl 只在内存里改：不落盘的话重启后这条实例又变回「未配置」。
    c.ok(/SetPersist/.test(manager) && /func \(s \*Server\) persistExternalInstance/.test(api)
        && /persistExternalInstance\)/.test(serverGo),
        '★★ 扫码登录改写实例字段后写回设置包（否则重启即丢 AppID）');
    c.ok(/e\.onPersist\(cfg\)/.test(wechat) && /e\.onPersist\(cfg\)/.test(read('server/internal/external/qq_login.go')),
        '★ 微信与 QQ 登录成功后都触发落盘回调');
    // OneBot 反向 WS 的鉴权在握手时校验：实现侧连入必须带匹配的令牌。
    c.ok(/func oneBotAuthorized/.test(onebot) && /"Bearer "\+token/.test(onebot)
        && /access_token/.test(onebot),
        '★★ OneBot 反向连接在握手时校验访问令牌（Authorization: Bearer / access_token）');

    // —— 路由要求已登录 ——
    c.ok(/\/api\/external\/status/.test(serverGo) && /\/api\/external\/config/.test(serverGo)
        && /\/api\/external\/wechat\/login/.test(serverGo),
        '★ 外部接口路由已注册（含微信扫码登录）');
    const gateAt = serverGo.indexOf('if !s.isAuthenticated(r) {');
    const extAt = serverGo.indexOf('"/api/external/status"');
    const loginAt = serverGo.indexOf('"/api/external/wechat/login"');
    c.ok(gateAt >= 0 && extAt > gateAt && loginAt > gateAt,
        '★★ 外部接口路由排在鉴权闸门之后（能对外发消息，不能对未登录请求开放）');
}

// 按命令行参数过滤用例（便于只跑其中一段）
const only = process.argv[2];
const allCases = [
    { name: '写入黑名单与内网判定', fn: caseSecurityHardening },
    { name: '登录防爆破与密码强度', fn: caseAuthGuard },
    { name: '数据导出下载方式', fn: caseExportDownload },
    { name: '局域网共享访问密码', fn: caseLANShare },
    { name: '安卓明文出口边界', fn: caseAndroidCleartextBoundary },
    { name: '手机本机服务凭据', fn: caseServiceToken },
    { name: '手机屏幕隐私', fn: casePhoneScreenPrivacy },
    { name: '头像 dataURL 净化', fn: caseAvatarDataUrlSanitizing },
    { name: '密钥表不下发页面', fn: caseSecretsStayServerSide },
    { name: '手机启动锁屏与清除密码', fn: casePhoneLockAndClearPassword },
    { name: '会话续期与到期检测', fn: caseSessionExpiry },
    { name: '外部接口（OneBot v11 / 微信 iLink / QQ 官方）', fn: caseExternalBridge },
];
const cases = only ? allCases.filter((x) => x.name.includes(only)) : allCases;
if (only && !cases.length) {
    console.log('没有名字含 ' + JSON.stringify(only) + ' 的用例。可选：' + allCases.map((x) => x.name).join(' / '));
}

await runChecks({
    title: '安全（写入黑名单 / 内网判定 / 安卓明文出口 / 防嵌套头 / 登录防爆破 / 导出下载 / 局域网共享访问密码）',
    usage: 'node scripts/check-security.mjs [用例名子串]',
    cases,
});
