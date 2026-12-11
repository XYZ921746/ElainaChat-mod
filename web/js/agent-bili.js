// 网瘾鱼模式：AI 去 B 站只读搜索/看视频，把提炼结果写进记忆页的「网瘾鱼」分区。
// 服务端只做搜索与页面阅读，不登录、不发评论、不点赞、不私信。
'use strict';

function biliLearnFailureText(payload) {
    const fallback = String(payload && (payload.message || payload.text) || '网瘾鱼没有找到可以学习的内容');
    switch (String(payload && payload.code || '')) {
        case 'BILI_LOCAL_ONLY':
            return '只有本机能用网瘾鱼模式：B 站抓取由本机服务完成，不向局域网设备开放。';
        case 'AGENT_DISABLED':
            return AGENT_DISABLED_NOTE;
        case 'BILI_DISABLED':
        case 'BROWSER_DISABLED':
            return '网瘾鱼模式没有打开。请在「设置 → 能力 → 网瘾鱼模式」里打开「允许 AI 上网学习」。';
        case 'BILI_TOPIC_REQUIRED':
            return '要给出学习主题，例如「人工智能入门」。';
        case 'BILI_NO_RESULTS':
            return 'B 站搜索页没有解析到视频。可能页面改版或网络受限；换一个主题再试。';
        case 'BILI_SEARCH_FAILED':
            return '这次没连上 B 站搜索页。检查网络后换一个主题再试。';
        case 'BILI_RECOMMEND_FAILED':
            return '这次没拿到 B 站首页推荐。稍后再试一次。';
        case 'BILI_READ_FAILED':
            return '搜到了视频，但公开资料都没能读出来；换一个主题再试。';
        default:
            return fallback;
    }
}

async function runAgentBiliLearn(args, traceItem) {
    const topic = String(args && args.topic || '').trim();
    const source = String(args && args.source || '').trim().toLowerCase();
    const useHome = source === 'home' || !topic;
    const label = useHome ? '首页推荐' : topic;
    const limit = Math.max(1, Math.min(3, Number(args && args.limit) || 2));
    const ownTrace = !traceItem;
    if (ownTrace) {
        traceItem = recordTurnTool({
            kind: 'browse',
            title: '网瘾鱼 · 学习：' + label,
            summary: useHome ? '读 B 站首页推荐' : '去 B 站搜视频并阅读',
            args: JSON.stringify(args || {}),
            state: 'running',
        });
    } else {
        updateTurnTool(traceItem, { kind: 'browse', title: '网瘾鱼 · 学习：' + label, summary: useHome ? '读 B 站首页推荐' : '去 B 站搜视频并阅读' });
    }
    if (IS_NATIVE_APP) {
        const m = '网瘾鱼模式目前只在电脑端开放；手机版后续再接入。';
        updateTurnTool(traceItem, { state: 'stopped', result: m });
        agentSessionRouteResult(m, { progress: false, summary: '网瘾鱼只支持电脑侧' });
        return { ok: false, text: m };
    }
    if (agentAccessDisabled()) {
        updateTurnTool(traceItem, { state: 'stopped', result: AGENT_DISABLED_NOTE });
        agentSessionRouteResult(AGENT_DISABLED_NOTE, { progress: false, summary: 'AI 权限已关闭' });
        return { ok: false, text: AGENT_DISABLED_NOTE };
    }
    if (state.settings.agentBrowserEnabled !== true) {
        const m = '网瘾鱼模式没有打开。请在「设置 → 能力 → 网瘾鱼模式」里打开「允许 AI 上网学习」。';
        updateTurnTool(traceItem, { state: 'stopped', result: m });
        agentSessionRouteResult(m, { progress: false, summary: '网瘾鱼模式没有打开' });
        return { ok: false, text: m };
    }
    if (typeof agentSessionStart === 'function') agentSessionStart(state._agentGoal);
    try {
        const res = await fetch('/api/agent/bili', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ access: currentAgentAccess(), source: useHome ? 'home' : 'search', topic, limit }),
        });
        const payload = await res.json().catch(() => null);
        if (!payload) {
            const m = '网瘾鱼接口返回的不是 JSON（HTTP ' + res.status + '）';
            updateTurnTool(traceItem, { state: 'error', result: m });
            const routed = (typeof agentSessionRouteResult === 'function')
                && agentSessionRouteResult(m, { progress: false, summary: '网瘾鱼学习失败' });
            if (!routed && ownTrace) await explainAgentFailure(m);
            return { ok: false, text: m };
        }
        if (!payload.ok) {
            const m = biliLearnFailureText(payload);
            updateTurnTool(traceItem, { state: 'error', result: m });
            const routed = (typeof agentSessionRouteResult === 'function')
                && agentSessionRouteResult(m, { progress: false, summary: '网瘾鱼学习失败' });
            if (!routed && ownTrace) await explainAgentFailure(m);
            return { ok: false, text: m };
        }
        const text = String(payload.text || '');
        updateTurnTool(traceItem, {
            state: 'ok',
            result: text.length > 5000 ? text.slice(0, 5000) + '\n…（已截断）' : text,
        });
        const summary = '网瘾鱼 · 已读 B 站：' + label;
        const routed = (typeof agentSessionRouteResult === 'function') && agentSessionRouteResult(text, { summary });
        if (!routed && ownTrace) insertAgentResult(text, { continueLoop: true, asContext: true });
        return { ok: true, text: routed ? summary + '（素材已回灌子代理）' : text };
    } catch (err) {
        const reason = String((err && err.message) || err || '网瘾鱼学习失败');
        updateTurnTool(traceItem, { state: 'error', result: reason });
        const routed = (typeof agentSessionRouteResult === 'function')
            && agentSessionRouteResult(reason, { progress: false, summary: '网瘾鱼学习失败' });
        if (!routed && ownTrace) await explainAgentFailure(reason);
        return { ok: false, text: reason };
    }
}

