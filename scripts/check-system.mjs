// 系统能力（PC 命令 / data 存储布局）的回归检查：每段用例在自己的函数作用域里跑，断言经 c.ok 记账，失败信息形如「电脑命令与授权 :: <断言原文>」。
// ⚠️ 每个用例都必须自己清理自己起的进程与临时目录（try/finally）：起 Go 服务端、mkdtempSync 建 DATA_DIR，漏一处就会留下孤儿进程和临时目录，所以资源都收在各自用例的函数作用域里。
// 用法：node scripts/check-system.mjs [用例名子串] —— 不带参数跑全部。

import { mkdtemp, rm, writeFile, readFile, readdir } from 'node:fs/promises';
import { existsSync, readFileSync, lstatSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import vm from 'node:vm';
import { readFrontend } from './frontend-sources.mjs';
import { runChecks, ROOT, wait, freePort, startGoServer, makeZip, readZipEntries } from './check-harness.mjs';

// PC 端权限 + 电脑命令执行与危险命令授权：核心风险是「防护看起来有、实际没有」，所以打真实链路而非只做正则（正则会匹配注释）——
// 服务端自己判危险（真 HTTP，不信前端 approved）、off 档整体关闭、web/ 内可执行类型拦截。
// 危险判定的穷举表与 argv 防注入由 go test 钉住（server/internal/pccmd）。

async function casePcCommand(c) {
    const PROBE = '__pc_cmd_probe_' + process.pid;

    console.log('\n=== 1. 服务端 /api/agent/exec 真实 HTTP ===');

    // 数据目录必须隔离：本机一旦设过访问密码，请求会被要求登录，agent 断言全变 401。
    const DATA_TMP = await mkdtemp(path.join(os.tmpdir(), 'elaina-system-pc-'));
    const srv = await startGoServer({ env: { DATA_DIR: DATA_TMP, LOG_DIR: path.join(DATA_TMP, 'logs') } });
    if (!srv) { c.ok(true, '环境性跳过：本机没有 Go 工具链'); return; }
    const BASE = srv.base;
    const child = srv.child;
    const serverOut = srv.bootLog;

    try {
        const ready = srv.up;
        c.ok(ready, '服务端已启动', String(serverOut || '').slice(-400));
        if (!ready) throw new Error('server not ready');

        const post = (body) => fetch(BASE + '/api/agent/exec', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(body),
        }).then(async (r) => ({ status: r.status, json: await r.json().catch(() => null) }));

        // 三档：strict 每条都问（approved）/ auto 只问危险 / full 从不问
        {
            const r = await post({ access: 'strict', command: 'dir' });
            c.ok(r.status === 403, 'strict 档：安全命令也要求授权（403）', `status=${r.status}`);
            c.ok(r.json?.needApproval === true, 'strict 档：安全命令也回 needApproval');
            // 批准凭据是服务端签发的一次性令牌（绑定命令全文），不是请求体里的布尔 ——
            // 自证的 approved 谁都能填，服务端只认自己签发的 token。
            const token = String(r.json?.approvalToken || '');
            c.ok(token.length > 0, 'strict 档：403 响应带 approvalToken', `token 长度=${token.length}`);
            const r2 = await post({ access: 'strict', command: 'dir', approvalToken: token });
            c.ok(r2.status === 200, 'strict 档：批准后执行', `status=${r2.status}`);
            // 令牌只能用一次：重放同一条批准必须再被拦下
            const r3 = await post({ access: 'strict', command: 'dir', approvalToken: token });
            c.ok(r3.status === 403, '★ 同一 approvalToken 重放被拒（一次性）', `status=${r3.status}`);
            // 令牌绑定命令全文：换一条命令不得放行
            const token2 = String((await post({ access: 'strict', command: 'dir' })).json?.approvalToken || '');
            const r4 = await post({ access: 'strict', command: 'echo swapped', approvalToken: token2 });
            c.ok(r4.status === 403, '★ approvalToken 换命令后被拒（绑定命令全文）', `status=${r4.status}`);
        }
        {
            const r = await post({ access: 'auto', command: 'echo elaina-probe-ok' });
            c.ok(r.status === 200, 'auto 档：安全命令直接执行（无需授权）', `status=${r.status}`);
            c.ok(String(r.json?.stdout || '').includes('elaina-probe-ok'), '命令真的执行了（输出含探针）',
                JSON.stringify(r.json?.stdout));
            c.ok(r.json?.risk === 'safe', '服务端回报 risk=safe');

            if (process.platform === 'win32') {
                const zh = await post({ access: 'auto', command: 'echo elaina-中文探针-ok' });
                c.ok(String(zh.json?.stdout || '').includes('elaina-中文探针-ok'),
                    '★ 中文输出不乱码（编码前缀端到端生效）', JSON.stringify(zh.json?.stdout));
            }

            const d = await post({ access: 'auto', command: 'del definitely-not-exists.txt' });
            c.ok(d.status === 403, 'auto 档：危险命令未授权时被拒绝（403）', `status=${d.status}`);
            c.ok(d.json?.needApproval === true, 'auto 档：危险命令回 needApproval');
            c.ok(Array.isArray(d.json?.reasons) && d.json.reasons.length > 0, '响应带风险原因');
        }
        {
            const r = await post({ access: 'full', command: 'echo elaina-probe-ok' });
            c.ok(r.status === 200, 'full 档：安全命令直接执行', `status=${r.status}`);
            const d = await post({ access: 'full', command: 'del definitely-not-exists-elaina.txt' });
            c.ok(d.status === 200, '★ full 档：危险命令**不再询问**，直接执行（完全访问的定义）',
                `status=${d.status}`);
            c.ok(d.json?.risk === 'dangerous', 'full 档仍如实回报 risk=dangerous（只是不问）');
        }
        // 关键：绕过前端直接传 approved:false 也拿不到危险命令
        {
            const r = await post({ access: 'auto', command: 'del x.txt', approved: false });
            c.ok(r.status === 403, '显式 approved:false 仍被拒绝（服务端是权威）', `status=${r.status}`);
        }
        // 非法档位必须收敛到最严的 strict（不能因为传怪值就放行）
        {
            const r = await post({ access: 'totally-bogus', command: 'dir' });
            c.ok(r.status === 403, '非法档位收敛到 strict（仍然要求授权）', `status=${r.status}`);
        }
        // off 档：电脑操作整体关闭（读也不给，不只是"不问"）—— 与 strict/auto/full 的差别是"能力不存在"：读取类（ls/read/roots）也必须被拒。
        {
            const offPost = (body) => fetch(BASE + '/api/agent/exec', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify(body),
            }).then(async (r) => ({ status: r.status, json: await r.json().catch(() => null) }));

            let r = await offPost({ access: 'off', command: 'dir' });
            c.ok(r.status === 403, '★ off 档：电脑命令被拒（403）', `status=${r.status}`);
            c.ok(r.json?.agentDisabled === true, '★ off 档：响应带 agentDisabled（前端据此给出准确提示）');
            r = await offPost({ access: 'off', command: 'dir', approved: true });
            c.ok(r.status === 403, '★ off 档：带 approved:true 也不放行（档位是权威）', `status=${r.status}`);

            const offJson = async (p) => {
                const res = await fetch(BASE + p);
                return { status: res.status, json: await res.json().catch(() => null) };
            };
            const ls = await offJson('/api/agent/ls?access=off&path=' + encodeURIComponent(ROOT));
            c.ok(ls.status === 403 && ls.json?.agentDisabled === true, '★ off 档：列目录被拒（读取也不给）', `status=${ls.status}`);
            const read = await offJson('/api/agent/read?access=off&path=' + encodeURIComponent(path.join(ROOT, 'README.md')));
            c.ok(read.status === 403 && read.json?.agentDisabled === true, '★ off 档：读文件被拒', `status=${read.status}`);
            const roots = await offJson('/api/agent/roots?access=off');
            c.ok(roots.status === 200 && roots.json?.ok === true, '★ off 档：roots 仍返回结构（前端不崩）', `status=${roots.status}`);
            c.ok((roots.json?.roots || []).every((x) => x.path === undefined),
                '★ off 档：roots 隐去真实路径（"桌面在哪"也是电脑信息）',
                JSON.stringify((roots.json?.roots || []).map((x) => x.path)));
            const w = await fetch(BASE + '/api/agent/write', {
                method: 'POST', headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ access: 'off', path: 'web/' + PROBE + '_off.txt', content: 'x', overwrite: true }),
            });
            c.ok(w.status === 403, '★ off 档：写入被拒（带 overwrite 也不行）', `status=${w.status}`);
            const d = await fetch(BASE + '/api/agent/delete', {
                method: 'POST', headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ access: 'off', path: 'web/' + PROBE + '_off.txt', confirmed: true }),
            });
            c.ok(d.status === 403, '★ off 档：删除被拒（带 confirmed 也不行）', `status=${d.status}`);
        }
        {
            const r = await post({ access: 'full', command: '' });
            c.ok(r.status === 400, '空命令被拒绝（400）', `status=${r.status}`);
            const r2 = await post({ access: 'full', command: 'x'.repeat(9000) });
            c.ok(r2.status === 400, '超长命令被拒绝（400）', `status=${r2.status}`);
        }
        {
            const r = await post({ access: 'full', command: 'this-command-does-not-exist-xyz' });
            c.ok(r.status === 200, '不存在的命令仍返回 200（错误交给 AI 看）', `status=${r.status}`);
            c.ok(r.json?.ok === false, '回报 ok:false');
            c.ok(Boolean(r.json?.stderr || r.json?.text), '带上了错误输出');
        }

        {
            // 三档模型下 needEscalation 分支不会再触发，这里断言项目根都能直接列出、且不该冒出它。
            const ls = (q) => fetch(`${BASE}/api/agent/ls?${q}`);
            for (const access of ['strict', 'auto', 'full']) {
                const r = await ls('access=' + access + '&path=' + encodeURIComponent(ROOT));
                c.ok(r.status === 200, `${access} 档：项目根（web/ 之外）可直接列出`, `status=${r.status}`);
                const j = await r.json().catch(() => null);
                c.ok(j?.needEscalation !== true, `${access} 档：不再回 needEscalation（越界概念已取消）`);
            }

            const r3 = await ls('access=strict&path=' + encodeURIComponent(path.join(ROOT, 'web')));
            c.ok(r3.status === 200, 'web/ 内可访问', `status=${r3.status}`);

            // web/ 内的可执行类型拦截永不放宽：只有 full 放行，strict / auto 都必须 400（防同源代码注入）。
            for (const access of ['strict', 'auto']) {
                const w = await fetch(`${BASE}/api/agent/write`, {
                    method: 'POST',
                    headers: { 'content-type': 'application/json' },
                    body: JSON.stringify({ path: 'web/' + PROBE + '.html', content: '<script>1</script>', access }),
                });
                c.ok(w.status === 400, `★ ${access} 档：web/ 内写 .html 被拦截（400）`, `status=${w.status}`);
            }

            const leaked = (await import('node:fs')).readdirSync(path.join(ROOT, 'web'))
                .filter((f) => f.startsWith(PROBE));
            c.ok(leaked.length === 0, '★ web/ 内没有落盘探针', leaked.join(', '));
            // outside 是未定义标识符（外部探针路径已删），rmSync 每次抛 ReferenceError 被吞，语义即"什么都不清"。
            try { (await import('node:fs')).rmSync(outside, { force: true }); } catch { /* ignore */ }
        }

        // 写入闸门：strict 新建与覆盖都要问 / auto 与 full 直接放行。auto 档只禁删除、不禁覆盖，所以 AI 能用"写入同名文件"绕过删除禁令（已知代价，设置页写明）；strict 档下新建文件也必须先确认（needCreate）。
        {
            const fs = await import('node:fs');
            const ovNew = path.join(ROOT, 'web', PROBE + '_ov_new.txt');
            const ovExist = path.join(ROOT, 'web', PROBE + '_ov_exist.txt');
            const wpost = (body) => fetch(`${BASE}/api/agent/write`, {
                method: 'POST',
                headers: { 'content-type': 'application/json' },
                body: JSON.stringify(body),
            }).then(async (r) => ({ status: r.status, j: await r.json().catch(() => null) }));

            try {
                fs.writeFileSync(ovExist, 'ORIGINAL', 'utf8');

                let r = await wpost({ path: 'web/' + PROBE + '_ov_new.txt', content: 'v1', access: 'strict' });
                c.ok(r.status === 403, '★ strict 档：新建文件需确认（403）', `status=${r.status} ${JSON.stringify(r.j)}`);
                c.ok(r.j?.needCreate === true, '★ strict 档：新建回 needCreate（前端据此弹窗）');
                c.ok(!fs.existsSync(ovNew), '★ strict 档：未确认时新建的文件没落盘');

                r = await wpost({ path: 'web/' + PROBE + '_ov_new.txt', content: 'v1', access: 'strict', overwrite: true });
                c.ok(r.status === 200, '★ strict 档：新建确认后成功（200）', `status=${r.status}`);
                c.ok(fs.readFileSync(ovNew, 'utf8') === 'v1', '★ strict 档：确认后内容确实写进去了');

                r = await wpost({ path: 'web/' + PROBE + '_ov_exist.txt', content: 'CLOBBER', access: 'strict' });
                c.ok(r.status === 403, '★ strict 档：覆盖已存在文件被拒（403）', `status=${r.status} ${JSON.stringify(r.j)}`);
                c.ok(r.j?.needOverwrite === true, '★ strict 档：响应带 needOverwrite（前端据此弹窗）');
                c.ok(fs.readFileSync(ovExist, 'utf8') === 'ORIGINAL', '★ 未获批准时原内容没被改动');

                r = await wpost({ path: 'web/' + PROBE + '_ov_exist.txt', content: 'OK-NEW', access: 'strict', overwrite: true });
                c.ok(r.status === 200, '★ strict 档：批准后覆盖成功（200）', `status=${r.status}`);
                c.ok(fs.readFileSync(ovExist, 'utf8') === 'OK-NEW', '批准后内容已更新');

                r = await wpost({ path: 'web/' + PROBE + '_ov_exist.txt', content: 'AUTO-CLOBBER', access: 'auto' });
                c.ok(r.status === 200, '★ auto 档：覆盖直接放行（不再询问）', `status=${r.status}`);
                c.ok(r.j?.needOverwrite !== true, '★ auto 档：不回 needOverwrite');
                c.ok(fs.readFileSync(ovExist, 'utf8') === 'AUTO-CLOBBER', 'auto 档确实写进去了');

                r = await wpost({ path: 'web/' + PROBE + '_ov_exist.txt', content: 'FULL-OK', access: 'full' });
                c.ok(r.status === 200, 'full 档：覆盖直接放行', `status=${r.status}`);
                c.ok(fs.readFileSync(ovExist, 'utf8') === 'FULL-OK', 'full 档确实写进去了');

                for (const acc of ['auto', 'full']) {
                    r = await wpost({ path: 'web/' + PROBE + '_ov_new2.txt', content: 'x', access: acc });
                    c.ok(r.status === 200, `★ ${acc} 档：新建直接放行（不再询问）`, `status=${r.status}`);
                }
            } finally {
                for (const f of [ovNew, ovExist, path.join(ROOT, 'web', PROBE + '_ov_new2.txt')]) {
                    try { fs.rmSync(f, { force: true }); } catch { /* ignore */ }
                }
            }
        }

        // 删除接口：strict 回 needDelete / auto 整体拒绝 / full 直接执行 —— 同时验证"服务端自己判档位，不信前端的 confirmed"这条权威性。
        {
            const fs = await import('node:fs');
            const dpost = (body) => fetch(`${BASE}/api/agent/delete`, {
                method: 'POST',
                headers: { 'content-type': 'application/json' },
                body: JSON.stringify(body),
            }).then(async (r) => ({ status: r.status, j: await r.json().catch(() => null) }));
            const probe = (n) => path.join(ROOT, 'web', PROBE + '_del_' + n + '.txt');
            const make = (n) => { fs.writeFileSync(probe(n), 'x', 'utf8'); return probe(n); };

            try {
                const f1 = make('strict');
                let r = await dpost({ access: 'strict', path: f1 });
                c.ok(r.status === 403, '★ strict 档：删除需确认（403）', `status=${r.status}`);
                c.ok(r.j?.needDelete === true, '★ strict 档：回 needDelete（前端据此弹窗）');
                c.ok(fs.existsSync(f1), '★ 未确认时文件还在（没被删）');

                r = await dpost({ access: 'strict', path: f1, confirmed: true });
                c.ok(r.status === 200, '★ strict 档：确认后删除成功', `status=${r.status}`);
                c.ok(!fs.existsSync(f1), '★ strict 档：文件确实被删了');

                const f2 = make('auto');
                r = await dpost({ access: 'auto', path: f2 });
                c.ok(r.status === 403, '★ auto 档：删除被拒绝（403）', `status=${r.status}`);
                c.ok(r.j?.deleteForbidden === true, '★ auto 档：回 deleteForbidden（前端能给出准确提示）');
                c.ok(fs.existsSync(f2), '★ auto 档：文件没被删');
                r = await dpost({ access: 'auto', path: f2, confirmed: true });
                c.ok(r.status === 403, '★★ auto 档：绕过前端直接传 confirmed:true **仍然拒绝**（服务端是权威）');
                c.ok(fs.existsSync(f2), '★ auto 档：带 confirmed 也没删掉');

                r = await dpost({ access: 'full', path: f2 });
                c.ok(r.status === 200, '★ full 档：直接删除成功（无需确认）', `status=${r.status}`);
                c.ok(!fs.existsSync(f2), '★ full 档：文件确实被删了');

                r = await dpost({ access: 'full', path: probe('missing') });
                c.ok(r.status === 404, '删除不存在的目标返回 404', `status=${r.status}`);

                // 危险位置保护：整锅端的目录不能删，但里面的单个文件可以（完全访问的定义）。
                r = await dpost({ access: 'full', path: path.join(ROOT, 'web') });
                c.ok(r.status === 400, '★★ 不能删除应用自己的文件夹（web/）本身', `status=${r.status}`);
                r = await dpost({ access: 'full', path: ROOT });
                c.ok(r.status === 400, '★★ 不能删除项目根目录本身', `status=${r.status}`);
                const driveRoot = path.parse(ROOT).root;
                r = await dpost({ access: 'full', path: driveRoot });
                c.ok(r.status === 400, '★★ 不能删除盘符根目录', `status=${r.status}`);
                // 大小写绕过：Windows 路径比较不敏感，守卫必须跟着不敏感（WEB/ 也要挡住）。
                if (process.platform === 'win32') {
                    const upper = path.join(ROOT, 'WEB');
                    r = await dpost({ access: 'full', path: upper });
                    c.ok(r.status === 400, '★★ 换个大小写也删不掉 web/（守卫必须大小写不敏感）',
                        `status=${r.status} path=${upper}`);
                    const upperRoot = ROOT.toUpperCase();
                    r = await dpost({ access: 'full', path: upperRoot });
                    c.ok(r.status === 400, '★★ 换个大小写也删不掉项目根', `status=${r.status}`);
                }
                const inside = path.join(ROOT, 'web', PROBE + '_inside.txt');
                fs.writeFileSync(inside, 'x', 'utf8');
                r = await dpost({ access: 'full', path: inside });
                c.ok(r.status === 200, '★ web/ 里面的单个文件可以删（完全访问的定义）', `status=${r.status}`);
                c.ok(!fs.existsSync(inside), '★ 确实删掉了');

                const dir = path.join(ROOT, 'web', PROBE + '_deldir');
                fs.mkdirSync(dir, { recursive: true });
                fs.writeFileSync(path.join(dir, 'inner.txt'), 'x', 'utf8');
                r = await dpost({ access: 'full', path: dir });
                c.ok(r.status === 200, '删除目录成功', `status=${r.status}`);
                c.ok(!fs.existsSync(dir), '★ 目录被递归删除（连里面的文件一起）');
            } finally {
                for (const n of ['strict', 'auto', 'missing']) {
                    try { fs.rmSync(probe(n), { force: true }); } catch { /* ignore */ }
                }
                try { fs.rmSync(path.join(ROOT, 'web', PROBE + '_deldir'), { recursive: true, force: true }); } catch { /* ignore */ }
            }
        }
    } catch (err) {
        c.ok(false, '服务端链路检查未完成', String(err?.message || err));
    } finally {
        // 自己起的进程自己收 —— 漏掉它会留下一个占着端口的孤儿 node
        try { child.kill(); } catch { /* ignore */ }
        try { await rm(DATA_TMP, { recursive: true, force: true }); } catch { /* ignore */ }
    }

    console.log('\n=== 4. 前端接线 ===');
    {
        const html = readFrontend();
        const agent = await import('node:fs').then(m => m.readFileSync(path.join(ROOT, 'web', 'js', 'agent-backend.js'), 'utf8')
            + '\n' + m.readFileSync(path.join(ROOT, 'web', 'js', 'agent-continue.js'), 'utf8')
            + '\n' + m.readFileSync(path.join(ROOT, 'web', 'js', 'agent-access.js'), 'utf8')
            + '\n' + m.readFileSync(path.join(ROOT, 'web', 'js', 'agent-result.js'), 'utf8')
            + '\n' + m.readFileSync(path.join(ROOT, 'web', 'js', 'agent-files.js'), 'utf8')
            + '\n' + m.readFileSync(path.join(ROOT, 'web', 'js', 'agent.js'), 'utf8')
            + '\n' + m.readFileSync(path.join(ROOT, 'web', 'js', 'agent-runtime.js'), 'utf8'));
        const live2d = (await import('node:fs')).existsSync(path.join(ROOT, 'mods', 'live2d', 'index.js'))
            ? (await import('node:fs')).readFileSync(path.join(ROOT, 'mods', 'live2d', 'index.js'), 'utf8')
            : '';
        const data = await import('node:fs').then(m => m.readFileSync(path.join(ROOT, 'web', 'js', 'roleplay.js'), 'utf8')
        + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'chat.js'), 'utf8')
        + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'data.js'), 'utf8'));

        c.ok(/agentCommandOperation\(raw\)/.test(agent), 'agentActions 有电脑命令入口');
        c.ok(/doAgentCommand\(/.test(agent), '有 doAgentCommand 执行层');
        c.ok(/agentCommandSkillText\(\)/.test(agent), '有电脑命令能力提示词');
        c.ok(/needApproval/.test(agent), '前端识别服务端的 needApproval 并弹窗');
        c.ok(/agentRuntime\.requestApproval\('电脑命令'/.test(agent), '危险命令走统一的授权 UI');
        c.ok(/\[操作:电脑命令/.test(agent), '提示词里告诉了模型标签格式');
        // APK 没有本机服务端：必须用 IS_NATIVE_APP 判断，不能按协议判断（Capacitor 的 androidScheme 是 https）。
        c.ok(/if \(IS_NATIVE_APP\) return '';/.test(agent), 'APK 上不注入电脑命令能力（用 IS_NATIVE_APP 判定）');
        c.ok(/IS_NATIVE_APP/.test(agent) && !/location\.protocol/.test(agent),
            'APK 判定用 IS_NATIVE_APP 而不是 location.protocol');

        // 越界申请相关（needEscalation / confirmAgentEscalation / allowOutside）已随两档模型删除：三档都能访问任意路径，这里断言遗留物确实清掉。
        c.ok(!/function confirmAgentEscalation/.test(agent),
            '★ 旧的越界确认函数已删除（三档无路径边界）');
        c.ok(!/allowOutside/.test(agent),
            '★ 旧的 allowOutside 旗标已从前端删除');

        c.ok(/needOverwrite/.test(agent), '前端识别服务端的 needOverwrite');
        c.ok(/function confirmAgentOverwrite/.test(agent), '有覆盖确认函数');
        c.ok(/await send\(true\)/.test(agent) && /overwrite \}/.test(agent),
            '批准后重发时把 overwrite 置真');

        c.ok(/needCreate/.test(agent), '★ 前端识别服务端的 needCreate（最低档新建也要弹窗）');
        c.ok(/function confirmAgentCreate/.test(agent), '★ 有新建确认函数');

        c.ok(/<input type="radio" name="agentAccess" value="off"/.test(html),
            '★ 设置页有「关闭」选项（value="off"）');
        c.ok(/function agentAccessDisabled/.test(agent), '★ 前端有 agentAccessDisabled 判据');
        c.ok(/agentAccessDisabled\(\)\) \{ agentSessionRecordFailure\(AGENT_DISABLED_NOTE/.test(agent),
            '★ 文件/命令入口在 off 档下直接拦下（不发无谓的请求）');
        c.ok(/function agentDisabledSkillText/.test(agent), '★ off 档注入"电脑操作已关闭"的提示词说明');
        // 提示词侧（data.js）必须：off 档不注入能力清单、改注入"已关闭"说明；且迁移白名单要包含 'off'，否则老用户存下的 off 会被重置成 strict。
        {
            const dataJs = await import('node:fs').then(m => m.readFileSync(path.join(ROOT, 'web', 'js', 'roleplay.js'), 'utf8')
        + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'chat.js'), 'utf8')
        + '\n' + readFileSync(path.join(ROOT, 'web', 'js', 'data.js'), 'utf8'));
            c.ok(/agentDisabledSkillText\(\)/.test(dataJs) && /agentAccessDisabled\(\)/.test(dataJs),
                '★ 提示词侧在 off 档下不注入能力清单，改注入"已关闭"说明');
            c.ok(/\['off', 'strict', 'auto', 'full'\]/.test(dataJs),
                '★ 档位迁移白名单包含 off（否则存下的 off 会被重置成 strict）');
        }

        c.ok(/needDelete/.test(agent), '★ 前端识别服务端的 needDelete');
        c.ok(/function confirmAgentDelete/.test(agent), '★ 有删除确认函数');
        c.ok(/await send\(true\)/.test(agent) && /confirmed \}/.test(agent),
            '★ 批准后重发时把 confirmed 置真');
        // auto 档的删除由服务端直接拒绝（deleteForbidden），前端负责把 message 原样带给用户；准确提示分两处落地，两处都要在：服务端说清怎么改档位，前端不吞掉 message。
        const agentHttp = readFileSync(path.join(ROOT, 'server', 'internal', 'httpapi', 'agent.go'), 'utf8');
        c.ok(/deleteForbidden": true/.test(agentHttp) && /切到「完全访问」/.test(agentHttp),
            '★ auto 档删除被服务端拒绝，并在 message 里说明怎么改档位');
        c.ok(/result\?\.payload\?\.message \|\| result\?\.message/.test(agent),
            '★ 服务端拒绝时前端把 message 原样呈现给用户（不吞成"未知错误"）');
        c.ok(/无法恢复|不进回收站/.test(agent), '★ 删除确认里写明"无法恢复"');
        c.ok(/agentAccessAllowsDelete/.test(agent),
            '★ 删除标签受档位控制（只有 full 能用）');

        // "同一对话只问一次"的豁免已删除：strict 的语义就是每条都问；判据排除注释，只看代码。
        const agentCodeOnly = agent
            .replace(/\/\*[\s\S]*?\*\//g, '')
            .replace(/\/\/[^\n]*/g, '');
        c.ok(!/agentDestructiveScope/.test(agentCodeOnly),
            '★ 旧的"按对话豁免"机制已从代码里删除（strict 档要求逐条确认）');
        c.ok(!/agentDestructiveApproved/.test(agentCodeOnly), '★ 旧的豁免判据已从代码里删除');

        c.ok(/无法恢复|不可撤销/.test(html), '★ 设置页说明了后果不可撤销');
        c.ok(/能删除文件|删除文件与目录/.test(html), '★ 设置页列明"能删除文件"');
        c.ok(/能覆盖已有文件|覆盖已有文件/.test(html), '★ 设置页列明"能覆盖已有文件"');
        c.ok(/开启「完全访问」/.test(html), '★ 切到完全访问时弹一次后果确认');
        c.ok(/都不会再询问你/.test(html), '★ 设置页点明"这些操作都不会再询问你"（三档的关键差别）');
        c.ok(/读取任何档位下都不会询问|读取.*不会询问/.test(html),
            '★ 设置页说明"读取任何档位下都不询问"（否则用户以为读取也受管控）');
        c.ok(/只禁删除、不禁覆盖/.test(html),
            '★ 设置页说明 auto 档"只禁删除不禁覆盖"的绕过风险');

        // forceAsk 通道必须还在（服务端判定危险的唯一表达方式）；放行判据先看档位、再看 mustAsk。
        c.ok(/forceAsk: true/.test(agent), '危险电脑命令强制要求确认（forceAsk）');
        c.ok(/opts\.forceAsk === true/.test(agent), 'requestApproval 支持 forceAsk');
        c.ok(/if \(isPhone && !mustAsk\)/.test(agent) && /if \(access === 'full'\) return true;/.test(agent),
            '★ 放行判据先看档位、再看 mustAsk（full 档也不放过 forceAsk）');
        c.ok(/const mustAsk = opts\.forceAsk === true;/.test(agent), 'mustAsk 来自调用方的 forceAsk');

        // 分发逻辑住在宿主自有模块 agent-tags.js：Live2D 可卸，不能让它持有全部分发权。
        const tags = await import('node:fs').then(m => m.readFileSync(path.join(ROOT, 'web', 'js', 'agent-tags.js'), 'utf8'));
        const cmdIdx = tags.indexOf('^(电脑命令|执行命令|运行命令|电脑执行)');
        const fileIdx = tags.indexOf('列出文件|列出目录');
        c.ok(cmdIdx > 0, 'agent-tags.js 分发里有电脑命令分支');
        c.ok(fileIdx > 0 && cmdIdx < fileIdx, '电脑命令分支排在文件操作之前（避免命令正文被误吃）');
        c.ok(!/\^\(电脑命令/.test(live2d),
            '★ live2d-video.js 不再持有操作分发（解耦：Live2D 卸掉不影响 Agent）');
        c.ok(/window\.ElainaTags/.test(agent), '宿主用 ElainaTags 剥离/分发标签');
        c.ok(!/Live2DCall\.stripTags/.test(agent), '★ 宿主不再依赖 Live2DCall.stripTags');

        // [操作:…] 容错：模型截断或忘写收尾 `]` 时，只认闭合标签的正则会同时废掉剥离与分发，必须跑真代码。
        {
            const calls = [];
            const sandbox = vm.createContext({
                window: { agentActions: { agentFileOperation: (v) => calls.push(v) } },
                console,
            });
            vm.runInContext(tags, sandbox, { filename: 'agent-tags.js' });
            const T = sandbox.window.ElainaTags;
            c.ok(!!T && typeof T.strip === 'function' && typeof T.dispatchOperations === 'function',
                'ElainaTags 在沙箱里加载得出（判据打在真实现上，不匹配源码文本）');

            const closed = '旁白 [操作:保存文件 D:\\a.txt|内容] 尾巴';
            const s1 = T.strip(closed);
            c.ok(!/操作/.test(s1) && /旁白/.test(s1) && /尾巴/.test(s1),
                '闭合标签被剥干净（前后正文都还在）');
            calls.length = 0;
            T.dispatchOperations(closed);
            c.ok(calls.length === 1 && /^保存文件 D:\\a\.txt\|内容$/.test(calls[0]),
                '闭合标签正常分发到 agentFileOperation');

            // 未闭合：整块从可见正文里去掉但不执行（半截内容写进磁盘比不写更糟）。
            const unclosed = '旁白\n\n[操作:保存文件 D:\\a.txt|旁白内容（忘了收尾';
            c.ok(T.strip(unclosed) === '旁白', '未闭合标签不再漏进可见正文');
            calls.length = 0;
            T.dispatchOperations(unclosed);
            c.ok(calls.length === 0, '未闭合标签不执行（不把边界不明的半截内容写进文件）');
            c.ok(T.extractOperations(unclosed).length === 0, '未闭合标签不被 extractOperations 取出');
            c.ok(T.strip('数组 a[i] 与 [备注:x] 都保留') === '数组 a[i] 与 [备注:x] 都保留',
                '未知标签名与非标签方括号不受影响');
        }

        c.ok((data.match(/agentCommandSkillText\(\)/g) || []).length >= 2,
            '分层版与 legacy 两条路径都注入了电脑命令能力');

        c.ok(/执行命令[\s\S]{0,160}每次都问你/.test(html),
            '设置页说明了 strict 档"执行命令每次都问"');
        c.ok(/每条命令执行前都会让用户确认/.test(html),
            '★ 提示词侧说明了 strict 档"每条命令都问"');
        c.ok(/不会询问你|都不再询问|都不会再问你/.test(html),
            '★ 设置页说明了 full 档"不再询问"');
    }
}

