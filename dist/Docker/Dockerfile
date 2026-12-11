# ElainaChat 服务端镜像。
#
# 只做「把已编译好的二进制 + 前端 + 插件装进镜像」这一件事：Go 交叉编译在镜像外完成
# （构建机上跑 GOOS=linux GOARCH=arm64/amd64，产物放 build/ 下）。
# 这样镜像构建不需要联网、不需要 Go 工具链，路由器那种只剩几百 MB 的机器也能构建。
#
# 为什么是 alpine 而不是 scratch：容器里要能跑 CA 校验（连模型 API 走 HTTPS），
# 也要有 shell 方便排错。alpine 带 ca-certificates，镜像仍只有十几 MB。
FROM alpine:3.20

# 时区与证书：日志时间戳要跟用户本地一致；CA 用于访问模型 API 与更新检查。
# su-exec 供入口脚本降权（绑定挂载的目录属主通常不是 elaina）。
RUN apk add --no-cache ca-certificates tzdata su-exec \
    && addgroup -g 1000 elaina \
    && adduser -u 1000 -G elaina -s /sbin/nologin -D elaina

# 应用根：二进制、web/、skills/ 都在这里，与桌面版同构（ELAINA_APP_ROOT 指向它）。
WORKDIR /app
COPY build/elaina-server /app/elaina-server
COPY build/web /app/web
COPY build/skills /app/skills
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh

RUN chmod +x /app/elaina-server /usr/local/bin/docker-entrypoint.sh \
    && mkdir -p /data /mods \
    && chown -R elaina:elaina /app /data /mods

# 数据（对话 / 设置 / 密钥 / SQLite）与插件都落在挂载卷里，升级镜像不丢数据。
ENV ELAINA_APP_ROOT=/app \
    DATA_DIR=/data \
    MODS_DIR=/mods \
    HOST=0.0.0.0 \
    PORT=3999 \
    ELAINA_HTTPS=0 \
    OPEN_BROWSER=0 \
    TZ=Asia/Shanghai

# 不以 USER elaina 固定降权：入口脚本要先用 root 把绑定挂载进来的 /data /mods
# 改成运行用户的属主（宿主目录通常属于 root），再降权执行服务端。
EXPOSE 3999

# 健康检查用服务自己的探针：/api/server-info 在鉴权闸门之前，无密码态与设了密码都能回。
# 在部分精简内核（如 OpenWrt 的 4.14）上 docker exec 会因 setns 失败而报错，
# 那种环境里容器状态会一直显示 unhealthy —— 服务本身正常，以能否打开页面为准。
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:3999/api/server-info || exit 1

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