/** 把模型提炼出的学习结果落进「记忆 → 网瘾鱼」。 */
async function runAgentLearnSave(args, traceItem) {
    const title = String(args && args.title || '').trim();
    const summary = String(args && args.summary || '').trim();
    const source = String(args && args.source || '').trim();
    const tags = args && args.tags;
    const ownTrace = !traceItem;
    if (ownTrace) {
        traceItem = recordTurnTool({
            kind: 'memory',
            title: '网瘾鱼 · 写入记忆',
            summary: title || '学习结果',
            args: JSON.stringify({ title, source }),
            state: 'running',
        });
    } else {
        updateTurnTool(traceItem, { kind: 'memory', title: '网瘾鱼 · 写入记忆', summary: title || '学习结果' });
    }
    if (!title || !summary) {
        const m = '写入学习记录需要 title 和 summary。';
        updateTurnTool(traceItem, { state: 'stopped', result: m });
        agentSessionRouteResult(m, { progress: false, summary: '学习记录缺少标题或摘要' });
        return { ok: false, text: m };
    }
    try {
        const entry = saveBiliLearning({ title, summary, source, tags });
        const text = '已写入记忆 → 网瘾鱼：' + entry.title;
        updateTurnTool(traceItem, { state: 'ok', result: text });
        const routed = (typeof agentSessionRouteResult === 'function')
            && agentSessionRouteResult(text, { summary: '学习记录已写入网瘾鱼' });
        if (!routed && ownTrace) insertAgentResult(text, { continueLoop: true, asContext: true });
        return { ok: true, text };
    } catch (err) {
        const reason = String((err && err.message) || err || '学习记录写入失败');
        updateTurnTool(traceItem, { state: 'error', result: reason });
        const routed = (typeof agentSessionRouteResult === 'function')
            && agentSessionRouteResult(reason, { progress: false, summary: '学习记录写入失败' });
        if (!routed && ownTrace) await explainAgentFailure(reason);
        return { ok: false, text: reason };
    }
}
