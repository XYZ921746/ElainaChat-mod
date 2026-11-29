// 手机端启动锁屏：设了访问密码就先要求解锁，输对才继续启动。
//
// 为什么不在服务端拦数据接口：APK 页面在 https://localhost、服务在 http://127.0.0.1:<port>，
// 是跨源，SameSite=Strict 的会话 cookie 不会被发出去。在服务端给 /api/* 加会话要求，
// 结果就是「一设密码，应用立刻全部 401 且没有任何恢复路径」——这条边界由
// server/internal/httpapi/server.go 的 isAuthenticated 明确记着。
//
// 所以锁屏放在页面层：启动流程在读完数据、建首屏之前先问密码。
// 它挡的是「拿到手机的人直接打开应用」，不是「绕过本机进程直接读 data/」——
// 后者需要文件级加密（见开发文档里未做的整库加密）。

let elainaUnlockResolved = false;

/** 等内嵌服务端口就绪（最多 ms 毫秒），返回是否拿到。
 *  只看 window.__nodeBase，不等 __nodeReadyPromise 解析完：那个 promise 还要跑插件路由探测
 *  （最多 10 秒），而锁屏只关心「服务能不能应答」，等它就是白等。
 *  没就绪时 /api/auth/status 会被转发层放行到 WebView 静态服务，拿回来的是 index.html ——
 *  解析失败会走「不锁」分支，等于锁屏在服务慢启动时悄悄失效。 */
async function waitNodeBaseForLock(ms) {
    if (window.__nodeBase) return true;
    const deadline = Date.now() + ms;
    while (Date.now() < deadline) {
        await new Promise((resolve) => setTimeout(resolve, 100));
        if (window.__nodeBase) return true;
    }
    return Boolean(window.__nodeBase);
}

/** 是否需要在启动时锁屏：只有 APK 且已设访问密码。
 *  桌面端不在这里锁 —— 那里由服务端 /login 页把关，页面根本拿不到数据。 */
async function shouldLockOnBoot() {
    if (typeof IS_NATIVE_APP === 'undefined' || !IS_NATIVE_APP) return false;
    // 这一步要先等内嵌服务、再问服务端，冷启动常常超过首帧门的 3 秒兜底。
    // 期间把兜底推后，否则会先露出还没建好的壳层骨架再被锁屏盖住。
    try { window.ElainaUiGate?.hold?.(10000); } catch (e) { /* 门不存在时按无门处理 */ }
    let locked = false;
    if (await waitNodeBaseForLock(8000)) {
        try {
            const res = await fetch('/api/auth/status', { cache: 'no-store' });
            if (res.ok) {
                const json = await res.json();
                // isDefaultPassword 为 true = 还没设置过密码 → 不锁（无密码态本来就没有闸门）。
                locked = Boolean(json && json.ok === true && json.isDefaultPassword === false);
            }
        } catch (e) {
            // 读不到状态时不锁：锁屏本身不该成为打不开应用的原因。
            locked = false;
        }
    }
    // 不锁就把兜底收回常态：留着延后的截止时间会让真正的启动故障多白等几秒。
    if (!locked) {
        try { window.ElainaUiGate?.release?.(); } catch (e) { /* 门不存在时按无门处理 */ }
    }
    return locked;
}

/** 建一个覆盖全屏的解锁层。返回 Promise，输对密码后 resolve。
 *  解锁成功后不立刻摘层：此时首屏还没建，摘掉会露出桌面版骨架。层保持不透明，等 init 末尾调
 *  finishUnlockScreen() 再摘；万一 init 中途失败，超时也会自己摘掉，不能把用户关在锁屏里。 */