// APK 备份接入本机 Go 服务：页面不再自带 zip/Store 读写；导出/导入/局域网都走 /api/data/*。
async function caseMobileBackupWiring(c) {
    const backup = readFileSync(path.join(ROOT, 'web', 'js', 'backup.js'), 'utf8');
    const storeSrc = readFileSync(path.join(ROOT, 'web', 'js', 'store.js'), 'utf8');
    c.ok(!/ChatBackup/.test(backup), 'APK 备份不再引用页内 ChatBackup');
    c.ok(backup.includes("dataApiUrl('/api/data/export')"), 'APK 导出走 /api/data/export');
    c.ok(backup.includes("dataApiUrl('/api/data/import"), 'APK 导入走 /api/data/import');
    c.ok(backup.includes("dataApiUrl('/api/data/lan/pull')"), 'APK 局域网接收走本机服务');
    c.ok(storeSrc.includes('X-Store-Client') && storeSrc.includes('/api/store'), 'APK Store 走 /api/store');
    const html = readFileSync(path.join(ROOT, 'web', 'index.html'), 'utf8');
    c.ok(!/chat-backup.js/.test(html), 'chat-backup.js 不再被页面加载');
    c.ok(!existsSync(path.join(ROOT, 'web', 'js', 'chat-backup.js')), 'chat-backup.js 已删除');

    // 备份导出与日志导出同一条路径：原生 SAF 选择器，由用户自选保存位置。
    // 写死 Documents 的话用户没法存到 U 盘 / 网盘目录，而备份动辄 20MB+ 正需要这个。
    c.ok(/capExport\.beginBinary\(/.test(backup), '★ APK 备份导出走原生 SAF 选择器（用户自选保存位置）');
    c.ok(/appendInChunks\(/.test(backup), '★ 备份分块写入（bridge 单次负载有上限，20MB 备份不能一次传）');
    c.ok(/finishBinary\(/.test(backup), '备份写完要关流（finishBinary）');
    c.ok(/abortBinary\(/.test(backup), '★ 写入中途失败要放掉句柄（abortBinary），否则流一直挂在原生侧');

    const exportPlugin = path.join(ROOT, 'dist', 'Android', 'android', 'app', 'src', 'main', 'java',
        'com', 'elainachat', 'mod', 'ElainaExportPlugin.java');
    if (existsSync(exportPlugin)) {
        const java = readFileSync(exportPlugin, 'utf8');
        for (const method of ['beginBinary', 'appendBinary', 'finishBinary', 'abortBinary']) {
            c.ok(new RegExp('void\\s+' + method + '\\(PluginCall').test(java),
                '原生插件提供 ' + method + '（与前端调用名一致）');
        }
        // 文本导出与二进制导出必须是两个独立回调：合用一个会把文本当 base64 解码
        c.ok(/saveTextResult/.test(java) && /beginBinaryResult/.test(java),
            '★ 文本与二进制走各自的选择器回调（合用时文本会被当 base64 解码）');
    }
}


async function caseLaunchScript(c) {
    const bat = readFileSync(path.join(ROOT, '启动.bat'), 'utf8');
    const mainGo = readFileSync(path.join(ROOT, 'server', 'cmd', 'elaina-server', 'main.go'), 'utf8');

    c.ok(/set\s+OPEN_BROWSER=1/i.test(bat), '启动.bat 设置了 OPEN_BROWSER=1');

    // bat 必须用 CRLF：LF 的 .bat 在部分 Windows 环境下 rem 行会被吞掉
    const batBytes = readFileSync(path.join(ROOT, '启动.bat'));
    let crlf = 0;
    for (let i = 1; i < batBytes.length; i++) {
        if (batBytes[i] === 10 && batBytes[i - 1] === 13) crlf++;
    }
    c.ok(crlf >= 5, '启动.bat 使用 CRLF 换行（实得 ' + crlf + ' 行）');

    c.ok(!(batBytes[0] === 0xEF && batBytes[1] === 0xBB && batBytes[2] === 0xBF),
        '启动.bat 没有 UTF-8 BOM（有的话第一行命令不执行）');

    // 回退到 ..\server 只用于安装包布局；开发目录即使名为 app 也要走 server\bin，
    // 否则构建产物写好后仍会去跑仓库外的旧 exe。
    const serverFallback = bat.split(/\r?\n/)
        .find((line) => line.includes('set "SERVER=..\\server\\elaina-server.exe"')) || '';
    c.ok(serverFallback.includes('if not exist "server\\go.mod"'),
        '启动.bat 的 ..\\server 回退只用于安装包布局（开发目录不采用外部 exe）');

    // Go 服务端：开关判断 + 一定要判等于 '1'（不能只判"存在"，否则 0 也会开）
    c.ok(/OPEN_BROWSER"\) != "1"/.test(mainGo),
        'Go 服务端只认 OPEN_BROWSER == 1（值为 0 时不该开）');
    // 时机：打开浏览器的调用必须落在监听结果之后（logListening 之后）
    const listenAt = mainGo.indexOf('logListening(cfg, log, port');
    const openAt = mainGo.indexOf('openBrowser', listenAt);
    c.ok(listenAt >= 0 && openAt > listenAt,
        '打开浏览器的时机在监听事实行之后');

    // 端口策略：只绑配置里的那一个端口，占用不静默换端口；占用者是本项目实例时按「已在运行」处理。
    // 监听预留（httpapi.Listen）前移到数据迁移之前：重复实例先退出，不先改数据。
    c.ok(/httpapi\.Listen\(cfg, log, cfg\.Port\)/.test(mainGo),
        '桌面入口先预留监听再迁移数据（重复实例不会先改认证/数据库）');
    c.ok(/mux\.Start\(authStore, server, cert\)/.test(mainGo),
        '预留的监听在初始化完成后才开始分发请求');
    c.ok(!/portScanSpan/.test(mainGo), '不再自动往上扫端口（端口以 data/config.json 为准）');
    c.ok(/isOurInstance\(cfg\.Port\)/.test(mainGo),
        '绑不上时先认占用者是不是本项目实例（重复双击不该起第二个服务）');
    c.ok(/exitAlreadyRunning\s*=\s*3/.test(mainGo),
        '已有实例时的退出码是 3（与启动.bat 约定一致）');
    c.ok(/if\s+%errorlevel%==3\s*\(/i.test(bat)
        && /已有另一个 ElainaChat 实例在运行/.test(bat)
        && /pause/i.test(bat),
        '启动.bat 认出退出码 3 后停留说明原因（不再一闪而过）');

    // 构建前先停同路径旧后端：Windows 会锁住运行中的 exe，且旧进程占着端口时新进程会直接退出。
    c.ok(/:stop_running_server/.test(bat)
        && /Get-CimInstance Win32_Process/.test(bat)
        && /taskkill\s+\/PID/.test(bat),
        '启动.bat 构建/启动前会停掉同路径旧后端');
    c.ok(!/停止\.bat/.test(bat), '启动.bat 不依赖独立的停止脚本');
}

// 构建依赖 / 缓存 / 产物必须留在仓库外（AGENTS.md D23）：这些路径被 .gitignore 排除，git status 不会提示，
// 一旦落成实物目录就会悄悄把仓库撑大。可再生的固定路径允许是目录联接（内容在仓库外），
// 但构建期临时产物不允许留在仓库里，编译脚本也不允许把输出指回工作树。
async function caseBuildOutputsOutside(c) {
    // Windows 目录联接在 Node 里 lstat 表现为符号链接，用它区分「联接（内容在仓库外）」与「实物目录」。
    const linkState = (rel) => {
        const abs = path.join(ROOT, rel);
        if (!existsSync(abs)) return null;
        try { return lstatSync(abs).isSymbolicLink(); } catch { return false; }
    };

    // 固定路径：不存在（尚未构建）或已是联接都算合规；实物目录/文件即违反。
    const pinned = [
        'dist/Android/node_modules', 'dist/Android/www',
        'dist/Android/android/.gradle', 'dist/Android/android/build', 'dist/Android/android/app/build',
        'dist/Windows/out', 'server/bin',
    ];
    for (const rel of pinned) {
        const linked = linkState(rel);
        c.ok(linked !== false, rel + ' 不在仓库内落实物（应为目录联接或不存在）');
    }

    // 构建期临时产物：cap sync / sync-web.mjs 会整目录删除重建，不能做联接，构建后必须移出。
    for (const rel of [
        'dist/Android/android/app/src/main/jniLibsServer',
        'dist/Android/android/app/src/main/jniLibsServer.staging',
        'dist/Android/android/app/src/main/assets/public',
        'dist/Android/android/capacitor-cordova-android-plugins',
    ]) {
        c.ok(!existsSync(path.join(ROOT, rel)), rel + ' 构建后已移出仓库');
    }

    // Docker 构建上下文（二进制 + 前端副本）是产物：只该由 build-context.mjs 临时生成。
    // 留在仓库里就是一份会随源码分叉的重复前端；.gitignore 排除了它，git status 看不到，
    // 所以这里显式检查。
    c.ok(!existsSync(path.join(ROOT, 'dist', 'Docker', 'build')),
        'dist/Docker/build 是构建上下文，不留在仓库内');

    // 壳编译产物：build.cmd 必须把 -out 指到仓库外，否则每编译一次就落一个 exe 进工作树。
    const shellBuild = readFileSync(path.join(ROOT, 'dist', 'Windows', 'shell', 'build.cmd'), 'utf8');
    c.ok(!/-out:\s*MiniBrowser\.exe/i.test(shellBuild),
        'build.cmd 不把 exe 输出到工作目录（-out 指向仓库外）');
    c.ok(/-out:"%OUTDIR%\\MiniBrowser\.exe"/i.test(shellBuild) && /ELAINA_TOOLS_DIR/.test(shellBuild),
        'build.cmd 的输出目录取自仓库外存放根');
    c.ok(!existsSync(path.join(ROOT, 'dist', 'Windows', 'shell', 'MiniBrowser.exe')),
        'dist/Windows/shell 下没有 MiniBrowser.exe 编译产物');

    // Docker 安装脚本：目标机只有 docker（NAS / 软路由），脚本必须自己在容器里编译，
    // 不能要求宿主机有 Go；构建上下文也只能临时生成，不能把整个仓库传给 docker daemon。
    const dockerDir = path.join(ROOT, 'dist', 'Docker');
    const installSh = path.join(dockerDir, 'install.sh');
    const dockerfileSrc = path.join(dockerDir, 'Dockerfile.src');
    if (existsSync(installSh) && existsSync(dockerfileSrc)) {
        const install = readFileSync(installSh, 'utf8');
        const dfSrc = readFileSync(dockerfileSrc, 'utf8');
        c.ok(/^FROM golang:/m.test(dfSrc) && /go build/.test(dfSrc),
            'Dockerfile.src 在容器内编译（目标机不需要 Go）');
        c.ok(/config\.BuildVersion=\$\{VERSION\}/.test(dfSrc) && /ARG VERSION/.test(dfSrc),
            'Dockerfile.src 把版本编进二进制');
        c.ok(/ARG GOPROXY/.test(dfSrc) && /goproxy\.cn/.test(dfSrc),
            'Dockerfile.src 默认用国内 Go 代理（proxy.golang.org 在国内连不上）');
        // 构建上下文只收 server/ web/ skills/：整个仓库含 dist/（安卓工程）会几十倍膨胀。
        c.ok(/cp -R "\$SOURCE_ROOT\/server" "\$CTX\/server"/.test(install)
            && /cp -R "\$SOURCE_ROOT\/web" "\$CTX\/web"/.test(install)
            && /cp -R "\$SOURCE_ROOT\/skills" "\$CTX\/skills"/.test(install),
            'install.sh 只把 server/web/skills 放进构建上下文');
        // busybox tar 不支持 --strip-components（OpenWrt / 群晖只有 busybox）。
        // 只看有没有把它当 tar 参数传，注释里提到这个词是解释为什么不用它。
        c.ok(!/tar\s+-[a-z]*\s*[^\n]*--strip-components/.test(install),
            'install.sh 不依赖 GNU tar 的 --strip-components（busybox 没有）');
        // 重复安装自己的容器是「升级」，不能报端口被占。
        c.ok(/\[ "\$name" = "\$CONTAINER" \]/.test(install),
            'install.sh 区分「自己的容器占端口（升级）」与「别的容器占端口（报错）」');
        // 数据目录与命名卷二选一：同一路径挂两次会让 --data-dir 静默失效。
        c.ok(/if \[ -n "\$DATA_DIR" \]/.test(install) && /VOLUME_DATA:\/data/.test(install),
            'install.sh 的 --data-dir 与命名卷互斥（同一路径不会挂两次）');
        // 认不出局域网 IP 时不能编一个：容器 / NAT 里的内部地址从别的设备连不上。
        c.ok(/return 0\n/.test(install) && /192\\.168\\.\|10\\./.test(install),
            'install.sh 只把 192.168/10. 段当作局域网地址');
        c.ok(/--network/.test(install) && /docker network ls/.test(install),
            'install.sh 支持指定运行网络（宿主默认 bridge 没出网时）');

        // 入口脚本：绑定挂载的目录属主是宿主用户，容器里要先 chown 再降权。
        // 不做这一步时 -v $PWD/data:/data 会 Permission denied（目录常由 root 创建）。
        const entry = readFileSync(path.join(dockerDir, 'docker-entrypoint.sh'), 'utf8');
        c.ok(/chown -R "\$APP_UID:\$APP_GID"/.test(entry) && /su-exec/.test(entry),
            '入口脚本把绑定挂载目录改属主后降权（root 建的目录也能写）');
        for (const f of ['Dockerfile', 'Dockerfile.src']) {
            const df = readFileSync(path.join(dockerDir, f), 'utf8');
            c.ok(/docker-entrypoint\.sh/.test(df) && /su-exec/.test(df),
                f + ' 用入口脚本并装 su-exec');
            // 固定 USER elaina 会让 chown 那一步没有权限。
            c.ok(!/^USER elaina$/m.test(df),
                f + ' 不用 USER 固定降权（否则入口脚本无法 chown 绑定挂载目录）');
        }

        // CI：多架构构建推到 GHCR。单架构镜像在另一类机器上 exec format error。
        const ciDf = path.join(dockerDir, 'Dockerfile.ci');
        if (existsSync(ciDf)) {
            c.ok(/FROM golang:/.test(readFileSync(ciDf, 'utf8')) && /config\.BuildVersion/.test(readFileSync(ciDf, 'utf8')),
                'Dockerfile.ci 在容器内编译并注入版本');
        }
        const wf = path.join(ROOT, '.github', 'workflows', 'docker.yml');
        if (existsSync(wf)) {
            const flow = readFileSync(wf, 'utf8');
            c.ok(/linux\/amd64,linux\/arm64/.test(flow),
                'workflow 构建多架构镜像（amd64 + arm64）');
            c.ok(/packages: write/.test(flow) && /ghcr\.io/.test(flow),
                'workflow 推 GHCR（用仓库自带 GITHUB_TOKEN）');
            c.ok(/tr '\[:upper:\]' '\[:lower:\]'/.test(flow),
                'workflow 把镜像名转小写（docker tag 不允许大写）');
        } else {
            c.ok(true, '跳过：docker workflow 不在本机');
        }
    } else {
        c.ok(true, '跳过：dist/Docker 安装脚本不在本机');
    }
}

const only = process.argv[2];

// D21 正式发布产物必须经 UPX 压缩：两条命令行的档位不一样，而「用错档位」是实测过的坏包来源
// （安卓 .so 用 --best 或默认档会在 PIE 上产出 checksum error，装上去起不来）。
// 仓库里没有发布产物（构建产物在仓库外），所以日常检查验「配方对不对」；
// 发布前用 ELAINA_CHECK_RELEASE=1 打开产物校验（那时产物必须已生成）。
async function caseReleasePackaging(c) {
    console.log('\n=== D21 发布产物必须 UPX 压缩 ===');
    const androidReadme = readFileSync(path.join(ROOT, 'dist', 'Android', 'README.md'), 'utf8');
    const windowsReadme = readFileSync(path.join(ROOT, 'dist', 'Windows', 'README.md'), 'utf8');
    // AGENTS.md 是本地规则文件（.gitignore 排除），CI / fork 的检出里没有它 —— 缺了就不验
    // 「规则文本是否留了两档」，其余发布文档照旧判。
    const agentsPath = path.join(ROOT, 'AGENTS.md');
    const agents = existsSync(agentsPath) ? readFileSync(agentsPath, 'utf8') : '';

    // 安卓侧必须是 --lzma，且必须附 upx -t 校验。
    c.ok(/upx\s+--lzma/.test(androidReadme),
        '★ APK 的后端 .so 用 upx --lzma（--best 与默认档在 Android PIE 上产出 checksum error 坏包）');
    c.ok(/upx\s+-t/.test(androidReadme),
        '★ APK 侧写了 upx -t 校验（压缩后不校验等于没验）');
    // 桌面侧必须是 --best。
    c.ok(/upx\s+--best/.test(windowsReadme),
        '★ 桌面版 exe 用 upx --best');
    c.ok(/upx\s+-t/.test(windowsReadme),
        '★ 桌面侧写了 upx -t 校验');
    // 规则文本本身要留着这两档差异，否则下一个人会把 --best 套到 .so 上。
    if (agents) {
        c.ok(/upx --lzma/.test(agents) && /upx --best/.test(agents),
            '★ AGENTS.md 记录了「exe --best / so --lzma」的分档');
    } else {
        c.ok(true, '（环境性跳过）没有 AGENTS.md（本地规则文件不入库），分档文本未验');
    }
    // 反向：文档里不得出现「.so 用 --best」这类写法（会让读者直接踩坑）。
    c.ok(!/\.so[^\n]{0,80}upx\s+--best/.test(androidReadme + windowsReadme),
        '文档里没有「.so 用 --best」的写法（那正是坏包成因）');

    if (process.env.ELAINA_CHECK_RELEASE === '1') {
        console.log('  --- 发布模式：校验实际产物 ---');
        const candidates = [];
        const pushIfExists = (rel) => { const p = path.join(ROOT, rel); if (existsSync(p)) candidates.push(p); };
        pushIfExists(path.join('server', 'bin', 'elaina-server.exe'));
        pushIfExists(path.join('dist', 'Windows', 'out', 'ElainaChat.exe'));
        const jniRoot = path.join(ROOT, 'dist', 'Android', 'android', 'app', 'src', 'main', 'jniLibsServer');
        if (existsSync(jniRoot)) {
            for (const abi of readdirSync(jniRoot)) {
                const so = path.join(jniRoot, abi, 'libelaina_server.so');
                if (existsSync(so)) candidates.push(so);
            }
        }
        c.ok(candidates.length > 0,
            '发布模式下找到了待校验的后端二进制（产物没生成就跑发布检查，等于没检查）');
        /** UPX 的标识 "UPX!" 在 PE 头段与 ELF 尾部 stub 里都可能出现，两端各取 64KB 覆盖。 */
        const isUpxCompressed = (file) => {
            const buf = readFileSync(file);
            const head = buf.subarray(0, 65536).toString('latin1');
            const tail = buf.subarray(Math.max(0, buf.length - 65536)).toString('latin1');
            return head.includes('UPX!') || tail.includes('UPX!');
        };
        for (const file of candidates) {
            c.ok(isUpxCompressed(file),
                '★ 产物 ' + path.relative(ROOT, file) + ' 是 UPX 压缩态（发布不带压缩视为未完成）');
        }
    } else {
        c.ok(true, '（日常模式）跳过产物校验；发布前用 ELAINA_CHECK_RELEASE=1 打开');
    }
}

// D22 对外发布文本只写用户可见的内容：内部版本序列、本机路径、签名材料位置、仓库管理事务
// 都不该出现在下载者会读到的地方。开发文档是周期记录，不在判定面内。
async function casePublicReleaseText(c) {
    console.log('=== D22 对外发布文本 ===');
    const files = ['CHANGELOG.md', 'README.md', path.join('dist', 'README.md'),
        path.join('dist', 'Android', 'README.md'), path.join('dist', 'Windows', 'README.md')];
    const BS = String.fromCharCode(92);

    /** D:\... 或 D:/...（排除 http://）。按字符扫，避开正则转义层数。 */
    const hasLocalAbsPath = (line) => {
        for (let i = 0; i + 2 < line.length; i++) {
            if (!/[A-Za-z]/.test(line[i]) || line[i + 1] !== ':') continue;
            const next = line[i + 2];
            if (next !== BS && !(next === '/' && line[i + 3] !== '/')) continue;
            // 盘符前面必须是「词的边界」：行首、空白，或引号/括号/等号这类符号。
            // 这样 `$PWD/data:/data`、`localtime:/etc/localtime` 里的 `a:/`、`e:/`
            // （变量名或路径中段 + 冒号）不会被误判成 `D:/`。
            const before = i > 0 ? line[i - 1] : '';
            if (before === '' || /[\s"'\`(\[{=,:]/.test(before)) return true;
        }
        return false;
    };
    /** 签名材料**位置**（文件名前面带路径分隔符）。按 开发文档 §10：只写文件名不算违规，写了位置才算。 */
    const hasSigningPath = (line) => ['.jks', 'keystore.properties'].some((name) => {
        const at = line.indexOf(name);
        if (at <= 0) return false;
        const prev = line[at - 1];
        return prev === '/' || prev === BS;
    });
    const internalVersion = /内部\s*v?\d+\.\d+\.\d+|随内部|内部版本\s*\d/;
    const repoChores = /仓库瘦身|脚本撤出|工具链归档|签名材料位置/;

    let scanned = 0;
    for (const rel of files) {
        const full = path.join(ROOT, rel);
        if (!existsSync(full)) continue;
        scanned++;
        const text = readFileSync(full, 'utf8');
        const hits = [];
        text.split(String.fromCharCode(10)).forEach((line, i) => {
            if (hasLocalAbsPath(line)) hits.push('本机绝对路径@' + (i + 1));
            if (internalVersion.test(line)) hits.push('内部版本号@' + (i + 1));
            if (repoChores.test(line)) hits.push('仓库管理事务@' + (i + 1));
            if (hasSigningPath(line)) hits.push('签名材料位置@' + (i + 1));
        });
        c.ok(hits.length === 0, rel + ' 不含内部版本号 / 本机路径 / 签名材料位置 / 仓库事务', hits.join('、'));
    }
    c.ok(scanned >= 4, '至少扫到 4 份对外文本（漏扫等于没检查）', '实际 ' + scanned);

    // 「测试期」只在发布公告里禁：它会让用户面对与己无关的工程细节。
    const changelog = readFileSync(path.join(ROOT, 'CHANGELOG.md'), 'utf8');
    c.ok(!/测试期/.test(changelog), 'CHANGELOG 不出现「测试期」字样');
}

// D9 改行为不得让文档过时：文档里的可数事实（检查脚本数 / 扩展包数 / 插槽数 / 脚本加载数）
// 必须写成「以某处为准」，不能写死数字。
// 判定面是对外文档（README + dist 各 README）：开发文档的变更史是周期记录，其中的历史数字
// 属于「当时的事实」，不在此判定面内（与 D22 对开发记录的处理同口径）。
async function caseDocCountableFacts(c) {
    console.log('=== D9 文档不得写死可数事实 ===');
    const files = ['README.md', path.join('dist', 'README.md'),
        path.join('dist', 'Android', 'README.md'), path.join('dist', 'Windows', 'README.md')];
    // 可数事实的四种形态：N 个/项 + 检查|扩展包|插件|插槽|脚本；N 个 JS 脚本
    const countable = /([0-9]+)\s*(?:个|项)\s*(?:检查|扩展包|插件|插槽|脚本)/;
    const scriptsCount = /([0-9]+)\s*个\s*(?:JS|js|前端)\s*(?:脚本|文件)/;

    let scanned = 0;
    for (const rel of files) {
        const full = path.join(ROOT, rel);
        if (!existsSync(full)) continue;
        scanned++;
        const bad = [];
        readFileSync(full, 'utf8').split(String.fromCharCode(10)).forEach((line, i) => {
            const hit = countable.test(line) || scriptsCount.test(line);
            if (!hit) return;
            // 同一行里声明了「以某处为准」就合规：数字存在但被明确标注为「以清单为准」。
            if (/以[^，。]{0,40}为准/.test(line)) return;
            bad.push((i + 1) + ':' + line.trim().slice(0, 60));
        });
        c.ok(bad.length === 0,
            rel + ' 没有写死的可数事实（改写成「以某处为准」，否则数字必随代码漂移）',
            bad.join(' | '));
    }
    c.ok(scanned >= 3, '至少扫到 3 份对外文档（漏扫等于没检查）', '实际 ' + scanned);

    // 反向：README 若列出了「检查项数 / 扩展包数 / 插槽表 / manifest 字段表 / host API 清单」，
    // 改动导致其过时时必须同 PR 改 README —— 这条只能靠「清单是否指向权威处」来判定。
    const readme = readFileSync(path.join(ROOT, 'README.md'), 'utf8');
    c.ok(!/参数与插槽的完整清单见本文件/.test(readme),
        'README 不声称自己持有完整清单（清单应指向 host-slots.js / 开发文档）');
}

// D7 / D10 是「本次 diff」规则，只能按改动集判，不能看文件现状：
//   D7  同一 PR 内 host-slots.js 新增 defineSlot 且 mods.js 的 createHostApi 同步新增成员；
//   D10 本次 diff 出现 dist/Android/www/ 改动（那是 sync-web 的产物，双份代码必然分叉）。
// 基线：默认对比 HEAD（即未提交改动）；CI 里可用 ELAINA_DIFF_BASE 指定目标分支。
// 不是 git 仓库 / git 不可用时整段跳过（环境性），不判红。
async function caseDiffRules(c) {
    const { execFileSync } = await import('node:child_process');
    const base = String(process.env.ELAINA_DIFF_BASE || 'HEAD');
    const runGit = (args) => {
        try {
            return execFileSync('git', args, { cwd: ROOT, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] });
        } catch {
            return null;
        }
    };

    console.log('=== D10 front-end 只改 web/，不改 dist/Android/www/ ===');
    const names = runGit(['diff', '--name-only', base]);
    const cached = runGit(['diff', '--name-only', '--cached']);
    if (names === null) {
        c.ok(true, '（环境性跳过）本机没有可用的 git，D7 / D10 未执行');
        return;
    }
    const changed = `${names}${String.fromCharCode(10)}${cached || ''}`
        .split(String.fromCharCode(10))
        .map((x) => x.trim().replace(/\\/g, '/'))
        .filter(Boolean);
    const wwwChanges = [...new Set(changed.filter((p) => p.startsWith('dist/Android/www/') || p === 'dist/Android/www'))];
    c.ok(wwwChanges.length === 0,
        '★ 本次改动没有碰 dist/Android/www/（D10：前端只改 web/，再用 sync-web 同步）',
        wwwChanges.slice(0, 5).join('、'));

    console.log('=== D7 新插槽不得顺手加 host API ===');
    if (names === null) return;
    const diffText = (pathSpec) => {
        const out = runGit(['diff', '-U0', base, '--', pathSpec]);
        const staged = runGit(['diff', '-U0', '--cached', '--', pathSpec]);
        return `${out || ''}${staged || ''}`;
    };
    /** 取 diff 里所有新增行（去掉 `+++` 文件头）。 */
    const addedLines = (text) => text.split(String.fromCharCode(10))
        .filter((l) => l.startsWith('+') && !l.startsWith('+++'))
        .map((l) => l.slice(1));

    const slotAdded = addedLines(diffText('web/js/host-slots.js'))
        .some((l) => /defineSlot\s*\(/.test(l) && !l.trim().startsWith('//'));
    const apiAdded = addedLines(diffText('web/js/mods.js'))
        .some((l) => {
            if (l.trim().startsWith('//')) return false;
            // createHostApi 里新增成员：`xxx(` 或 `xxx:` 出现在返回对象附近；
            // 这里用「新增行里出现函数/属性成员声明」的宽松判据，命中就要求作者确认。
            return /^\s{8,}[A-Za-z_$][\w$]*\s*[:(]/.test(l) && !/^\s*(if|for|while|return|const|let|var|switch|catch)\b/.test(l);
        });
    c.ok(!(slotAdded && apiAdded),
        '★ 同一改动里没有「新增 defineSlot + 同时给 createHostApi 加成员」（D7：插槽与 API 面要分开加）',
        slotAdded && apiAdded ? 'host-slots.js 新增了 defineSlot，mods.js 新增了 host API 成员' : '');
}

// CI 只该跑仓库自己的检查入口，不该在 workflow 里另列一份模块清单：
// 清单只维护在 scripts/run-checks.mjs，第二份必然漂移 —— 新加的检查不会被跑到，
// 而 CI 仍然显示绿色。所以这里钉的是「入口唯一、环境齐、失败真的红」。
async function caseCiWorkflow(c) {
    const file = path.join(ROOT, '.github', 'workflows', 'check.yml');
    if (!existsSync(file)) {
        c.ok(false, '.github/workflows/check.yml 存在（push / PR 自动跑检查）');
        return;
    }
    const yml = readFileSync(file, 'utf8');

    c.ok(/^\s*pull_request:/m.test(yml) && /^\s*push:/m.test(yml),
        '★ push 与 pull_request 都触发（只跑一边会漏掉另一半提交）');
    c.ok(/fetch-depth:\s*0/.test(yml),
        '★ checkout 取全量历史（D7 / D10 要 diff 到 base，浅克隆会让规则静默失效）');
    c.ok(/ELAINA_DIFF_BASE/.test(yml),
        '★ 把改动基线传给检查脚本（否则 D7 / D10 在干净工作区里恒为空集）');
    c.ok(/go-version(-file)?:/.test(yml),
        '★ 装了 Go（不装时 check-go 与需要真实服务端的用例会整体跳过）');
    c.ok(/npm run check\b/.test(yml),
        '★ 跑的是唯一入口 npm run check（清单以 scripts/run-checks.mjs 为准）');
    c.ok(!/scripts\/check-[a-z]+\.mjs/.test(yml),
        '★ workflow 没有另列检查模块清单（第二份清单会漏跑新模块）');
    c.ok(/pipefail/.test(yml),
        '★ 接日志时保留退出码（少这一句失败会被 tee 吞掉，CI 假绿）');
}

const allCases = [
    { name: '电脑命令与授权（PC 权限双模式）', fn: casePcCommand },
    { name: 'APK 备份接入服务端', fn: caseMobileBackupWiring },
    { name: '启动脚本与自动打开浏览器', fn: caseLaunchScript },
    { name: '构建产物留在仓库外', fn: caseBuildOutputsOutside },
    { name: '发布打包与对外文本 D21 / D22', fn: caseReleasePackaging },
    { name: '对外发布文本 D22', fn: casePublicReleaseText },
    { name: '文档可数事实 D9', fn: caseDocCountableFacts },
    { name: '改动集规则 D7 / D10', fn: caseDiffRules },
    { name: 'CI 自动检查接线', fn: caseCiWorkflow },
];
const cases = only ? allCases.filter((x) => (x.name.includes(only) || x.fn.name.includes(only))) : allCases;

await runChecks({
    title: '系统能力（PC 命令权限 / 危险命令授权 / APK 备份接线）',
    usage: 'node scripts/check-system.mjs [用例名子串]',
    cases,
});

void wait; void freePort;
