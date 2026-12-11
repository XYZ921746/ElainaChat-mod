# ElainaChat Mod 的 Docker 部署（Linux / 群晖 / 软路由）

服务端是一个 Go 单文件二进制，没有运行时依赖。镜像里只有它、前端和证书，
十几 MB；数据与插件走挂载卷，升级镜像不丢。

## 最快的方式：一条命令

目标机上只需要 docker，不需要 Go、不需要 clone 仓库：

```bash
curl -fsSL https://raw.githubusercontent.com/XYZ921746/ElainaChat-mod/main/dist/Docker/install.sh | sh
```

脚本会自己下载源码、在容器里编译、构建镜像、起容器，最后打印访问地址。
常用参数（完整列表见 `sh install.sh --help`）：

```bash
# 换端口
... | sh -s -- --port 8080

# 从别的设备用「宿主机IP:端口」访问时，把那个 IP 放进白名单（脚本认得出本机 IP 时会自动加）
... | sh -s -- --allowed-host 192.168.1.50

# 宿主的默认 docker 网络没有出网（NAS / 软路由常见）：换一个能出网的网络
... | sh -s -- --network host

# 升级（重建镜像与容器，数据卷保留）
... | sh -s -- --upgrade

# 卸载（数据卷保留；加 --purge 连数据一起删）
... | sh -s -- --uninstall
```

raw.githubusercontent.com 访问不了时，用 codeload 下载再执行：

```bash
curl -fsSL -o /tmp/elaina.tar.gz \
  https://codeload.github.com/XYZ921746/ElainaChat-mod/tar.gz/refs/heads/main
tar -xzf /tmp/elaina.tar.gz -C /tmp
sh /tmp/ElainaChat-mod-main/dist/Docker/install.sh
```

## 这个目录里有什么

```
dist/Docker/
├─ install.sh          # 安装 / 升级 / 卸载脚本（POSIX sh，busybox 也能跑）
├─ Dockerfile.src      # 在容器里编译的镜像定义（在线安装走这条）
├─ Dockerfile          # 装已编好二进制的镜像定义（离线 / 无外网构建）
├─ build-context.mjs   # 交叉编译二进制 + 收集 web/、skills/ 到 build/
├─ docker-compose.yml  # 手写 compose 时的参考（端口 / 卷 / 网络）
├─ README.md           # 本文件
└─ build/              # 构建上下文（不入库，build-context.mjs 生成）
```

## 两条构建路线

| 路线 | 用哪份 Dockerfile | 需要什么 | 适合 |
| --- | --- | --- | --- |
| 在线安装（默认） | `Dockerfile.src` | 目标机有 docker，容器内能拉 `golang:alpine` 与 Go 模块 | NAS / 小主机 / 云主机 |
| 离线 / 预编译 | `Dockerfile` | 构建机有 Go；目标机只需 docker | 无外网环境、批量部署 |

在线安装默认把 Go 模块代理设为 `goproxy.cn`（`proxy.golang.org` 在国内基本连不上）。
海外网络可覆盖：`--goproxy https://proxy.golang.org,direct`。

## 预编译路线：构建（在仓库根执行）

```bash
# 1) 组装构建上下文。--arch 按目标机选：x86_64 用 amd64，arm64 用 arm64。
node dist/Docker/build-context.mjs --arch amd64

# 2) 构建镜像
cd dist/Docker
docker build -t elainachat:latest .
```

`--with-mods` 会把仓库 `mods/` 一起打进镜像；默认不带，与桌面版全新 clone 一致
（插件在应用内安装，装在 `/mods` 卷里）。

目标机与构建机架构不同时，`--arch` 必须写对，否则镜像能构建成功但一启动就
`exec format error`。查目标机架构：`uname -m`（`x86_64` → amd64，`aarch64` → arm64）。

## 运行

推荐直接用 `install.sh`。手写 compose 时参考 `docker-compose.yml`：

```bash
cd dist/Docker
docker compose up -d
```

然后打开 `http://<目标机 IP>:3999`。首次进入没有访问密码 —— 请在
**设置 → 高级 → 访问密码** 设一个，否则同网段任何人都能操作（含 Agent 执行与文件读写）。

**用 IP 访问时要设 `ALLOWED_HOSTS`**。服务默认只认 `localhost` 与本机网卡地址，从别的设备
用「宿主机 IP:端口」打开会被 403（防 DNS rebinding）。`install.sh` 认得出本机局域网地址时
会自动加进去；认不出（容器 / NAT 里）会提示你显式传：

```bash
sh install.sh --allowed-host 192.168.0.198
```

多个地址用逗号分隔（`192.168.0.198,elaina.example.com`）。用反代 + 域名时填域名。

**容器出网**。模型 API、外部接口、更新检查都要出网。部分环境（NAS / 软路由 / 容器里的
docker）的默认 bridge 被防火墙拦掉，表现为页面能开但模型请求全失败。换一个能出网的网络：

```bash
sh install.sh --network host
```

