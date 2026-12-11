#!/bin/sh
# ElainaChat Mod —— Linux Docker 安装 / 升级 / 卸载脚本。
#
# 用法（在仓库里跑）：
#   sh dist/Docker/install.sh
#
# 在线安装（不下载仓库，脚本自己拉源码）：
#   curl -fsSL https://raw.githubusercontent.com/XYZ921746/ElainaChat-mod/main/dist/Docker/install.sh | sh
#
# 常用参数：
#   --port N              宿主机端口（默认 3999）
#   --allowed-host HOST   额外放行的 Host 头（可重复；默认自动加入本机 IPv4）
#   --data-dir DIR        数据目录（默认 <卷>/elaina-data，用绑定挂载时才需要）
#   --tag TAG             源码版本（默认 main）
#   --source-url URL      源码 tarball 地址（默认从 GitHub 拉；镜像站 / fork 时用）
#   --build-network NET   docker build 用的网络（默认不指定；容器内拉不到依赖时指定 host）
#   --network NET         容器运行用的 docker 网络（默认 bridge；宿主的 bridge 没出网时指定）
#   --goproxy URL         Go 模块代理（默认 goproxy.cn，海外可改成 https://proxy.golang.org,direct）
#   --no-healthcheck      去掉健康检查（精简内核上 docker exec 不可用时）
#   --upgrade             复用已有数据卷重建容器（等价于直接再跑一次脚本）
#   --uninstall           停止并删除容器与镜像（数据卷保留，加 --purge 一并删）
#   --purge               与 --uninstall 连用，连数据卷一起删（会丢对话与设置）
#   -y, --yes             不询问，直接执行
#
# 设计取舍：
#   1) 用 docker run 而不是 docker compose —— NAS / 小主机上 compose 不一定装。
#   2) 在容器里编译（Dockerfile.src）而不是要求宿主机有 Go —— 目标机装 Go 通常不方便。
#   3) 数据与插件走命名卷，升级镜像不丢；卸载默认保留数据。
#   4) 脚本用 POSIX sh，busybox ash（OpenWrt / 群晖）也能跑。

set -eu

REPO="XYZ921746/ElainaChat-mod"
BRANCH="main"
IMAGE="elainachat:latest"
CONTAINER="elainachat"
VOLUME_DATA="elaina-data"
VOLUME_MODS="elaina-mods"

PORT="3999"
ALLOWED_HOSTS=""
DATA_DIR=""
TAG=""
SOURCE_URL=""
BUILD_NETWORK=""
RUN_NETWORK=""
GOPROXY=""
NO_HEALTHCHECK=0
UNINSTALL=0
PURGE=0
ASSUME_YES=0

# —— 输出 ——
# 有颜色就用；重定向到文件或管道时不加转义序列，日志才干净。
if [ -t 1 ] && [ "${NO_COLOR:-}" = "" ]; then
    C_OK=$(printf '\033[32m'); C_WARN=$(printf '\033[33m'); C_ERR=$(printf '\033[31m'); C_OFF=$(printf '\033[0m')
else
    C_OK=""; C_WARN=""; C_ERR=""; C_OFF=""
fi
info() { printf '%s==>%s %s\n' "$C_OK" "$C_OFF" "$*"; }
warn() { printf '%s[警告]%s %s\n' "$C_WARN" "$C_OFF" "$*" >&2; }
die()  { printf '%s[错误]%s %s\n' "$C_ERR" "$C_OFF" "$*" >&2; exit 1; }

