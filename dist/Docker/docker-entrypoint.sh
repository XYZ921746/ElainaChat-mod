#!/bin/sh
# 容器入口：把挂载进来的数据目录交给运行用户，再降权执行服务端。
#
# 为什么需要这一步：docker run -v $PWD/data:/data 绑定挂载的目录，属主是宿主上的
# 创建者（通常 root）。容器里的服务端以 uid 1000 运行，直接写会 Permission denied。
# 命名卷（-v elaina-data:/data）由 docker 初始化成镜像里的属主，没这个问题；
# 但绑定挂载是「宿主目录原样映射」，属主跟宿主一致。
#
# 只在需要时 chown：目录已经属于 elaina 就跳过，避免每次启动遍历大目录。
set -e

APP_UID=1000
APP_GID=1000

if [ "$(id -u)" = "0" ]; then
    for dir in /data /mods; do
        [ -d "$dir" ] || mkdir -p "$dir"
        owner=$(stat -c '%u:%g' "$dir" 2>/dev/null || echo "")
        if [ "$owner" != "$APP_UID:$APP_GID" ]; then
            chown -R "$APP_UID:$APP_GID" "$dir" 2>/dev/null || true
        fi
    done
    exec su-exec "$APP_UID:$APP_GID" /app/elaina-server "$@"
fi

exec /app/elaina-server "$@"
