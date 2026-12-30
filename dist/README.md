# dist/ —— 平台壳与适配工程

按目标平台分目录：`dist/Android/` 是**入库**的安卓原生工程（工具链、`www/`、构建缓存、签名文件由 `.gitignore` 排除），`dist/Windows/` 是 Windows 桌面壳源码（C# 壳源码随仓库走；工具链与产物留在本机），`dist/Desktop/` 是跨平台桌面壳源码（Go + MyGo，同样随仓库走）。

**各目录都不提供一键打包脚本**——怎么打包、用什么工具，由 fork 者自行决定；各目录的 `README.md` 只提供本项目作者验证过的做法作为**建议**。签名材料（keystore / 证书）一律不入库，fork 者用自己的签名。

```text
dist/
├─ Docker/                       # Linux 容器部署（**入库**，见 Docker/INSTALL.md）
├─ Android/                      # 安卓原生工程（**入库**，见 Android/README.md）
│  ├─ android/                   # Gradle 工程：app/（Java + res + Manifest）、gradle wrapper
│  ├─ scripts/sync-web.mjs       # 同步 ../../web → www/，并交叉编译 Go 服务端到 jniLibsServer/
│  ├─ capacitor.config.json      # Capacitor 配置
│  ├─ package.json               # Capacitor CLI 与插件依赖
│  └─ gradle-mirrors.init.gradle # Gradle 仓库镜像建议（--init-script 显式指定，可选）
├─ Windows/
│  ├─ shell/                     # WebView2 外壳源码（C# WinForms）与 build.cmd —— 入库
│  ├─ README.md                  # 打包建议（依赖、组装、签名、许可）—— 入库
│  ├─ tools\                     # 本机工具链（不入库）
│  └─ out\                       # 本机打包产物（不入库）
└─ Desktop/
   ├─ shell/                     # 跨平台桌面壳源码（Go + MyGo，系统 WebView）—— 入库
   └─ README.md                  # 编译、依赖与行为说明 —— 入库
```

## 打包产物放哪里

**各平台的产物都放在本目录下的 `out/` 或构建输出目录，不要放到仓库根或源码目录。**

| 平台 | 产物位置 | 说明 |
| --- | --- | --- |
| Windows 便携包 / 安装器 | `dist/Windows/out/` | 目录联接，实物在仓库外；`ElainaChatMod-Setup.exe`、`ElainaChat-Mod-win64-<版本>.zip` |
| 安卓 APK | `dist/Android/android/app/build/outputs/apk/release/` | `app/build` 是目录联接，实物在仓库外 |
| Docker 镜像 | GHCR（GitHub Actions 自动构建，见 `.github/workflows/docker.yml`） | 本地构建时产物在 docker 镜像库；构建上下文 `dist/Docker/build/` 不入库 |

- 这两处都由 `.gitignore` 排除，`git status` 不会提示——**产物不入库**，随 Release 分发。
- 它们是目录联接（junction），指向仓库外的构建根；若某次构建后变成了实物目录，按 `AGENTS.md` D23 移回仓库外再重建联接。
- 阅读产物前先确认壳/APK 里的后端二进制已按 D21 经 UPX 压缩（exe 用 `--best`，安卓 `.so` 用 `--lzma`）。

## 注意：检查脚本会读这里

`dist/Android/scripts/sync-web.mjs` 是检查夹具（`check-go` 断言它交叉编译 Go 服务端到 `jniLibsServer/`，`check-ui` 断言它同步 `web/css/`），`dist/Android` 的 Java 源码被 `check-agent` / `check-go` 直接读取，`dist/Windows/shell/ShellHost.cs` 被 `check-update` 读取。
桌面壳源码有两份：`dist/Windows/shell/`（Windows WebView2 C# 壳）与 `dist/Desktop/shell/`（MyGo 跨平台 Go 壳），见各自 `README.md`。
