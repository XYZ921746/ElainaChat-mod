/* MyGo 壳的页面预注入：MyGo 自己在 Windows 上用 chrome.webview 发字符串协议消息（不能被替换），
   这里只把模组页（如桌宠透明窗）直接发的对象消息转到 Shell.Post；非 Windows 没有 chrome.webview 时补一个最小实现。 */
(function () {
    'use strict';

    // MyGo 每次绑定调用各跑一条 goroutine，同一页连续发的消息要串行，否则挪窗 start/move 会乱序。
    var queue = Promise.resolve();

    function forward(msg) {
        if (typeof msg === 'string') return false;
        var raw;
        try { raw = JSON.stringify(msg); } catch (e) { return true; }
        try {
            if (window.mygo && typeof window.mygo.call === 'function') {
                queue = queue
                    .then(function () { return window.mygo.call('Shell.Post', raw); })
                    .catch(function () {});
            }
        } catch (e) { /* 忽略 */ }
        return true;
    }

    var wv = window.chrome && window.chrome.webview;
    if (wv && typeof wv.postMessage === 'function') {
        if (wv.__elainaShim) return;
        var nativePost = wv.postMessage.bind(wv);
        wv.postMessage = function (msg) {
            if (forward(msg)) return;
            return nativePost(msg);
        };
        try { Object.defineProperty(wv, '__elainaShim', { value: true }); }
        catch (e) { wv.__elainaShim = true; }
        return;
    }

    try {
        if (!window.chrome) window.chrome = {};
        window.chrome.webview = {
            postMessage: function (msg) { forward(msg); },
            addEventListener: function (type, fn) {
                if (type !== 'message' || typeof fn !== 'function' || !window.mygo) return;
                window.mygo.on('elaina:shell', function (data) {
                    try { fn({ data: data }); } catch (e) { /* 单个订阅者出错不外抛 */ }
                });
            },
            removeEventListener: function () {},
        };
    } catch (e) { /* 页面不在 MyGo 里时忽略 */ }
})();
