#!/usr/bin/env node
// 组装 Docker 镜像的构建上下文：dist/Docker/build/。
//
// 为什么在仓库里跑这一步而不是写进 Dockerfile：
//   1) 目标机（路由器 / 小主机）往往没有 Go 工具链，甚至没有外网 —— 交叉编译必须在
//      有 Go 的机器上完成，镜像构建只负责装文件。
//   2) 镜像构建不该依赖 go mod download（会再下一遍依赖、还要联网）。
//
// 产物布局（与 Dockerfile 的 COPY 一一对应）：
//   dist/Docker/build/elaina-server    交叉编译出的静态二进制
//   dist/Docker/build/web/             前端
//   dist/Docker/build/skills/          本地技能
//
// 用法：
//   node dist/Docker/build-context.mjs                    # 按本机架构猜 GOARCH
//   node dist/Docker/build-context.mjs --arch arm64       # 指定目标架构
//   node dist/Docker/build-context.mjs --arch amd64 --with-mods
//
// 注意：build/ 是构建产物，不入库（.gitignore 已排除 dist/Docker/build/）。

import { spawnSync } from 'node:child_process';
import { cp, mkdir, readFile, rm, stat } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const scriptDirectory = path.dirname(fileURLToPath(import.meta.url));
const projectRoot = path.resolve(scriptDirectory, '..', '..');
const outRoot = path.join(scriptDirectory, 'build');
const serverRoot = path.join(projectRoot, 'server');

const args = process.argv.slice(2);
const withMods = args.includes('--with-mods') || String(process.env.WITH_BUNDLED_MODS || '') === '1';

function argValue(name, fallback) {
    const at = args.indexOf(name);
    if (at >= 0 && args[at + 1]) return args[at + 1];
    return fallback;
}

// 目标架构：默认跟本机一致（x64 → amd64，arm64 → arm64），可用 --arch 覆盖。
function defaultArch() {
    switch (process.arch) {
        case 'arm64': return 'arm64';
        case 'ia32': return '386';
        default: return 'amd64';
    }
}

const arch = argValue('--arch', defaultArch());

// 前端与插件都是纯静态文件：直接复制，不做压缩（镜像层本身会压缩）。
async function copyTree(from, to) {
    if (!(await stat(from).catch(() => null))) {
        throw new Error('源目录不存在：' + from);
    }
    await cp(from, to, { recursive: true });
}

async function main() {
    await rm(outRoot, { recursive: true, force: true });
    await mkdir(outRoot, { recursive: true });

    // 版本编进二进制：镜像里没有 package.json，服务端不注入版本就只能报占位值，
    // 界面显示 0.0.0、更新检查把任何发布都当成新版本。
    const pkg = JSON.parse(await readFile(path.join(projectRoot, 'package.json'), 'utf8'));
    const version = String(pkg.version || '').trim();
    if (!version) throw new Error('package.json 里没有 version，无法给二进制注入版本');

    // 1) 交叉编译服务端。CGO_ENABLED=0 是为了产出静态二进制：
    //    alpine 是 musl，动态链接的 glibc 二进制在里面跑不起来。
    const binaryName = 'elaina-server';
    const outBinary = path.join(outRoot, binaryName);
    const build = spawnSync('go', [
        'build',
        '-trimpath',
        '-ldflags', '-s -w -X elainachat/server/internal/config.BuildVersion=' + version,
        '-o', outBinary,
        './cmd/elaina-server',
    ], {
        cwd: serverRoot,
        stdio: 'inherit',
        env: { ...process.env, GOOS: 'linux', GOARCH: arch, CGO_ENABLED: '0' },
    });
    if (build.error) throw build.error;
    if (build.status !== 0) throw new Error('go build 退出码 ' + build.status);

    // 2) 前端与技能。mods/ 默认不带：与桌面版 fresh clone 一致，插件在应用内安装
    //    （镜像里的 /mods 是空卷，用户装进去的插件在卷里）。
    await copyTree(path.join(projectRoot, 'web'), path.join(outRoot, 'web'));
    await copyTree(path.join(projectRoot, 'skills'), path.join(outRoot, 'skills'));
    if (withMods) {
        await copyTree(path.join(projectRoot, 'mods'), path.join(outRoot, 'mods'));
    }

    const size = await stat(outBinary);
    console.log('已组装 dist/Docker/build（linux/' + arch + '，' +
        (size.size / 1024 / 1024).toFixed(1) + ' MB 二进制' +
        (withMods ? '，含 mods/' : '') + '）');
    console.log('下一步：cd dist/Docker && docker build -t elainachat .');
}

main().catch((err) => {
    console.error(err && err.message ? err.message : err);
    process.exit(1);
});