function showUnlockScreen() {
    return new Promise((resolve) => {
        const layer = document.createElement('div');
        layer.id = 'elainaUnlockLayer';
        layer.className = 'elaina-unlock-layer';
        layer.innerHTML = [
            '<div class="elaina-unlock-card">',
            '  <div class="elaina-unlock-icon" aria-hidden="true">🔒</div>',
            '  <h1 class="elaina-unlock-title">输入访问密码</h1>',
            '  <p class="elaina-unlock-sub">这台设备设置了访问密码，解锁后才能进入。</p>',
            '  <input id="elainaUnlockPwd" class="elaina-unlock-input" type="password"',
            '         autocomplete="current-password" inputmode="text" placeholder="访问密码" autofocus>',
            '  <button id="elainaUnlockBtn" class="elaina-unlock-btn" type="button">解锁</button>',
            '  <p id="elainaUnlockErr" class="elaina-unlock-err" aria-live="polite"></p>',
            '  <p class="elaina-unlock-forgot">忘记密码：手机上没有重置入口，只能清除本应用的数据重新开始（聊天记录会一并删除）。建议平时在电脑端定期导出备份。</p>',
            '</div>',
        ].join('\n');
        document.body.appendChild(layer);
        // 这里故意不放行首帧门：门继续藏着底下还没建好的壳层，只把锁屏这一块放出来
        // （规则见 base.css 的 html[data-ui-boot] .elaina-unlock-layer）。解锁后 init 建完首屏
        // 才统一揭示，中间不会闪一下桌面版骨架。门自带的兜底仍在，卡死时照样能露出页面。

        const input = layer.querySelector('#elainaUnlockPwd');
        const btn = layer.querySelector('#elainaUnlockBtn');
        const err = layer.querySelector('#elainaUnlockErr');
        let busy = false;

        const unlock = async () => {
            if (busy) return;
            const pwd = String(input.value || '');
            if (!pwd) { err.textContent = '请输入访问密码'; return; }
            busy = true;
            btn.disabled = true;
            err.textContent = '';
            try {
                const res = await fetch('/api/auth/login', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ password: pwd })
                });
                const json = await res.json().catch(() => ({}));
                if (json && json.ok) {
                    elainaUnlockResolved = true;
                    const card = layer.querySelector('.elaina-unlock-card');
                    if (card) {
                        card.innerHTML = '<div class="elaina-unlock-icon" aria-hidden="true">🔒</div>'
                            + '<p class="elaina-unlock-sub">正在进入…</p>';
                    }
                    // 兜底摘层：init 若在中途抛错，没有它锁屏会一直盖着。
                    // 同时放行首帧门 —— 锁屏摘下后底下必须能看见东西，不能留一片空白。
                    setTimeout(() => {
                        try { window.ElainaUiGate?.ready?.(); } catch (e) { /* 门不存在时按无门处理 */ }
                        layer.remove();
                    }, 8000);
                    resolve(true);
                    return;
                }
                err.textContent = String((json && json.message) || '密码不正确');
                input.value = '';
                input.focus();
            } catch (e) {
                err.textContent = '解锁失败：' + ((e && e.message) || e);
            } finally {
                busy = false;
                btn.disabled = false;
            }
        };
        btn.addEventListener('click', () => { void unlock(); });
        input.addEventListener('keydown', (ev) => {
            if (ev.key === 'Enter' && !ev.isComposing) { ev.preventDefault(); void unlock(); }
        });
        try { input.focus({ preventScroll: true }); } catch (e) { input.focus(); }
    });
}

/** init 建完首屏后摘掉解锁层（没锁过时什么也不做）。 */
function finishUnlockScreen() {
    const layer = document.getElementById('elainaUnlockLayer');
    if (!layer) return;
    // 先放行首帧门再摘层：反过来的话摘掉的一瞬间底下还是隐藏态，会闪一下空底。
    try { window.ElainaUiGate?.ready?.(); } catch (e) { /* 门不存在时按无门处理 */ }
    layer.remove();
}

/** 锁屏判定与数据读取并行：返回一个 promise，解锁（或判定为不需要锁）后才 resolve。
 *  为什么并行：判定要先等内嵌服务端口、再问一次服务端，串在 Store.bootstrap() 前面会让
 *  每个用户（包括绝大多数没设密码的）白等这一段。数据读取本身与"有没有设密码"无关。 */
function startUnlockGate() {
    const gate = (async () => {
        if (elainaUnlockResolved) return true;
        if (!await shouldLockOnBoot()) return true;
        // 锁屏期间不能露出半成品首屏：首帧门还没放行，这里也不建壳层。
        await showUnlockScreen();
        return true;
    })();
    // 判定失败的兜底：任何异常都不能让首屏永远等不到这个 promise。
    return gate.catch(() => true);
}

/** 启动流程在读完设置、建首屏之前 await 它；桌面端立刻返回。 */
async function maybeLockOnBoot() {
    await startUnlockGate();
    return true;
}
