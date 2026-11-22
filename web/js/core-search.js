// 联网搜索：服务商清单与端点解析。请求构造与响应解析在服务端（/api/provider/search，
// 对应 Go 的 internal/relay/search.go）：这里只保留设置页与执行器共用的展示元数据与额度说明。
// 纯数据，无 state 写 / DOM / 网络副作用。
'use strict';

const SEARCH_PROVIDERS = Object.freeze({
    tavily: {
        label: 'Tavily',
        endpoint: 'https://api.tavily.com/search',
        keyHint: 'tvly-...',
        keyUrl: 'tavily.com',
        maxResultsLimit: 20,
        freeNote: '每月 1000 次（无需绑卡）。国内偶尔连接超时。',
        quotaHint: 'Tavily 免费额度是每月 1000 次。到 tavily.com 的 Dashboard 看本月用量；'
            + '额度按自然月重置，不是用完就永久没了。',
    },
    custom: {
        label: '自定义',
        // 端点由用户填，所以这里是函数而不是字符串 —— 见 resolveSearchEndpoint。
        endpoint: () => String(state.settings.searchCustomEndpoint || '').trim(),
        keyHint: '你的 Key',
        keyUrl: '',
        maxResultsLimit: 100,
        freeNote: '用你自己的搜索服务，额度与计费由那边决定。',
        quotaHint: '到你所用的搜索服务控制台查看额度。',
    },
});
/** 默认服务商：Tavily（唯一内置的一家，额度与计费都明确） */
const DEFAULT_SEARCH_PROVIDER = 'tavily';

/** 端点可能是字符串（内置）或函数（自定义源），统一在这里取。 */
function resolveSearchEndpoint(def) {
    const raw = typeof def?.endpoint === 'function' ? def.endpoint() : def?.endpoint;
    return String(raw || '').trim();
}
