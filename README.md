# pi-panel

<p align="center">
  <img src="docs/logo.svg" width="112" alt="pi-panel logo" />
</p>

<p align="center">自托管的树莓派 GPIO 管理面板：在浏览器里设置引脚高低电平，给每个引脚起一个人能记住的名字。</p>

<p align="center">
  <a href="https://github.com/LinuxSuRen/pi-panel/actions/workflows/ci.yml"><img src="https://github.com/LinuxSuRen/pi-panel/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/LinuxSuRen/pi-panel/releases"><img src="https://img.shields.io/github/v/release/LinuxSuRen/pi-panel" alt="Release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/LinuxSuRen/pi-panel" alt="License" /></a>
  <a href="https://github.com/LinuxSuRen/pi-panel"><img src="https://img.shields.io/github/stars/LinuxSuRen/pi-panel?style=flat" alt="Stars" /></a>
</p>

---

pi-panel 是一个**单二进制**的树莓派管理面板。Go 后端直接操作 Linux GPIO 字符设备，Vue 3 前端内嵌在同一个可执行文件里；启动后打开浏览器，就能把 GPIO 17 这样的编号变成「摄像头开关」，并用一个开关控制高低电平。

第一阶段聚焦一件事：**GPIO 输出控制与别名**。已在真实的 **Raspberry Pi 2 Model B Rev 1.1**（Raspbian 13 / Linux 6.18 armv7）上完成高低电平、别名持久化、重启恢复的实测。

![GPIO 管理面板](docs/screenshots/dashboard.png)

<p align="center">
  <img src="docs/screenshots/mobile.png" width="320" alt="移动端 GPIO 面板" />
</p>

## 第一阶段能力

| 能力 | 说明 |
|---|---|
| GPIO 输出 | 支持树莓派 40-pin 排针上的 BCM GPIO 2–27，共 26 个引脚；设置高电平或低电平 |
| 引脚别名 | 每个引脚可设置最多 32 个字符的别名，例如「摄像头开关」「机箱风扇」；别名唯一 |
| 状态持久化 | 电平、别名的写入落盘到 JSON；服务启动时自动恢复上次的电平 |
| 物理位置 | 每个引脚同时显示 BCM 编号与 40-pin 物理针脚号 |
| 单管理员 | 首次启动生成随机强密码，无默认密码；强制修改初始密码 |
| 移动端 | 320px 宽度起可用，手机浏览器可直接操作 |
| 开发模式 | `--backend mock` 在 macOS / Windows / 无 GPIO 环境运行完整 UI |

**电平语义**：开关「开」= 输出 3.3V 高电平，「关」= 输出 0V 低电平（推挽输出），不是高阻态。

## 硬件与系统要求

- **已验证**：Raspberry Pi 2 Model B Rev 1.1（BCM2836，armv7），Raspbian GNU/Linux 13，kernel 6.18，`/dev/gpiochip0`
- 其他带 40-pin 排针的树莓派型号理论上可用，但本阶段未逐一验证
- Linux 内核需要 GPIO 字符设备（`/dev/gpiochip0`）；Raspberry Pi OS 默认具备
- 运行用户需要在 `gpio` 组中；Raspberry Pi OS 的 `pi` 用户默认已加入，无需 root
- 发布包为 `linux/armv7`，适用于 32 位 Raspberry Pi OS；64 位系统请使用 `arm64` 包

## 安装

### 方式一：发布二进制（推荐）