# —— 参数 ——
while [ $# -gt 0 ]; do
    case "$1" in
        --port) PORT="${2:-}"; shift 2 ;;
        --allowed-host) ALLOWED_HOSTS="${ALLOWED_HOSTS:+$ALLOWED_HOSTS,}${2:-}"; shift 2 ;;
        --data-dir) DATA_DIR="${2:-}"; shift 2 ;;
        --tag) TAG="${2:-}"; shift 2 ;;
        --source-url) SOURCE_URL="${2:-}"; shift 2 ;;
        --build-network) BUILD_NETWORK="${2:-}"; shift 2 ;;
        --network) RUN_NETWORK="${2:-}"; shift 2 ;;
        --goproxy) GOPROXY="${2:-}"; shift 2 ;;
        --no-healthcheck) NO_HEALTHCHECK=1; shift ;;
        --upgrade) shift ;;
        --uninstall) UNINSTALL=1; shift ;;
        --purge) PURGE=1; shift ;;
        -y|--yes) ASSUME_YES=1; shift ;;
        -h|--help) sed -n '2,30p' "$0" 2>/dev/null || true; exit 0 ;;
        *) die "不认识的参数：$1（--help 看用法）" ;;
    esac
done

case "$PORT" in
    ''|*[!0-9]*) die "端口必须是数字：$PORT" ;;
esac
[ "$PORT" -ge 1 ] && [ "$PORT" -le 65535 ] || die "端口超出范围：$PORT"

# —— 确认 ——
# `curl | sh` 时 stdin 是脚本本身，read 会把脚本吃掉。只有 stdin 是终端时才询问。
confirm() {
    [ "$ASSUME_YES" = "1" ] && return 0
    [ -t 0 ] || return 0
    printf '%s [y/N] ' "$1"
    read -r answer || return 1
    case "$answer" in y|Y|yes|YES) return 0 ;; *) return 1 ;; esac
}

# —— 环境检查 ——
need_docker() {
    command -v docker >/dev/null 2>&1 || die "没有 docker。先安装 Docker Engine：
  Debian/Ubuntu:  curl -fsSL https://get.docker.com | sh
  CentOS/RHEL:    curl -fsSL https://get.docker.com | sh
  Alpine:         apk add docker && rc-update add docker default && service docker start"
    docker info >/dev/null 2>&1 || die "docker 守护进程没在跑（或当前用户没权限）。
  启动：systemctl start docker（OpenWrt：/etc/init.d/dockerd start）
  免 sudo：sudo usermod -aG docker \"\$USER\" 后重新登录"
}

# 拉取 / 下载能力：在线安装时要用。
fetch() {
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$1"
    elif command -v wget >/dev/null 2>&1; then
        wget -q -O - "$1"
    else
        die "需要 curl 或 wget 之一"
    fi
}

# 本机局域网 IPv4：默认加进 ALLOWED_HOSTS，否则从别的设备用「IP:端口」打开会被 403。
#
# 只认 192.168.x / 10.x：这两段几乎一定是局域网地址。不用 `ip route get 1.1.1.1` 的源地址，
# 也不拿 172.16-31 —— 在容器化 / NAT 环境（Android 上的 Droidspaces、docker 默认网桥）里
# 那给出的是内部地址，用户拿它从别的设备根本连不上。
# 认不出时返回空，由调用方提示用户显式传 --allowed-host：编一个地址比不显示更糟。
primary_ipv4() {
    if command -v ip >/dev/null 2>&1; then
        ip -4 -o addr show 2>/dev/null \
            | sed -n 's/.*inet \([0-9.]*\)\/.*/\1/p' \
            | grep -E '^(192\.168\.|10\.)' | head -n1
        return 0
    fi
    if command -v ifconfig >/dev/null 2>&1; then
        ifconfig 2>/dev/null \
            | sed -n 's/.*inet addr:\([0-9.]*\).*/\1/p; s/.*inet \([0-9.]*\) .*/\1/p' \
            | grep -E '^(192\.168\.|10\.)' | head -n1
    fi
}

# —— 卸载 ——
if [ "$UNINSTALL" = "1" ]; then
    need_docker
    info "删除容器 $CONTAINER"
    docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
    info "删除镜像 $IMAGE"
    docker rmi -f "$IMAGE" >/dev/null 2>&1 || true
    if [ "$PURGE" = "1" ]; then
        confirm "连数据卷一起删除？对话、设置、密钥都会丢失" || { info "已保留数据卷"; exit 0; }
        docker volume rm "$VOLUME_DATA" "$VOLUME_MODS" >/dev/null 2>&1 || true
        info "数据卷已删除"
    else
        info "数据卷 $VOLUME_DATA / $VOLUME_MODS 已保留（加 --purge 可一并删除）"
    fi
    exit 0
