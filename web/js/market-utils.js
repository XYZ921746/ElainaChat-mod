/* 插件市场纯函数：转义 / 大小格式化 / 包名 / 状态 / 前置分组 / 搜索匹配 / 安装顺序，不依赖市场闭包与 DOM。 */
'use strict';

    function esc(t) {
        return (typeof escapeHtml === 'function') ? escapeHtml(t == null ? '' : t) : String(t == null ? '' : t);
    }

    /** 卡片描述等单行文案：轻量 Markdown 渲染（加粗、行内代码），星号记号不裸奔 */
    function md(t) {
        const s = String(t == null ? '' : t);
        return (window.ElainaReadme && window.ElainaReadme.inline) ? window.ElainaReadme.inline(s) : esc(s);
    }


    function fmtSize(bytes) {
        if (!bytes || bytes < 0) return '';
        return (bytes >= 1048576)
            ? (bytes / 1048576).toFixed(1) + ' MB'
            : Math.max(1, Math.round(bytes / 1024)) + ' KB';
    }

    /** zip 文件名要能让服务端还原出插件 id：`<id>-<version>.zip`（见 server/mods.mjs 的 normalizeModId） */
    function packageNameOf(p) {
        var base = String(p.downloadUrl || '').split('?')[0].split('/').pop() || '';
        if (/\.zip$/i.test(base)) return base;
        return String(p.id) + '-' + (p.version || '0.0.0') + '.zip';
    }


    /* 插件版本按 semver（manifest.version）比方向。只比"不等"的话，本地比商店新也会挂更新角标，
       一键更新就是用商店里的版本覆盖掉更晚的本地版本，而覆盖安装会先删目录、被覆盖的内容不可恢复。
       两边任一解析不了（发布者写了非 semver）就退回"不等即可更新"，否则改个版本写法就永远看不到更新。
       这段是本地纯计算（几毫秒），不走服务端：每个插件列表页都发一次请求换不来任何收益。 */
    function comparePluginVersions(a, b) {
        var parse = function (v) {
            var m = /^(\d+(?:\.\d+)*)(?:-([0-9A-Za-z.-]+))?$/.exec(String(v || '').trim());
            return m ? { nums: m[1].split('.').map(Number), pre: m[2] || '' } : null;
        };
        var x = parse(a), y = parse(b);
        if (!x || !y) return null;
        var len = Math.max(x.nums.length, y.nums.length);
        for (var i = 0; i < len; i++) {
            var xa = x.nums[i] || 0, ya = y.nums[i] || 0;
            if (xa !== ya) return xa > ya ? 1 : -1;
        }
        if (x.pre === y.pre) return 0;
        if (!x.pre) return 1;   // 正式版 > 预发布版
        if (!y.pre) return -1;
        var xs = x.pre.split('.'), ys = y.pre.split('.');
        var plen = Math.max(xs.length, ys.length);
        for (var j = 0; j < plen; j++) {
            if (xs[j] === undefined) return -1;
            if (ys[j] === undefined) return 1;
            if (xs[j] === ys[j]) continue;
            var xn = /^\d+$/.test(xs[j]), yn = /^\d+$/.test(ys[j]);
            if (xn && yn) return Number(xs[j]) > Number(ys[j]) ? 1 : -1;
            if (xn !== yn) return xn ? -1 : 1;   // 数字段 < 字母段
            return xs[j] > ys[j] ? 1 : -1;
        }
        return 0;
    }

    /** 商店版本是否真的比本地新；解析不了时按"不同即可更新"保守处理。 */
    function isNewerVersion(next, cur) {
        var cmp = comparePluginVersions(next, cur);
        if (cmp == null) return String(next || '') !== String(cur || '');
        return cmp > 0;
    }

    /** 卡片状态：未安装 / 已安装 / 可更新 */
    function statusOf(p, installed) {
        var cur = installed.get(p.id);
        if (!cur) return 'absent';
        var mine = String(cur.version || ''), theirs = String(p.version || '');
        if (mine && theirs && isNewerVersion(theirs, mine)) return 'update';
        return 'installed';
    }

    /** 已装插件与商店索引逐条比对：只有商店版本更高才算可更新（与卡片 statusOf 同一条判定，任一边缺版本号就不敢动）。 */
    function updateCandidatesOf(installedList, indexPlugins) {
        var installed = new Map();
        var mine = Array.isArray(installedList) ? installedList : [];
        for (var i = 0; i < mine.length; i++) {
            if (mine[i] && mine[i].id) installed.set(mine[i].id, mine[i]);
        }
        var out = [];
        var idx = Array.isArray(indexPlugins) ? indexPlugins : [];
        for (var j = 0; j < idx.length; j++) {
            var p = idx[j];
            if (!p || !p.id || !installed.has(p.id)) continue;
            var cur = String(installed.get(p.id).version || '');
            var next = String(p.version || '');
            if (cur && next && isNewerVersion(next, cur)) out.push({ plugin: p, current: cur });
        }
        return out;
    }

    /** 批量更新按依赖先行排序：X 依赖 Y 且同批都更时 Y 先装，重扫时才不会拿新 X 配旧依赖。 */
    function sortUpdateFirstDeps(items) {
        var list = Array.isArray(items) ? items.slice() : [];
        var byId = new Map();
        for (var i = 0; i < list.length; i++) byId.set(list[i].plugin.id, list[i]);
        var out = [];
        var done = new Set();
        var guard = list.length + 1;   // 依赖成环时靠它退出，环里的按原序补在尾部
        while (out.length < list.length && guard-- > 0) {
            var progressed = false;
            for (var j = 0; j < list.length; j++) {
                var it = list[j];
                if (done.has(it.plugin.id)) continue;
                var deps = Array.isArray(it.plugin.depends) ? it.plugin.depends : [];
                var ready = deps.every(function (d) { return !byId.has(d) || done.has(d); });
                if (ready) { out.push(it); done.add(it.plugin.id); progressed = true; }
            }
            if (!progressed) break;
        }
        for (var k = 0; k < list.length; k++) {
            if (!done.has(list[k].plugin.id)) out.push(list[k]);
        }
        return out;
    }



    function isPrerequisiteOnly(p, all) {
        if (!p) return false;
        if (p.prerequisite === true) return true;         // 商店声明：进前置区
        if (p.prerequisite === false) return false;       // 商店声明：强制进普通列表（覆盖 kind 推断）
        if (p.hidden === true) return true;               // 兼容 manifest.hidden 透传
        if (p.kind === 'resource') return true;
        if (!p.id) return false;
        var own = Array.isArray(p.depends) ? p.depends : [];
        if (own.length) return false;                     // 自己要别人才完整 → 它是一个功能，不是底座
        return (all || []).some(function (o) {
            return o && o.id !== p.id && Array.isArray(o.depends) && o.depends.indexOf(p.id) >= 0;
        });
    }

    /** 第三方插件：只认商店索引的显式声明（thirdParty === true）——分区与角标都按它走，不做推断：
     * 推断会把官方插件误划出去，也会给恶意条目留「不声明就混进官方区」的路。 */
    function isThirdParty(p) {
        return Boolean(p && p.thirdParty === true);
    }

    /** 第三方里的「已审核」：同样只认显式声明（reviewed === true）。审核状态与投稿方式一一对应——
     * 源码 PR 进本仓库 = 合并即审核通过（代码在仓库里可见可审）；release 下载地址或 topic 自动收录 = 未审核。
     * 客户端按声明展示，不自行推断。 */
    function isReviewedThirdParty(p) {
        return isThirdParty(p) && p.reviewed === true;
    }

    /** 分成「普通扩展 / 前置扩展 / 第三方未审核」三组，顺序保持索引原序：前置与第三方未审核区默认收起但一直列着 ——
     * 用户要单独装、要确认装没装、要看来源都得找得到。已审核的第三方进普通列表（角标标明，无警告）；
     * 未审核的进第三方分区：即使它同时满足前置特征。 */
    function splitMarketPlugins(all) {
        var list = Array.isArray(all) ? all : [];
        var normal = [];
        var prereq = [];
        var third = [];
        for (var i = 0; i < list.length; i++) {
            if (isThirdParty(list[i])) {
                if (isReviewedThirdParty(list[i])) normal.push(list[i]);
                else third.push(list[i]);
            }
            else if (isPrerequisiteOnly(list[i], list)) prereq.push(list[i]);
            else normal.push(list[i]);
        }
        return { normal: normal, prereq: prereq, third: third };
    }


    function matchesQuery(p, q) {
        if (!q) return true;
        var hay = [p.id, p.name, p.description]
            .concat(Array.isArray(p.depends) ? p.depends : [])
            .join(' ').toLowerCase();
        return hay.indexOf(q) >= 0;
    }


    /** 平台分类：mobile / desktop / universal。缺省与非法值都按 universal（通用）处理：第三方商店源不写这字段时，全部插件照常出现在所有分类里。 */
    function platformOf(p) {
        var v = String(p && p.platform || '').toLowerCase();
        return (v === 'mobile' || v === 'desktop') ? v : 'universal';
    }

    /** 平台筛选：all = 全部，但手机设备上不列电脑专用插件（点「电脑」分类才看得到）——
     *  手机装不了 desktop-only 插件，默认列表里混进去只会让用户点了才发现失败。
     *  手机 / 电脑分类各自带上通用插件：通用本来就两边可用，单列一个分类只会逼用户先猜该点哪个。 */
    function matchesPlatform(p, sel, isMobileDevice) {
        var plat = platformOf(p);
        if (sel === 'all') return !(isMobileDevice && plat === 'desktop');
        return plat === sel || plat === 'universal';
    }


    function resolveInstallOrder(p1, byId, installed, visiting) {
        visiting = visiting || new Set();
        var out = [];
        if (!p1 || visiting.has(p1.id)) return out;
        visiting.add(p1.id);
        var deps = Array.isArray(p1.depends) ? p1.depends : [];
        var missingBehind = [];
        for (var d of deps) {
            var dep = byId.get(d);
            if (!dep) {
                // 索引里没有这个依赖就装不了，但别因此把主插件也拦住：把名字带出去由调用方提示。
                missingBehind.push(d);
                continue;
            }
            out = out.concat(resolveInstallOrder(dep, byId, installed, visiting));
        }
        // 已装的依赖不重复下载（用户可能已经装过了）
        if (!installed.has(p1.id)) out.push({ plugin: p1, missingBehind: missingBehind });
        return out;
    }