从 [Releases](https://github.com/LinuxSuRen/pi-panel/releases) 下载与系统匹配的包。Pi 2B 使用 `linux-armv7`：

```bash
VERSION=0.1.0
curl -fsSL "https://github.com/LinuxSuRen/pi-panel/releases/download/v${VERSION}/pi-panel-${VERSION}-linux-armv7.tar.gz" | tar xz

sudo install -m 0755 pi-panel /usr/local/bin/pi-panel
sudo install -d -o pi -g gpio -m 0750 /var/lib/pi-panel
sudo install -m 0644 deploy/pi-panel.service /etc/systemd/system/pi-panel.service
sudo systemctl daemon-reload
sudo systemctl enable --now pi-panel
```

服务默认以 `pi` 用户运行，监听 `0.0.0.0:8090`，数据目录为 `/var/lib/pi-panel`；如果运行用户不是 `pi`，请同步修改 unit 中的 `User` 与 `Group`。查看首次启动输出：

```bash
sudo journalctl -u pi-panel -n 40 --no-pager
```

如果服务输出不是终端，初始密码不会打印到日志，而是写入 `/var/lib/pi-panel/initial-admin-password`（0600）：

```bash
sudo cat /var/lib/pi-panel/initial-admin-password
```

然后浏览器打开 `http://<树莓派 IP>:8090`。

### 方式二：源码构建

需要 Go 1.26+、Node.js 20+。前端产物会嵌入二进制，所以必须先构建前端：

```bash
git clone https://github.com/LinuxSuRen/pi-panel.git
cd pi-panel
make setup
make build

# 本机没有 GPIO 时：
./bin/pi-panel serve --backend mock --data-dir ./data
```

在树莓派上直接运行：

```bash
./bin/pi-panel serve --listen 0.0.0.0:8090 --data-dir /var/lib/pi-panel
```

> `go install github.com/LinuxSuRen/pi-panel@latest` 只能得到不含前端产物的后端二进制，浏览器会提示前端资源未构建。完整 UI 请使用发布包，或在源码目录执行 `make build`。

### 方式三：容器镜像

镜像支持 `linux/amd64`、`linux/arm64`、`linux/arm/v7`，推送到 `ghcr.io/linuxsuren/pi-panel`。容器需要用 `--device` 暴露 GPIO 字符设备，并把 `gpio` 组的 GID 加给容器进程：

```bash
sudo mkdir -p /var/lib/pi-panel
sudo chown 65532:65532 /var/lib/pi-panel

docker run -d --name pi-panel --restart unless-stopped \
  -p 8090:8090 \
  -v /var/lib/pi-panel:/data \
  --device /dev/gpiochip0 \
  --group-add "$(stat -c '%g' /dev/gpiochip0)" \
  ghcr.io/linuxsuren/pi-panel:latest
```

初始密码在宿主机的 `/var/lib/pi-panel/initial-admin-password`。Pi 2B 运行 32 位系统时，Docker 需使用 `linux/arm/v7` 镜像，上面这条命令会自动选择对应架构。

## 首次登录

1. 打开 `http://<树莓派 IP>:8090`，账号为 `admin`。
2. 初始密码使用上面的方法读取；登录后必须修改密码。
3. 修改成功后，`initial-admin-password` 文件会自动删除，其他登录会话会失效。

忘记密码时，停止服务并在树莓派上执行：

```bash
sudo -u pi /usr/local/bin/pi-panel reset-password --data-dir /var/lib/pi-panel
sudo systemctl restart pi-panel
```

新密码同样写入密码文件；重启服务后旧会话失效。

## 使用

- 点引脚卡片右上角的铅笔图标设置别名，例如把 GPIO 17 命名为「摄像头开关」。
- 点卡片右下角的开关切换电平；切换成功会显示「高电平」或「低电平」。
- 服务重启时会自动恢复上次的电平。若某引脚在启动时被其他程序占用，卡片会显示「未接管」，服务日志记录具体原因。
- 状态栏显示已开启引脚数量、设备型号与 GPIO 后端。

**接线前请确认**：

- 树莓派 GPIO 为 3.3V 电平，直接驱动继电器、电机或 5V 设备可能损坏主板；请使用合适的光耦/继电器模块与独立供电。
- 常见的低电平触发继电器模块，「开」往往对应低电平，请按模块说明接线，不要只看面板上的开关文字。
- GPIO 14/15 默认是串口，GPIO 2/3 是 I2C，GPIO 7–11 是 SPI，GPIO 12/13 可作 PWM；把这些引脚设为输出会改变其复用功能，可能影响正在使用这些总线的程序。

## 命令行

```text
pi-panel serve [flags]
pi-panel reset-password [--data-dir DIR]
pi-panel version
```

| 参数 | 默认值 | 说明 |
|---|---|---|
| `--listen` | `:8090` | HTTP 监听地址 |
| `--data-dir` | `./data` | 数据目录，保存管理员、别名和电平 |
| `--backend` | `auto` | `auto`/`native` 使用 `/dev/gpiochip0`；`mock` 使用内存模拟 |
| `--chip` | `gpiochip0` | GPIO 字符设备名称 |
| `--debug` | `false` | 输出调试日志 |

版本号由构建时注入，`pi-panel version` 与 Release tag、容器镜像 tag 同源。

## HTTP API

所有业务接口返回 `{"data": ...}`，错误返回稳定的 `{"error": {"code": "..."}}`。除登录和健康检查外，接口都需要会话 Cookie。

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/api/health` | 健康检查，无需登录 |
| `POST` | `/api/login` | 登录，参数 `username`、`password` |
| `POST` | `/api/logout` | 退出登录 |
| `GET` | `/api/me` | 当前用户与是否必须改密 |
| `PUT` | `/api/password` | 修改密码，参数 `current_password`、`new_password` |
| `GET` | `/api/system` | 主机名、型号、后端、版本 |
| `GET` | `/api/gpios` | 全部引脚、别名与当前电平 |
| `PUT` | `/api/gpios/{pin}` | 设置别名，参数 `alias`；空字符串表示清除 |
| `PUT` | `/api/gpios/{pin}/level` | 设置电平，参数 `level` 为 `0` 或 `1` |

`pin` 使用 BCM 编号，例如 `/api/gpios/17/level`。

## 数据与安全

- `panel.json`：管理员密码哈希（bcrypt）、引脚别名与电平；文件权限 `0600`，数据目录 `0700`。
- `initial-admin-password`：仅在首次启动或重置密码时生成；修改密码成功后自动删除。
- 初始密码使用 `crypto/rand` 生成，20 个字符，排除易混淆字符；不存在任何默认密码。
- 会话 Cookie 为 `HttpOnly` + `SameSite=Lax`，有效期 7 天；会话保存在内存中，服务重启后需要重新登录。
- 登录失败 5 次后按来源 IP 封禁 2 分钟。
- 面板默认以 **HTTP** 监听所有网卡，适合局域网使用。需要公网访问时请放在 HTTPS 反向代理之后，并保留原始 `Host` 头（写操作会校验 `Origin`）。
- GPIO 操作依赖 `/dev/gpiochip0` 的 `gpio` 组权限，不需要 root，也不需要 systemd 提权。

## 开发

```bash
make setup       # 安装 web 与 e2e 依赖
make mock        # 以 mock 后端启动，监听 127.0.0.1:8090

# 前端热更新（另开终端）
cd web && npm run dev

make test        # Go 单元/API 测试 + 前端构建
make e2e         # Playwright 端到端测试（mock 后端）
make lint        # gofmt + go vet
```

本机没有 Playwright 自带 Chromium 时，可复用已安装的 Chrome：

```bash
cd e2e && PLAYWRIGHT_CHANNEL=chrome npm test
```

重新生成 README 截图（需先启动面板并准备一个已知密码）：

```bash
cd e2e
PI_PANEL_BASE_URL=http://127.0.0.1:8090 \
PI_PANEL_PASSWORD='你的密码' \
npm run screenshots
```

项目结构：

```text
cmd/               命令行入口（serve、version、reset-password）
internal/board     树莓派 2B 引脚表
internal/gpio      原生 GPIO 字符设备与 mock 后端
internal/store     JSON 状态持久化
internal/auth      密码、初始密码文件、会话
internal/server    HTTP API、认证、静态资源
web/               Vue 3 前端（构建产物内嵌）
e2e/               Playwright 测试与截图脚本
deploy/            systemd unit
```

## 本阶段不做

输入读取与中断、PWM、定时任务、多用户与权限模型、内置 TLS、GPIO 电平反转（低电平触发适配）、摄像头等具体外设集成。这些留给后续阶段。

## License

[MIT](LICENSE)