`install.sh` 结束时会在容器内解析一次外网域名，不通就提示换网络并列出可用网络。

没有脚本时的手工命令：

```bash
docker run -d --name elainachat \
  -p 3999:3999 \
  -v elaina-data:/data \
  -v elaina-mods:/mods \
  -e TZ=Asia/Shanghai \
  -e ALLOWED_HOSTS=192.168.0.198 \
  --restart unless-stopped \
  elainachat:latest
```

## 卷与数据

| 容器内路径 | 内容 | 说明 |
| --- | --- | --- |
| `/data` | 设置、对话、角色卡、记忆 SQLite、`config.json`、自签证书 | **必须持久化**，升级镜像时保留 |
| `/mods` | 已安装插件 | 插件目录；空卷也能用，插件在应用内装 |

备份：应用内「设置 → 高级 → 导出备份」导出 zip，换机 / 重装后导入。
也可以直接 `docker cp` 整个 `/data`，但 zip 备份跨版本更稳。

## 常用配置（环境变量）

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `PORT` | `3999` | 监听端口 |
| `HOST` | `0.0.0.0` | 监听地址；只给本机用时改 `127.0.0.1` |
| `ELAINA_HTTPS` | `0` | `1` 时同端口开 HTTPS（自签证书，浏览器首次需手动信任） |
| `TZ` | `Asia/Shanghai` | 日志时间戳时区 |
| `ALLOWED_HOSTS` | 空 | 额外允许的 Host 头（用 IP / 域名访问时必填，逗号分隔） |
| `LOG_TO_FILE` | `1` | 日志落盘（`/data/logs`） |

访问密码**不要**用环境变量传：它由应用写进 `/data/config.json`，写在环境变量里
每次 `docker inspect` 都能看到明文。

## 反向代理

用 Nginx / Caddy 反代到 `127.0.0.1:3999` 时，要把域名加进 `ALLOWED_HOSTS`，
否则服务会以「Host 不在允许列表」拒绝（防 DNS rebinding）。
反代需要支持 SSE（`/api/store/stream` 是长连接），别开响应缓冲。

## 排错

```bash
docker logs -f elainachat          # 启动与运行日志
docker exec elainachat wget -qO- http://127.0.0.1:3999/api/server-info
```

- `exec format error`：`--arch` 与目标机不符，重新 `build-context.mjs --arch <正确架构>` 并重建镜像。
- 页面能开但模型请求失败：容器内 DNS / 出网问题。容器里 `wget -qO- https://api.deepseek.com/`
  应返回 401（说明通了）。不通时检查宿主的 docker 网络与防火墙规则。
- 端口被占：改 `PORT` 或 compose 里的宿主机端口映射。

### OpenWrt / 精简内核上的两个已知限制

这两条都是宿主环境造成的，与镜像无关：

1. **容器状态显示 `unhealthy`**：`docker exec` 与健康检查都要新建 namespace，
   部分精简内核（实测 OpenWrt 4.14）不支持，会报
   `OCI runtime exec failed: ... setns process: exit status 1`。
   服务本身照常工作，用浏览器打开页面确认即可。
2. **端口在局域网内打不开**：OpenWrt 的 fw3 防火墙不会为 docker 发布端口自动放行，
   每个端口要单独加一条规则（`src=wan`，`dest_port=<端口>`，`target=ACCEPT`）。
   若 3999 打不开而其它容器端口能开，就是缺这条规则；或改用
   `-p 127.0.0.1:3999:3999` 并只经 SSH 隧道 / 反向代理访问。
   注意：不要对 OpenWrt 执行 `/etc/init.d/firewall restart` —— 它会冲掉 docker 自己
   建立的 iptables 链，之后容器重启会报 `Unable to enable DNAT rule`。真发生了就
   `/etc/init.d/dockerd restart` 重建。

### Android 上的 Droidspaces 容器（实测环境）

本项目实测的一台设备是 **Android + Droidspaces**：Linux 跑在一个 Android 容器里，
局域网能访问的端口由**宿主的 `port_forwards` 列表**决定，不是 OpenWrt 防火墙，
也不是 docker 的 `-p`。所以会出现「容器里 `-p 3999:3999` 起得来、本机 curl 通、
局域网其它机器连不上」。

处置办法：**先看宿主已转发哪些端口，从中挑一个空闲的**，把容器映射到它：

```bash
# 在容器内读宿主给它的转发清单（只读，改它要重启宿主容器，不要动）
cat /run/droidspaces/container.config | grep port_forwards

# 假设列表里有 17860 且没被占用：映射到它，并用 ALLOWED_HOSTS 放行宿主 IP
docker run -d --name elainachat \
  -p 17860:3999 \
  -e ALLOWED_HOSTS=192.168.0.198 \
  ... elainachat:latest
```

访问地址就是 `http://<宿主 IP>:17860`（不是 3999）。想用 3999 必须在宿主侧
（Droidspaces 管理界面 / 宿主配置）把它加进 `port_forwards` 并重启宿主容器。
