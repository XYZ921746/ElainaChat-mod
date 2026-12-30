package httpapi

import (
	"html/template"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
)

// loginTemplate 是未登录时唯一能看到的页面。它不引用任何静态资源：
// 密码没填之前不该依赖 web/ 是否可读，出问题时至少还能登录或看到重置办法。
// 配色/圆角/字体内联了 web/css/themes.css 的 --rd-* 最小子集：同源时读取
// elaina_theme_boot 快照回放用户选择，读不到时跟随系统深浅色。
var loginTemplate = template.Must(template.New("login").Parse(`<!DOCTYPE html>
<html lang="zh-CN" class="rd">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<title>ElainaChat Mod · 需要访问密码</title>
<style>
  * { box-sizing: border-box; }
  [hidden] { display: none !important; }

  /* 主题 token 子集：与 web/css/themes.css 对齐（四套模板 + 深浅两态），只保留登录页用到的项。
     基准 = 暗夜魔女书房（默认 · 浅色）。 */
  html.rd {
    --rd-bg: #f4eee1;
    --rd-body-bg:
      radial-gradient(900px 700px at 14% -12%, #fcf6e8 0%, transparent 56%),
      radial-gradient(900px 720px at 102% 108%, #e7dcc7 0%, transparent 58%),
      #f4eee1;
    --rd-surface: #fbf7ee;
    --rd-surface-2: #f1e8d7;
    --rd-text: #241f18;
    --rd-text-2: #5a5041;
    --rd-text-3: #8b7f6b;
    --rd-accent: #8a6a1f;
    --rd-accent-strong: #6f5315;
    --rd-accent-soft: rgba(138, 106, 31, .1);
    --rd-accent-border: rgba(138, 106, 31, .22);
    --rd-accent-contrast: #fff9ec;
    --rd-accent-2: #5c6f8a;
    --rd-border: rgba(74, 56, 32, .13);
    --rd-border-strong: rgba(74, 56, 32, .26);
    --rd-input: rgba(255, 255, 255, .55);
    --rd-shadow-2: 0 22px 60px rgba(60, 45, 20, .16);
    --rd-danger: #a7473f;
    --rd-danger-soft: rgba(167, 71, 63, .08);
    --rd-danger-border: rgba(167, 71, 63, .24);
    --rd-radius-sm: 9px;
    --rd-radius-md: 13px;
    --rd-radius-lg: 18px;
    --rd-font-ui: "Outfit Variable", "Noto Sans SC", "PingFang SC", "Microsoft YaHei", sans-serif;
    --rd-font-display: "Noto Serif SC", "Songti SC", "SimSun", Georgia, serif;
    --rd-letter: .012em;
    --rd-glow-1: rgba(178, 144, 74, .2);
    --rd-glow-2: rgba(96, 120, 154, .1);
    --rd-stars: none;
    --rd-stars-opacity: 0;
    --rd-selection: rgba(138, 106, 31, .24);
    --rd-blur: none;
    color-scheme: light;
  }
  html.rd[data-theme="dark"] {
    --rd-bg: #0b0e15;
    --rd-body-bg:
      radial-gradient(900px 720px at 18% -12%, #18202e 0%, transparent 56%),
      radial-gradient(1000px 820px at 102% 104%, #141a26 0%, transparent 58%),
      #0b0e15;
    --rd-surface: #121722;
    --rd-surface-2: #171e2a;
    --rd-text: #f0e8d8;
    --rd-text-2: #b6ac98;
    --rd-text-3: #7f7767;
    --rd-accent: #d3b36a;
    --rd-accent-strong: #b8954e;
    --rd-accent-soft: rgba(211, 179, 106, .12);
    --rd-accent-border: rgba(211, 179, 106, .24);
    --rd-accent-contrast: #191307;
    --rd-accent-2: #8fa9c9;
    --rd-border: rgba(214, 190, 140, .11);
    --rd-border-strong: rgba(214, 190, 140, .23);
    --rd-input: rgba(255, 255, 255, .03);
    --rd-shadow-2: 0 24px 64px rgba(0, 0, 0, .55);
    --rd-danger: #e2857d;
    --rd-danger-soft: rgba(226, 133, 125, .08);
    --rd-danger-border: rgba(226, 133, 125, .22);
    --rd-glow-1: rgba(211, 179, 106, .13);
    --rd-glow-2: rgba(108, 138, 188, .1);
    --rd-stars:
      radial-gradient(1px 1px at 12% 18%, rgba(255, 246, 220, .65), transparent 100%),
      radial-gradient(1px 1px at 28% 9%, rgba(255, 246, 220, .38), transparent 100%),
      radial-gradient(1px 1px at 44% 26%, rgba(255, 246, 220, .5), transparent 100%),
      radial-gradient(1px 1px at 63% 12%, rgba(255, 246, 220, .32), transparent 100%),
      radial-gradient(1px 1px at 78% 30%, rgba(255, 246, 220, .5), transparent 100%),
      radial-gradient(1px 1px at 91% 16%, rgba(255, 246, 220, .34), transparent 100%),
      radial-gradient(1px 1px at 7% 58%, rgba(255, 246, 220, .3), transparent 100%),
      radial-gradient(1px 1px at 36% 72%, rgba(255, 246, 220, .4), transparent 100%),
      radial-gradient(1px 1px at 70% 64%, rgba(255, 246, 220, .28), transparent 100%);
    --rd-stars-opacity: .5;
    --rd-selection: rgba(211, 179, 106, .24);
    color-scheme: dark;
  }
  html.rd[data-theme-template="olive"] {
    --rd-bg: #f8f5f2;
    --rd-body-bg:
      radial-gradient(900px 720px at 88% -12%, rgba(189, 199, 154, .3) 0%, transparent 56%),
      radial-gradient(1000px 820px at 24% 104%, rgba(205, 178, 163, .22) 0%, transparent 58%),
      #f8f5f2;
    --rd-surface: #ffffff;
    --rd-surface-2: #f1e8e5;
    --rd-text: #4c3123;
    --rd-text-2: #765e52;
    --rd-text-3: #a48e84;
    --rd-accent: #738746;
    --rd-accent-strong: #5f6e38;
    --rd-accent-soft: rgba(115, 135, 70, .1);
    --rd-accent-border: rgba(115, 135, 70, .28);
    --rd-accent-contrast: #ffffff;
    --rd-accent-2: #e07a45;
    --rd-border: #e6d8cb;
    --rd-border-strong: #d9c7c0;
    --rd-input: #fbf8f1;
    --rd-shadow-2: 0 18px 44px rgba(67, 47, 36, .14);
    --rd-danger: #c2453c;
    --rd-danger-soft: #fdf2f1;
    --rd-danger-border: #efd2cf;
    --rd-radius-sm: 8px;
    --rd-radius-md: 12px;
    --rd-radius-lg: 16px;
    --rd-font-display: "Outfit Variable", "Noto Sans SC", "PingFang SC", "Microsoft YaHei", sans-serif;
    --rd-letter: -.012em;
    --rd-glow-1: rgba(189, 199, 154, .3);
    --rd-glow-2: rgba(205, 178, 163, .24);
    --rd-stars: none;
    --rd-stars-opacity: 0;
    --rd-selection: rgba(115, 135, 70, .25);
    --rd-blur: none;
  }
  html.rd[data-theme-template="olive"][data-theme="dark"] {
    --rd-bg: #1a1712;
    --rd-body-bg:
      radial-gradient(900px 720px at 88% -12%, rgba(167, 187, 108, .07) 0%, transparent 56%),
      radial-gradient(1000px 820px at 24% 104%, rgba(205, 178, 163, .05) 0%, transparent 58%),
      #1a1712;
    --rd-surface: #221e17;
    --rd-surface-2: #2a251c;
    --rd-text: #ede4d3;
    --rd-text-2: #b3a68d;
    --rd-text-3: #7d7462;
    --rd-accent: #a7bb6c;
    --rd-accent-strong: #b9cc82;
    --rd-accent-soft: rgba(167, 187, 108, .13);
    --rd-accent-border: rgba(167, 187, 108, .26);
    --rd-accent-contrast: #232a0d;
    --rd-accent-2: #ff9a6b;
    --rd-border: rgba(214, 203, 168, .12);
    --rd-border-strong: rgba(214, 203, 168, .24);
    --rd-input: rgba(255, 255, 255, .04);
    --rd-shadow-2: 0 20px 50px rgba(0, 0, 0, .5);
    --rd-danger: #ff8b82;
    --rd-danger-soft: rgba(255, 139, 130, .08);
    --rd-danger-border: rgba(255, 139, 130, .22);
    --rd-glow-1: rgba(167, 187, 108, .12);
    --rd-glow-2: rgba(205, 178, 163, .08);
    --rd-stars: none;
    --rd-stars-opacity: 0;
    --rd-selection: rgba(167, 187, 108, .26);
  }
  html.rd[data-theme-template="mist"] {
    --rd-bg: #eef5fa;
    --rd-body-bg:
      radial-gradient(900px 700px at 10% -8%, #f9fdff 0%, transparent 58%),
      radial-gradient(820px 680px at 100% 20%, #f7eef1 0%, transparent 58%),
      radial-gradient(900px 760px at 50% 110%, #e6f2f9 0%, transparent 60%),
      #eef5fa;
    --rd-surface: rgba(255, 255, 255, .78);
    --rd-surface-2: rgba(255, 255, 255, .56);
    --rd-text: #2a3d4a;
    --rd-text-2: #5c7280;
    --rd-text-3: #8199a7;
    --rd-accent: #4d8fb4;
    --rd-accent-strong: #3b7597;
    --rd-accent-soft: rgba(77, 143, 180, .1);
    --rd-accent-border: rgba(77, 143, 180, .22);
    --rd-accent-contrast: #ffffff;
    --rd-accent-2: #c07d92;
    --rd-border: rgba(84, 124, 150, .15);
    --rd-border-strong: rgba(84, 124, 150, .3);
    --rd-input: rgba(255, 255, 255, .65);
    --rd-shadow-2: 0 20px 50px rgba(70, 120, 150, .17);
    --rd-danger: #bf5f63;
    --rd-danger-soft: rgba(191, 95, 99, .08);
    --rd-danger-border: rgba(191, 95, 99, .22);
    --rd-radius-sm: 11px;
    --rd-radius-md: 16px;
    --rd-radius-lg: 22px;
    --rd-letter: .02em;
    --rd-glow-1: rgba(122, 178, 210, .28);
    --rd-glow-2: rgba(226, 169, 184, .22);
    --rd-stars: none;
    --rd-stars-opacity: 0;
    --rd-selection: rgba(77, 143, 180, .22);
    --rd-blur: blur(14px) saturate(1.15);
  }
  html.rd[data-theme-template="mist"][data-theme="dark"] {
    --rd-bg: #0d1a23;
    --rd-body-bg:
      radial-gradient(900px 700px at 8% -10%, #17303f 0%, transparent 58%),
      radial-gradient(800px 660px at 100% 22%, #2a1f2b 0%, transparent 58%),
      radial-gradient(900px 760px at 50% 112%, #112531 0%, transparent 60%),
      #0d1a23;
    --rd-surface: rgba(22, 38, 49, .8);
    --rd-surface-2: rgba(30, 50, 63, .7);
    --rd-text: #e8f2f7;
    --rd-text-2: #a9c1cf;
    --rd-text-3: #718d9c;
    --rd-accent: #8fc3de;
    --rd-accent-strong: #6ea9c7;
    --rd-accent-soft: rgba(143, 195, 222, .12);
    --rd-accent-border: rgba(143, 195, 222, .22);
    --rd-accent-contrast: #0b1a24;
    --rd-accent-2: #d99bb0;
    --rd-border: rgba(160, 200, 225, .12);
    --rd-border-strong: rgba(160, 200, 225, .24);
    --rd-input: rgba(255, 255, 255, .04);
    --rd-shadow-2: 0 22px 54px rgba(0, 0, 0, .5);
    --rd-danger: #ec8f88;
    --rd-danger-soft: rgba(236, 143, 136, .08);
    --rd-danger-border: rgba(236, 143, 136, .22);
    --rd-glow-1: rgba(90, 150, 185, .17);
    --rd-glow-2: rgba(200, 130, 150, .12);
    --rd-stars: none;
    --rd-stars-opacity: 0;
    --rd-selection: rgba(143, 195, 222, .24);
  }
  html.rd[data-theme-template="glass"] {
    --rd-bg: #eef1f7;
    --rd-body-bg:
      radial-gradient(900px 700px at 8% -10%, #e5eaff 0%, transparent 56%),
      radial-gradient(860px 700px at 100% 100%, #e2f6f3 0%, transparent 58%),
      #eef1f7;
    --rd-surface: rgba(255, 255, 255, .66);
    --rd-surface-2: rgba(255, 255, 255, .5);
    --rd-text: #19202e;
    --rd-text-2: #57647a;
    --rd-text-3: #8792a4;
    --rd-accent: #465fd0;
    --rd-accent-strong: #354bb0;
    --rd-accent-soft: rgba(70, 95, 208, .1);
    --rd-accent-border: rgba(70, 95, 208, .22);
    --rd-accent-contrast: #ffffff;
    --rd-accent-2: #48b8b0;
    --rd-border: rgba(30, 45, 80, .11);
    --rd-border-strong: rgba(30, 45, 80, .22);
    --rd-input: rgba(255, 255, 255, .7);
    --rd-shadow-2: 0 22px 54px rgba(60, 80, 120, .16);
    --rd-danger: #bd4b45;
    --rd-danger-soft: rgba(189, 75, 69, .08);
    --rd-danger-border: rgba(189, 75, 69, .22);
    --rd-radius-sm: 10px;
    --rd-radius-md: 14px;
    --rd-radius-lg: 18px;
    --rd-font-display: "Outfit Variable", "Noto Sans SC", "PingFang SC", "Microsoft YaHei", sans-serif;
    --rd-letter: -.01em;
    --rd-glow-1: rgba(120, 150, 255, .28);
    --rd-glow-2: rgba(90, 210, 195, .18);
    --rd-stars: none;
    --rd-stars-opacity: 0;
    --rd-selection: rgba(70, 95, 208, .22);
    --rd-blur: blur(18px) saturate(1.2);
  }
  html.rd[data-theme-template="glass"][data-theme="dark"] {
    --rd-bg: #0b0d12;
    --rd-body-bg:
      radial-gradient(900px 700px at 6% -10%, #151b2b 0%, transparent 56%),
      radial-gradient(860px 700px at 100% 104%, #0d2020 0%, transparent 58%),
      #0b0d12;
    --rd-surface: rgba(255, 255, 255, .045);
    --rd-surface-2: rgba(255, 255, 255, .07);
    --rd-text: #eef0f5;
    --rd-text-2: #a9b1c2;
    --rd-text-3: #737d91;
    --rd-accent: #a4b8ff;
    --rd-accent-strong: #7f98f0;
    --rd-accent-soft: rgba(164, 184, 255, .12);
    --rd-accent-border: rgba(164, 184, 255, .22);
    --rd-accent-contrast: #10131c;
    --rd-accent-2: #7ce2d6;
    --rd-border: rgba(255, 255, 255, .08);
    --rd-border-strong: rgba(255, 255, 255, .16);
    --rd-input: rgba(255, 255, 255, .04);
    --rd-shadow-2: 0 24px 60px rgba(0, 0, 0, .55);
    --rd-danger: #ec8f88;
    --rd-danger-soft: rgba(236, 143, 136, .08);
    --rd-danger-border: rgba(236, 143, 136, .2);
    --rd-glow-1: rgba(120, 150, 255, .15);
    --rd-glow-2: rgba(90, 220, 200, .1);
    --rd-stars:
      radial-gradient(1px 1px at 15% 22%, rgba(220, 230, 255, .4), transparent 100%),
      radial-gradient(1px 1px at 42% 8%, rgba(220, 230, 255, .28), transparent 100%),
      radial-gradient(1px 1px at 68% 18%, rgba(220, 230, 255, .34), transparent 100%),
      radial-gradient(1px 1px at 88% 36%, rgba(220, 230, 255, .22), transparent 100%);
    --rd-stars-opacity: .35;
    --rd-selection: rgba(164, 184, 255, .24);
  }

  html, body { margin: 0; }
  html.rd { background: var(--rd-bg); }
  html.rd body {
    min-height: 100vh;
    min-height: 100dvh;
    display: flex;
    padding: calc(24px + env(safe-area-inset-top, 0px)) 20px calc(24px + env(safe-area-inset-bottom, 0px));
    background: var(--rd-body-bg);
    color: var(--rd-text);
    font-family: var(--rd-font-ui);
    -webkit-font-smoothing: antialiased;
    position: relative;
  }
  html.rd body::before,
  html.rd body::after {
    content: "";
    position: fixed;
    inset: 0;
    pointer-events: none;
    z-index: 0;
  }
  html.rd body::before {
    background:
      radial-gradient(760px 620px at 8% -8%, var(--rd-glow-1), transparent 62%),
      radial-gradient(720px 620px at 104% 104%, var(--rd-glow-2), transparent 62%);
  }
  html.rd body::after {
    background-image: var(--rd-stars);
    opacity: var(--rd-stars-opacity);
  }
  html.rd ::selection { background: var(--rd-selection); }

  .card {
    position: relative;
    z-index: 1;
    width: 100%;
    max-width: 396px;
    margin: auto;
    padding: 30px 28px 24px;
    border-radius: var(--rd-radius-lg);
    background: var(--rd-surface);
    border: 1px solid var(--rd-border-strong);
    box-shadow: var(--rd-shadow-2);
    -webkit-backdrop-filter: var(--rd-blur, none);
    backdrop-filter: var(--rd-blur, none);
    text-align: center;
  }
  .eyebrow {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    margin: 0 0 22px;
    padding: 5px 11px;
    border: 1px solid var(--rd-border);
    border-radius: 999px;
    background: var(--rd-surface-2);
    color: var(--rd-text-3);
    font-size: 10.5px;
    font-weight: 600;
    letter-spacing: .05em;
  }
  .eyebrow::before {
    content: "";
    width: 5px;
    height: 5px;
    border-radius: 50%;
    background: var(--rd-accent);
    box-shadow: 0 0 0 3px var(--rd-accent-soft);
  }
  .lock-badge {
    width: 52px;
    height: 52px;
    margin: 0 auto 14px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    color: var(--rd-accent);
    background: var(--rd-accent-soft);
    border: 1px solid var(--rd-accent-border);
  }
  .lock-badge svg { width: 24px; height: 24px; display: block; }
  h1 {
    margin: 0 0 8px;
    font-family: var(--rd-font-display);
    font-size: 23px;
    font-weight: 700;
    line-height: 1.32;
    letter-spacing: var(--rd-letter);
    color: var(--rd-text);
  }
  .sub {
    margin: 0 0 22px;
    font-size: 12.5px;
    line-height: 1.75;
    color: var(--rd-text-2);
  }

  .field { text-align: left; }
  .field-label {
    display: block;
    margin: 0 0 7px 2px;
    font-size: 11.5px;
    font-weight: 600;
    letter-spacing: .03em;
    color: var(--rd-text-2);
  }
  .input-wrap { position: relative; }
  input {
    width: 100%;
    height: 46px;
    padding: 0 44px 0 14px;
    border-radius: var(--rd-radius-md);
    border: 1px solid var(--rd-border);
    outline: none;
    background: var(--rd-input);
    color: var(--rd-text);
    font-family: inherit;
    /* 16px 起：iOS / 安卓聚焦输入框时不缩放整页 */
    font-size: 16px;
    line-height: 1.5;
    -webkit-appearance: none;
    appearance: none;
    transition: border-color .18s ease, box-shadow .18s ease, background-color .18s ease;
  }
  input::placeholder { color: var(--rd-text-3); }
  /* WebView2（Edge 内核）会给密码框注入原生显隐眼睛，页面已有自己的按钮，这里隐藏避免重复。 */
  input::-ms-reveal { display: none; }
  input:focus { border-color: var(--rd-accent); box-shadow: 0 0 0 3px var(--rd-accent-soft); }
  input[aria-invalid="true"] { border-color: var(--rd-danger-border); }
  input[aria-invalid="true"]:focus { border-color: var(--rd-danger); box-shadow: 0 0 0 3px var(--rd-danger-soft); }
  .reveal {
    position: absolute;
    top: 50%;
    right: 6px;
    width: 34px;
    height: 34px;
    padding: 0;
    display: grid;
    place-items: center;
    transform: translateY(-50%);
    border: none;
    border-radius: var(--rd-radius-sm);
    background: transparent;
    color: var(--rd-text-3);
    cursor: pointer;
    transition: color .18s ease, background-color .18s ease;
  }
  .reveal:hover { color: var(--rd-text); background: var(--rd-accent-soft); }
  .reveal svg { width: 18px; height: 18px; display: block; }

  .submit {
    width: 100%;
    height: 46px;
    margin-top: 14px;
    border: 1px solid transparent;
    border-radius: var(--rd-radius-md);
    cursor: pointer;
    font-family: inherit;
    font-size: 14.5px;
    font-weight: 600;
    letter-spacing: var(--rd-letter);
    color: var(--rd-accent-contrast);
    background: var(--rd-accent);
    box-shadow: 0 2px 10px var(--rd-accent-soft);
    transition: filter .18s ease, transform .12s ease, opacity .18s ease;
  }
  .submit:hover { filter: brightness(1.06); }
  .submit:active { transform: translateY(1px); }
  .submit:disabled { opacity: .65; cursor: default; filter: none; transform: none; }
  button:focus-visible, a:focus-visible { outline: 2px solid var(--rd-accent-2); outline-offset: 2px; }

  .err {
    min-height: 18px;
    margin: 10px 0 0;
    font-size: 12px;
    line-height: 1.6;
    color: var(--rd-danger);
  }
  .err:not(:empty) {
    padding: 8px 12px;
    border-radius: var(--rd-radius-sm);
    background: var(--rd-danger-soft);
    border: 1px solid var(--rd-danger-border);
  }
  .links { margin-top: 6px; display: flex; justify-content: center; }
  .link-btn {
    padding: 6px 12px;
    border: none;
    border-radius: var(--rd-radius-sm);
    background: transparent;
    color: var(--rd-accent-strong);
    font-family: inherit;
    font-size: 12.5px;
    font-weight: 600;
    cursor: pointer;
    transition: background-color .18s ease;
  }
  .link-btn:hover { background: var(--rd-accent-soft); }
  .hint {
    margin: 0;
    font-size: 11.5px;
    line-height: 1.8;
    color: var(--rd-text-2);
  }
  .hint-panel {
    margin-top: 10px;
    padding: 12px 14px;
    border-radius: var(--rd-radius-md);
    border: 1px solid var(--rd-border);
    background: var(--rd-surface-2);
    text-align: left;
    overflow-wrap: anywhere;
  }
  .step-title { margin: 0 0 8px; }
  .step { display: flex; gap: 7px; margin: 0; }
  .step + .step { margin-top: 8px; }
  .step-no { flex: 0 0 auto; color: var(--rd-accent-strong); font-weight: 600; }
  .step-text { min-width: 0; }
  .footnote { color: var(--rd-text-3); text-align: left; }
  .divider { height: 1px; margin: 18px 0 14px; background: var(--rd-border); }
  code {
    padding: 1px 6px;
    border-radius: 6px;
    background: var(--rd-surface);
    border: 1px solid var(--rd-border);
    color: var(--rd-accent-strong);
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 11px;
    overflow-wrap: anywhere;
  }
  a { color: var(--rd-accent-strong); font-weight: 600; }
  @media (max-width: 420px) {
    .card { padding: 26px 20px 20px; }
    h1 { font-size: 21px; }
  }
  @media (prefers-reduced-motion: reduce) {
    *, *::before, *::after { transition: none !important; animation: none !important; }
  }
</style>
<script>
  // 登录页不加载 web/ 的脚本，主题快照只能在这里同步回放：
  // 同源时读 elaina_theme_boot，让登录页跟应用里选的模板 / 深浅色一致；
  // 读不到（跨源、隐私模式、首次打开）时跟随系统深浅色。
  (function () {
    var root = document.documentElement;
    try {
      var snap = JSON.parse(localStorage.getItem('elaina_theme_boot') || 'null');
      if (snap && typeof snap === 'object') {
        if (snap.template) root.setAttribute('data-theme-template', String(snap.template));
        if (snap.dark === 'dark') {
          root.setAttribute('data-theme', 'dark');
          root.style.colorScheme = 'dark';
        }
        if (snap.css) {
          var st = document.createElement('style');
          st.textContent = String(snap.css);
          document.head.appendChild(st);
        }
        return;
      }
    } catch (e) { /* 快照损坏按无快照处理 */ }
    try {
      if (window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches) {
        root.setAttribute('data-theme', 'dark');
        root.style.colorScheme = 'dark';
      }
    } catch (e) { /* 探测失败保持浅色 */ }
  })();
</script>
</head>
<body>
  <main class="card">
    <div class="eyebrow">ElainaChat Mod · 局域网访问</div>
    <div class="lock-badge" aria-hidden="true">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
        <rect x="4.5" y="10.5" width="15" height="10" rx="2.5"></rect>
        <path d="M8.2 10.5V7.8a3.8 3.8 0 0 1 7.6 0v2.7"></path>
        <circle cx="12" cy="15.6" r="1.2" fill="currentColor" stroke="none"></circle>
      </svg>
    </div>
    <h1>需要访问密码</h1>
    <p class="sub">这台设备需要访问密码，请输入后进入。</p>
    <form id="loginForm" novalidate>
      <div class="field">
        <label class="field-label" for="pwd">访问密码</label>
        <div class="input-wrap">
          <input id="pwd" type="password" placeholder="请输入访问密码" autocomplete="current-password" autofocus>
          <button type="button" class="reveal" id="revealBtn" aria-label="显示密码" title="显示密码">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M2.5 12s3.5-6.2 9.5-6.2S21.5 12 21.5 12 18 18.2 12 18.2 2.5 12 2.5 12Z"></path>
              <circle cx="12" cy="12" r="2.7"></circle>
              <path id="eyeOff" d="M4 4l16 16" style="display:none"></path>
            </svg>
          </button>
        </div>
      </div>
      <button type="submit" class="submit" id="submitBtn">进入</button>
    </form>
    <p class="err" id="err" aria-live="polite"></p>
    <div class="links">
      <button type="button" class="link-btn" id="forgotBtn" aria-expanded="false" aria-controls="forgotHint">忘记密码？</button>
    </div>
    <div class="hint hint-panel" id="forgotHint" hidden>
      <p class="step-title">忘记密码只能重置：</p>
      <p class="step"><span class="step-no">①</span><span class="step-text"><code>{{.ConfigPath}}</code> 的 <code>password</code> 就是当前密码（界面改密后写在这里）：直接改成新密码后重启应用；</span></p>
      <p class="step"><span class="step-no">②</span><span class="step-text">那里没写 <code>password</code> 时，删除 <code>{{.AuthPath}}</code> 后重启应用，再回「设置 → 高级 → 访问密码」重新设置。</span></p>
    </div>
    <div class="divider"></div>
    <p class="hint footnote">
      还没设置密码时只有本机能用；设置之后，本机与局域网设备打开应用都需要输入这个密码。<br>
      首次设置请在本机的「设置 → 高级 → 访问密码」里完成。
    </p>
    <div id="httpsWrap" hidden>
      <div class="divider"></div>
      <p class="hint footnote">
        要用语音输入？浏览器规定麦克风只能在 HTTPS 下调用，http 打开的页面一定用不了。<br>
        换成 <a id="httpsLink" href="#">这个 HTTPS 地址</a> 打开即可（首次会提示证书不受信任，
        点「高级」→「继续前往」）。只是聊天的话，现在这个地址就够了。
      </p>
    </div>
  </main>
<script>
  (function () {
    var form = document.getElementById('loginForm');
    var pwd = document.getElementById('pwd');
    var err = document.getElementById('err');
    var submitBtn = document.getElementById('submitBtn');
    var revealBtn = document.getElementById('revealBtn');
    var eyeOff = document.getElementById('eyeOff');

    function showError(message) {
      err.textContent = message;
      pwd.setAttribute('aria-invalid', 'true');
      pwd.focus();
    }

    revealBtn.addEventListener('click', function () {
      var show = pwd.type === 'password';
      pwd.type = show ? 'text' : 'password';
      revealBtn.setAttribute('aria-label', show ? '隐藏密码' : '显示密码');
      revealBtn.setAttribute('title', show ? '隐藏密码' : '显示密码');
      eyeOff.style.display = show ? '' : 'none';
      pwd.focus();
    });

    pwd.addEventListener('input', function () {
      if (err.textContent) err.textContent = '';
      pwd.removeAttribute('aria-invalid');
    });

    document.getElementById('forgotBtn').addEventListener('click', function () {
      var h = document.getElementById('forgotHint');
      var open = h.hidden;
      h.hidden = !open;
      this.setAttribute('aria-expanded', open ? 'true' : 'false');
    });

    // 手机通过「http + 局域网 IP」打开时，语音输入会被浏览器禁用；把可点的 HTTPS 地址摆出来，
    // 用户不用记端口号，也不用自己改协议。
    (function () {
      var isLocal = location.hostname === 'localhost' || location.hostname === '127.0.0.1';
      if (location.protocol !== 'http:' || isLocal) return;
      fetch('/api/server-info')
        .then(function (r) { return r.ok ? r.json() : null; })
        .then(function (j) {
          var p = j && j.httpsPort;
          if (!p) return;
          var path = location.pathname === '/login' ? '/' : location.pathname;
          var url = 'https://' + location.hostname + ':' + p + path + location.search;
          var a = document.getElementById('httpsLink');
          if (a) a.href = url;
          var wrap = document.getElementById('httpsWrap');
          if (wrap) wrap.hidden = false;
        })
        .catch(function () { /* 拿不到就不显示，不影响登录 */ });
    })();

    form.addEventListener('submit', async function (e) {
      e.preventDefault();
      err.textContent = '';
      pwd.removeAttribute('aria-invalid');
      if (!pwd.value) {
        showError('请输入访问密码');
        return;
      }
      submitBtn.disabled = true;
      var label = submitBtn.textContent;
      submitBtn.textContent = '验证中…';
      try {
        var res = await fetch('/api/auth/login', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ password: pwd.value })
        });
        var json = await res.json();
        // next 已由服务端过滤为站内应用页（单个 / 开头、非 //host）；没有就回首页。
        var next = {{.Next}};
        if (json && json.ok) { location.href = next || '/'; return; }
        showError((json && json.message) || '密码不正确');
        pwd.value = '';
      } catch (e2) {
        err.textContent = '网络错误：' + ((e2 && e2.message) || e2);
      } finally {
        submitBtn.disabled = false;
        submitBtn.textContent = label;
      }
    });
  })();
</script>
</body>
</html>`))

// safeNextPath 只放行站内应用页：登录后跳转的目标来自查询串，必须挡住 //host、
// 绝对 URL、反斜杠与控制字符，否则登录页会成为开放重定向的一环。
func safeNextPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw[0] != '/' || strings.HasPrefix(raw, "//") {
		return ""
	}
	if strings.ContainsAny(raw, "\\\r\n\"'<>") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" {
		return ""
	}
	// %2F 解码后可能变成 //host，必须按解码后的 Path 再判一次。
	if !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") || !isAppRoute(u.Path) {
		return ""
	}
	return raw
}

func (s *Server) renderLogin(w http.ResponseWriter, next string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	configPath := s.cfg.ConfigFile
	if configPath == "" {
		configPath = filepath.Join(s.cfg.DataDir, "config.json")
	}
	_ = loginTemplate.Execute(w, struct {
		AuthPath   string
		ConfigPath string
		Next       string
	}{AuthPath: s.auth.AuthFile(), ConfigPath: configPath, Next: next})
}
