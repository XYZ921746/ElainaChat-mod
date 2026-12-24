/* 设置页「!」说明提示：桌面悬停显示，触屏点击显示。
   说明内容放在 .info-tip-src（hidden）里，浮层挂在 body 下的单例上，避免被设置面板的 overflow 裁切。 */
(function () {
    'use strict';

    let pop = null;
    let activeBtn = null;
    let hideTimer = 0;
    const hoverMQ = window.matchMedia ? window.matchMedia('(hover: hover) and (pointer: fine)') : null;

    function canHover() {
        return !hoverMQ || hoverMQ.matches;
    }

    function ensurePop() {
        if (pop) return pop;
        pop = document.createElement('div');
        pop.id = 'infoTipPopover';
        pop.className = 'hidden';
        pop.setAttribute('role', 'tooltip');
        document.body.appendChild(pop);
        return pop;
    }

    function sourceOf(btn) {
        const wrap = btn.closest('.info-tip');
        return wrap ? wrap.querySelector('.info-tip-src') : null;
    }

    function place(btn) {
        const el = ensurePop();
        const rect = btn.getBoundingClientRect();
        const vw = window.innerWidth;
        const vh = window.innerHeight;
        const margin = 10;
        const width = Math.min(320, vw - margin * 2);
        el.style.width = width + 'px';
        const ph = el.offsetHeight;
        let left = rect.left + rect.width / 2 - width / 2;
        left = Math.max(margin, Math.min(left, vw - width - margin));
        let top = rect.top - ph - 8;
        if (top < margin) top = Math.min(vh - ph - margin, rect.bottom + 8);
        el.style.left = Math.round(left) + 'px';
        el.style.top = Math.round(top) + 'px';
    }

    function show(btn) {
        const src = sourceOf(btn);
        if (!src) return;
        const el = ensurePop();
        el.innerHTML = src.innerHTML;
        el.classList.remove('hidden');
        activeBtn = btn;
        btn.setAttribute('aria-expanded', 'true');
        place(btn);
    }

    function hide() {
        if (pop) {
            pop.classList.add('hidden');
            pop.innerHTML = '';
        }
        if (activeBtn) activeBtn.setAttribute('aria-expanded', 'false');
        activeBtn = null;
    }

    function cancelHide() {
        if (hideTimer) { clearTimeout(hideTimer); hideTimer = 0; }
    }

    function scheduleHide() {
        cancelHide();
        hideTimer = setTimeout(hide, 120);
    }

    function tipButton(target) {
        return target && target.closest ? target.closest('.info-tip-btn') : null;
    }

    document.addEventListener('mouseover', (ev) => {
        if (!canHover()) return;
        if (pop && pop.contains(ev.target)) { cancelHide(); return; }
        const btn = tipButton(ev.target);
        if (!btn) return;
        cancelHide();
        if (activeBtn !== btn) show(btn);
    });

    document.addEventListener('mouseout', (ev) => {
        if (!canHover()) return;
        const btn = tipButton(ev.target);
        if (!btn) return;
        if (ev.relatedTarget && pop && pop.contains(ev.relatedTarget)) return;
        scheduleHide();
    });

    document.addEventListener('mouseleave', (ev) => {
        if (!canHover()) return;
        if (pop && pop.contains(ev.target)) scheduleHide();
    }, true);

    document.addEventListener('click', (ev) => {
        const btn = tipButton(ev.target);
        if (btn) {
            ev.preventDefault();
            if (activeBtn === btn && pop && !pop.classList.contains('hidden')) hide();
            else show(btn);
            return;
        }
        if (activeBtn && !(ev.target.closest && ev.target.closest('#infoTipPopover'))) hide();
    });

    document.addEventListener('focusin', (ev) => {
        const btn = tipButton(ev.target);
        if (btn && btn.matches && btn.matches(':focus-visible')) show(btn);
    });

    document.addEventListener('focusout', (ev) => {
        const btn = tipButton(ev.target);
        if (btn) scheduleHide();
    });

    document.addEventListener('keydown', (ev) => {
        if (ev.key === 'Escape') hide();
    });

    window.addEventListener('scroll', () => { if (activeBtn) hide(); }, true);
    window.addEventListener('resize', () => { if (activeBtn) hide(); });
})();