fi

need_docker

# —— 定位源码 ——
# 两种来源：
#   a) 脚本就在仓库里（dist/Docker/install.sh）—— 直接用当前工作树，改完代码立刻能装
#   b) 通过 curl 管道执行 —— 自己下载 tarball 到临时目录
SCRIPT_DIR=""
if [ -n "${0:-}" ] && [ -f "$0" ]; then
    SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
fi

SOURCE_ROOT=""
WORK_DIR=""
cleanup() { [ -n "$WORK_DIR" ] && rm -rf "$WORK_DIR"; }
trap cleanup EXIT INT TERM

if [ -n "$SCRIPT_DIR" ] && [ -f "$SCRIPT_DIR/../../server/go.mod" ]; then
    SOURCE_ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/../.." && pwd)
    info "使用当前仓库源码：$SOURCE_ROOT"
else
    ref="${TAG:-$BRANCH}"
    WORK_DIR=$(mktemp -d 2>/dev/null || mktemp -d -t elaina)
    info "下载源码 $REPO@$ref"
    mkdir -p "$WORK_DIR/src"
    if [ -n "$SOURCE_URL" ]; then
        # 显式源地址优先：镜像站 / fork / 自建 httpd 都用这条。
        fetch "$SOURCE_URL" > "$WORK_DIR/src.tar.gz" \
            || die "下载源码失败：$SOURCE_URL"
    else
        fetch "https://codeload.github.com/$REPO/tar.gz/refs/heads/$ref" > "$WORK_DIR/src.tar.gz" 2>/dev/null \
            || fetch "https://codeload.github.com/$REPO/tar.gz/refs/tags/$ref" > "$WORK_DIR/src.tar.gz" 2>/dev/null \
            || die "下载源码失败：确认版本 $ref 存在，且网络能访问 github.com"
    fi
    tar -xzf "$WORK_DIR/src.tar.gz" -C "$WORK_DIR/src" \
        || die "解压源码失败"
    # GitHub 的 tarball 顶层有一个 ElainaChat-mod-<ref>/ 目录，但 busybox tar 不支持
    # --strip-components（OpenWrt / 群晖上只有 busybox）。这里解开后自己往下找一层。
    SOURCE_ROOT="$WORK_DIR/src"
    if [ ! -f "$SOURCE_ROOT/server/go.mod" ]; then
        for candidate in "$WORK_DIR/src"/*; do
            if [ -f "$candidate/server/go.mod" ]; then
                SOURCE_ROOT="$candidate"
                break
            fi
        done
    fi
    [ -f "$SOURCE_ROOT/server/go.mod" ] || die "源码包结构不对（缺 server/go.mod）"
fi

# 版本：从 package.json 读，编进二进制。取不到就 dev（服务端会把版本显示成「未知」而不是 0.0.0）。
VERSION="dev"
if [ -f "$SOURCE_ROOT/package.json" ]; then
    VERSION=$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$SOURCE_ROOT/package.json" | head -n1)
    [ -n "$VERSION" ] || VERSION="dev"
fi
info "版本：$VERSION"

# —— 组装构建上下文 ——
# 只放构建需要的东西：整个仓库塞进去会把 dist/（安卓工程、工具链）一起传给 docker daemon。
CTX="$SOURCE_ROOT/dist/Docker/.ctx"
info "组装构建上下文"
rm -rf "$CTX"
mkdir -p "$CTX"
cp -R "$SOURCE_ROOT/server" "$CTX/server"
cp -R "$SOURCE_ROOT/web" "$CTX/web"
cp -R "$SOURCE_ROOT/skills" "$CTX/skills"
cp "$SOURCE_ROOT/dist/Docker/Dockerfile.src" "$CTX/Dockerfile"
# 入口脚本：绑定挂载的 /data /mods 属主是宿主用户，容器里要先 chown 再降权。
cp "$SOURCE_ROOT/dist/Docker/docker-entrypoint.sh" "$CTX/docker-entrypoint.sh"

# —— 构建镜像 ——
set -- build -f "$CTX/Dockerfile" -t "$IMAGE" --build-arg "VERSION=$VERSION"
if [ -n "$GOPROXY" ]; then
    set -- "$@" --build-arg "GOPROXY=$GOPROXY"
fi
if [ -n "$BUILD_NETWORK" ]; then
    set -- "$@" --network "$BUILD_NETWORK"
fi
set -- "$@" "$CTX"

info "构建镜像（首次要拉 Go 基础镜像并下载依赖，几分钟）"
if ! docker "$@"; then
    rm -rf "$CTX"
    die "镜像构建失败。常见原因：
  · 容器内连不上 Go 模块代理 → 加 --goproxy https://goproxy.cn,direct
  · 容器内连不上 docker hub / 基础镜像 → 加 --build-network host 重试
  · 内存不足 → 小内存机器（<1G）先加 swap"
fi
rm -rf "$CTX"

# —— 运行容器 ——
# 端口被占时直接说清楚，而不是让 docker 报一串 iptables 错误。
# 占用者是本脚本自己的容器时不算冲突：下面会先删掉它再重建（这就是「升级」）。
if docker ps --format '{{.Names}} {{.Ports}}' | grep -q ":$PORT->"; then
    holders=$(docker ps --format '{{.Names}} {{.Ports}}' | grep ":$PORT->" | awk '{print $1}')
    foreign=""
    for name in $holders; do
        [ "$name" = "$CONTAINER" ] || foreign="${foreign:+$foreign }$name"
    done
    if [ -n "$foreign" ]; then
        die "端口 $PORT 已被其它容器「$foreign」占用，换一个：--port 其他端口"
    fi
fi

# 默认把本机 IPv4 加进白名单：不加的话从别的设备用「IP:端口」打开会被 Host 白名单 403。
LAN_IP=$(primary_ipv4 || true)
if [ -n "$LAN_IP" ]; then
    case ",$ALLOWED_HOSTS," in
        *",$LAN_IP,"*) ;;
        *) ALLOWED_HOSTS="${ALLOWED_HOSTS:+$ALLOWED_HOSTS,}$LAN_IP" ;;
    esac
fi

info "重建容器 $CONTAINER"
docker rm -f "$CONTAINER" >/dev/null 2>&1 || true

set -- run -d --name "$CONTAINER" --restart unless-stopped \
    -p "$PORT:3999" \
    -v "$VOLUME_MODS:/mods" \
    -e "TZ=${TZ:-Asia/Shanghai}"
if [ -n "$RUN_NETWORK" ]; then
    set -- "$@" --network "$RUN_NETWORK"
fi
# /data 二选一：指定了 --data-dir 就绑定挂载那个目录，否则用命名卷。
# 两个都传会让 docker 对同一路径挂两次（后者覆盖前者），用户以为自己指定了路径、
# 实际数据仍落在卷里。
if [ -n "$DATA_DIR" ]; then
    mkdir -p "$DATA_DIR" 2>/dev/null || die "无法创建数据目录：$DATA_DIR"
    set -- "$@" -v "$DATA_DIR:/data"
else
    set -- "$@" -v "$VOLUME_DATA:/data"
fi
if [ -n "$ALLOWED_HOSTS" ]; then
    set -- "$@" -e "ALLOWED_HOSTS=$ALLOWED_HOSTS"
fi
if [ "$NO_HEALTHCHECK" = "1" ]; then
    set -- "$@" --no-healthcheck
fi
set -- "$@" "$IMAGE"

docker "$@" >/dev/null || die "容器启动失败（docker logs $CONTAINER 看详情）"

# —— 等就绪 ——
# 先试 docker exec；精简内核（OpenWrt 4.14 一类）上 exec 本身会因 setns 失败，
# 那种情况改用宿主机探测。exec 的 stderr 一律吞掉 —— 它对用户没有意义，
# 真正要报的是「有没有就绪」。
info "等待服务就绪"
ready=0
can_exec=1
i=0
while [ "$i" -lt 40 ]; do
    if [ "$can_exec" = "1" ]; then
        if docker exec "$CONTAINER" wget -q -O /dev/null "http://127.0.0.1:3999/api/server-info" >/dev/null 2>&1; then
            ready=1
            break
        fi
        # exec 不可用时（返回非零且不是 wget 的问题）转宿主机探测，后续不再试 exec。
        if ! docker exec "$CONTAINER" true >/dev/null 2>&1; then
            can_exec=0
        fi
    else
        if fetch "http://127.0.0.1:$PORT/api/server-info" >/dev/null 2>&1; then
            ready=1
            break
        fi
    fi
    i=$((i + 1))
    sleep 1
done

echo
if [ "$ready" = "1" ]; then
    info "已就绪"
    if [ "$can_exec" = "0" ]; then
        info "这台机器的内核不支持 docker exec（容器状态可能显示 unhealthy），服务本身正常"
    fi
else
    warn "40 秒内没探测到服务，先看日志：docker logs -f $CONTAINER"
fi

echo
if [ -n "$LAN_IP" ]; then
    printf '  访问地址：%shttp://%s:%s%s\n' "$C_OK" "$LAN_IP" "$PORT" "$C_OFF"
    printf '  本机访问：http://127.0.0.1:%s\n' "$PORT"
else
    # 认不出局域网地址（容器 / NAT 里很常见）：不编一个，直接把要做什么说清楚。
    printf '  访问地址：%shttp://<本机局域网 IP>:%s%s\n' "$C_OK" "$PORT" "$C_OFF"
    printf '  本机访问：http://127.0.0.1:%s\n' "$PORT"
    echo
    warn "没认出本机的局域网地址（可能跑在容器 / NAT 里）。从别的设备访问时："
    echo "    1) 用宿主机自己的局域网 IP 打开 http://<宿主机IP>:$PORT"
    echo "    2) 把它加进白名单后重建：sh install.sh --port $PORT --allowed-host <宿主机IP>"
fi

# 容器内出网检查：模型 API、外部接口、更新检查都要出网。
# 宿主的默认 bridge 被防火墙拦掉时（常见于 NAS / 软路由 / 容器里的 docker），
# 这里会失败 —— 那种情况要换一个能出网的 docker 网络：--network <网络名>。
#
# 判据是「能不能解析域名」，不是 HTTP 状态码：模型 API 对不带 Key 的请求回 401，
# 用状态码判断会把「网络通」误判成「不通」。
if [ "$ready" = "1" ] && [ "$can_exec" = "1" ]; then
    if ! docker exec "$CONTAINER" nslookup api.deepseek.com >/dev/null 2>&1; then
        echo
        warn "容器内解析不了外网域名（模型 API 会失败）。若宿主的默认 bridge 没出网，换一个能出网的网络重建："
        echo "    sh install.sh --port $PORT --network <docker 网络名>"
        echo "  本机可用网络：$(docker network ls --format '{{.Name}}' | tr '\n' ' ')"
    fi
fi
echo
echo "  首次进入没有访问密码 —— 请在「设置 → 高级 → 访问密码」设一个，"
echo "  否则同网段任何人都能操作（含 Agent 执行与文件读写）。"
echo
echo "  常用命令："
echo "    docker logs -f $CONTAINER        # 看日志"
echo "    docker restart $CONTAINER        # 重启"
echo "    sh install.sh                    # 升级（重建镜像与容器，数据保留）"
echo "    sh install.sh --uninstall        # 卸载（数据卷保留）"
