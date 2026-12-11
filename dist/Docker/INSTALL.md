# 用 Docker 部署（一条命令）

镜像预构建、多架构（x86_64 / arm64），目标机不需要 Go、不需要源码。

## 安装

```bash
mkdir elainachat
cd elainachat
sudo docker run -itd -p 3999:3999 \
  -v $PWD/data:/data \
  -v $PWD/mods:/mods \
  -e TZ=Asia/Shanghai \
  --name elainachat \
  --restart unless-stopped \
  ghcr.io/xyz921746/elainachat-mod:latest
```

然后打开 `http://<机器IP>:3999`。

首次进入没有访问密码 —— 请在 **设置 → 高级 → 访问密码** 设一个，否则同网段
任何人都能操作（含 Agent 执行与文件读写）。

## 升级

```bash
sudo docker pull ghcr.io/xyz921746/elainachat-mod:latest
sudo docker rm -f elainachat
# 再执行一次上面的 docker run —— 数据在 $PWD/data 里，不会丢
```

数据与插件都在当前目录下的 `data/`、`mods/`，换镜像不影响。

## 说明

- **不需要 `-e ALLOWED_HOSTS`**：服务对「Host 头是纯 IP 字面量」的请求直接放行。
  白名单防的是 DNS rebinding（攻击页面用域名指向内网 IP），IP 直连没有可劫持的域名。
  用**域名**反代访问时才需要把域名加进去：`-e ALLOWED_HOSTS=elaina.example.com`。
- **绑定挂载的目录属主会被自动修正**：容器入口以 root 启动，把 `/data`、`/mods`
  改成运行用户（uid 1000）的属主后再降权执行服务端。所以 `-v $PWD/data:/data`
  里的目录是 root 建的也没关系。
- 镜像以非 root 运行服务端（uid 1000）；只有入口脚本那一小段是 root。
- 端口映射的左边可以换（`-p 8080:3999`），右边固定 3999。
- 用命名卷代替绑定挂载也可以：`-v elaina-data:/data -v elaina-mods:/mods`。

## 常见问题

**`exec format error`**：镜像与机器架构不符。本镜像同时提供 `linux/amd64` 与
`linux/arm64`，docker 会自动选；若报这个错，检查 `docker info` 的 Architecture，
或显式指定：`ghcr.io/xyz921746/elainachat-mod:latest@<digest>`。

**页面能开但模型请求失败**：容器内出网问题。宿主机的默认 docker 网络被防火墙拦掉时
（NAS / 软路由 / 容器里的 docker 常见），换成 host 网络：

```bash
sudo docker run -itd --network host -v $PWD/data:/data ... ghcr.io/xyz921746/elainachat-mod:latest
```

**容器显示 unhealthy 但能用**：部分精简内核（实测 OpenWrt 4.14）不支持 `docker exec`
新建 namespace，健康检查命令起不来。服务本身正常，以能否打开页面为准；想去掉这个
提示可以加 `--no-healthcheck`。

**容器里连不上外网**（`docker logs` 里 DNS 超时）：同上，换 `--network host`，
或指定一个能出网的 docker 网络。

## 自己构建镜像

不想用 GHCR 时，在仓库根：

```bash
node dist/Docker/build-context.mjs --arch arm64    # 目标机是 arm64 就写 arm64
cd dist/Docker && docker build -t elainachat:latest .
```

或者让脚本在目标机上从源码构建（需要 docker，不需要 Go）：

```bash
curl -fsSL https://raw.githubusercontent.com/XYZ921746/ElainaChat-mod/main/dist/Docker/install.sh | sh
```

详见同目录 `README.md` 与 `install.sh --help`。
