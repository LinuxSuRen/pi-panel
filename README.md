# pi-panel

<p align="center">
  <img src="docs/logo.svg" width="112" alt="pi-panel logo" />
</p>

<p align="center">自托管的树莓派设备管理面板：浏览器里管理 GPIO、传感器读数、CPU/内存/磁盘用量、定时任务与高温保护，单二进制部署。</p>

<p align="center">
  <a href="https://github.com/LinuxSuRen/pi-panel/actions/workflows/ci.yml"><img src="https://github.com/LinuxSuRen/pi-panel/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/LinuxSuRen/pi-panel/releases"><img src="https://img.shields.io/github/v/release/LinuxSuRen/pi-panel" alt="Release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/LinuxSuRen/pi-panel" alt="License" /></a>
  <a href="https://github.com/LinuxSuRen/pi-panel"><img src="https://img.shields.io/github/stars/LinuxSuRen/pi-panel?style=flat" alt="Stars" /></a>
</p>

---

pi-panel 是一个**单二进制**的树莓派设备管理面板。Go 后端直接操作 Linux GPIO 字符设备，并读取系统、总线与传感器状态；Vue 3 前端内嵌在同一个可执行文件里。启动后打开浏览器，就能把 GPIO 17 这样的编号变成「摄像头开关」，用一个开关控制高低电平，并在首页同时看到温度、CPU、内存、磁盘用量和已开启的设备。

当前阶段聚焦：**首页总览、GPIO 输出控制、DS18B20 读数传感器、系统资源监控、硬件识别、总线状态、音频输入输出检测、别名、电平语义与自动化**。已在真实的 **Raspberry Pi 2 Model B Rev 1.1**（Raspbian 13 / Linux 6.18 armv7）上完成高低电平、别名持久化、重启恢复的实测。

![面板概览](docs/screenshots/dashboard.png)

![树莓派引脚布局](docs/screenshots/board.png)

<p align="center">
  <img src="docs/screenshots/mobile.png" width="320" alt="移动端设备管理面板" />
</p>

## 当前能力

| 能力 | 说明 |
|---|---|
| 首页总览 | 登录后默认进入 dashboard，集中展示 SoC 温度、CPU/内存/磁盘用量、传感器读数与已命名/已操作的电子开关（含关闭状态）；通过 SSE 每 2 秒推送实时数据，可直接从首页切换设备 |
| 读数传感器 | 管理 DS18B20（1-Wire）传感器：名称、型号、GPIO 引脚与可选设备地址；添加/编辑时自动写入 1-Wire 启动配置并备份，读取 sysfs `t=` 值并校验 CRC，支持启用、停用、修改与删除 |
| 蓝牙设备 | 发现并配对蓝牙设备，识别部分设备类型；支持部分美的 BLE 风扇及空调电源控制；读取设备可用信息 |
| 资源监控 | 读取 `/proc/stat`、`/proc/meminfo` 与根文件系统 `statfs`，展示 CPU、内存、磁盘百分比及容量；短缓存避免频繁采样 |
| 硬件识别 | 从设备树与 `/proc/cpuinfo` 解析型号、修订版本、处理器、内存和制造商，自动适配 26-pin / 40-pin 排针 |
| 设备温度 | 读取 Linux thermal sysfs 的 SoC 温度，在顶栏、状态栏和引脚布局页展示；无传感器时自动隐藏 |
| 高温保护 | 系统设置中启用 SoC 高温自动关机：默认 85°C 触发、75°C 解除、10 秒检测、连续 3 次确认；阈值均可修改 |
| 总线状态 | 只读识别 I2C / SPI / UART 的设备节点、启动配置与提示信息，在「GPIO 布局」页展示；不修改系统配置 |
| 音频检测 | 只读检测 ALSA 声卡、播放与采集 PCM 设备，在「GPIO 布局」页展示音频输出/输入是否可用、声卡列表、HDMI 连接状态与提示；不修改系统配置 |
| GPIO 输出 | 支持 40-pin 排针上的 BCM GPIO 2–27，共 26 个引脚；老款 26-pin 板自动按实际引脚表展示；设置高电平或低电平 |
| 引脚别名 | 每个引脚可设置最多 32 个字符的别名，例如「摄像头开关」「机箱风扇」；别名唯一 |
| 电平语义 | 每个引脚可选「高电平开启」或「低电平开启（反相）」，适配低电平触发的继电器；开关与计数按设备开/关显示 |
| 分组视图 | 「已命名」与「全部引脚」两个标签页；默认展示「已命名」，选择会保存在浏览器本地 |
| 临时开启 | 卡片上可选 5/10/30/60 分钟，默认 10 分钟；到点自动关闭，提前手动切换会取消定时器 |
| 定时任务 | 独立页面管理一次性、每天、每周任务；可打开或关闭设备，支持暂停与删除 |
| 状态持久化 | 电平、别名、电平语义、传感器、定时任务与系统设置落盘到 JSON；服务启动时恢复电平并执行已到期的一次性任务 |
| 引脚布局 | 独立「GPIO 布局」页面按物理位置展示排针，标注 GPIO、5V、3V3、GND 与 HAT 保留脚的功能；点击 GPIO 可定位到控制面板卡片 |
| 单管理员 | 首次启动生成随机强密码，无默认密码；强制修改初始密码 |
| 单点登录 | 可选接入 [home-gate](https://github.com/LinuxSuRen/home-gate)：授权码 + PKCE、JWKS/EdDSA 校验、单点登出；本地密码登录保留为兜底 |
| MCP | 内置 Streamable HTTP MCP 服务（`/mcp`）：查询与切换电子开关、临时开启、读取 DS18B20、发现 1-Wire 设备、查看系统状态；Bearer Token 鉴权 |
| 移动端 | 320px 宽度起可用，手机浏览器可直接操作 |
| 开发模式 | `--backend mock` 在 macOS / Windows / 无 GPIO 环境运行完整 UI；GPIO 用模拟后端时仍会连真实 `bluetooth-mesh`，需要完全隔离 D-Bus 时加 `--mesh-backend mock` |

**电平语义**：默认为「高电平开启」，开关「开」= 输出 3.3V 高电平，「关」= 输出 0V 低电平（推挽输出），不是高阻态。引脚设置中可改为「低电平开启（反相）」，此时「开」= 0V、「关」= 3.3V；API 始终读写物理电平。

**临时开启与定时任务**：两者都按设备语义工作，反相引脚的「打开设备」会自动写入物理低电平。临时开启会在指定时长后自动执行「关闭设备」；定时任务在服务后台每秒检查，按面板所在时区执行。一次性任务执行后自动禁用，每天/每周任务会保留并计算下次执行时间。

**硬件识别与引脚布局**：顶栏「GPIO 布局」展示解析出的板卡信息和物理排针图。奇数码在左、偶数码在右，从左到右、从上到下与板子正面一致；GPIO 用绿色标记，电源、接地和 HAT 保留脚分别用不同颜色标记，并附带 I2C / UART / SPI / PWM 等复用功能。早期 Model B Rev 1.0 的第 26 脚会自动显示为 GPIO21，而不是后期板卡上的 GPIO7。

**设备温度**：从 `/sys/class/thermal/thermal_zone*/temp` 读取 SoC 温度（毫摄氏度转换为摄氏度），优先 `thermal_zone0`。顶栏、状态栏和引脚布局页都会显示；没有可用传感器时隐藏，不影响面板其他功能。

**总线状态**：「GPIO 布局」页展示 I2C / SPI / UART 的启用状态。只有存在 `/dev/i2c-*`、`/dev/spidev*`、`/dev/ttyAMA*`、`/dev/ttyS*` 等设备节点时才标记为「已启用」；配置已打开但设备节点缺失时标记为「待重启」。同时展示启动配置中的相关行，以及串口控制台占用、SPI overlay 限制等提示。该检测完全只读，不修改 `/boot` 配置。

**音频输入输出**：「GPIO 布局」页同时展示音频输出与输入是否可用。检测读取 `/proc/asound/cards` 与 `/proc/asound/pcm`，在 procfs 不可用时回退到 `/dev/snd/pcmC*D*p`（播放）和 `pcmC*D*c`（采集）设备节点；还会读取 `/sys/class/drm/card*-HDMI*/status`，在 HDMI 显示器已连接时给出提示。树莓派没有内置麦克风，音频输入通常意味着外接了 USB 麦克风或 I2S 麦克风；3.5mm 耳机是否插入取决于系统是否提供插孔检测，面板只能确认声卡与播放设备存在。若启动配置中使用了 `dtparam=audio=off`，也会显示在提示里。该检测完全只读，不修改任何系统配置。

**SoC 高温保护**：「系统设置」页可配置自动关机策略。默认启用；温度连续 3 次达到 85°C 时执行关机，降到 75°C 后解除触发状态。为避免瞬时尖峰和命令失败导致反复关机，还提供检测间隔（默认 10 秒）与失败重试间隔（默认 10 分钟）。`--backend mock` 下不会启动保护，也不会执行关机命令。

**首页总览与资源监控**：登录后默认进入 dashboard，把设备温度、CPU、内存、磁盘、传感器读数和电子开关放在同一页。页面通过 `EventSource` 订阅 `/api/dashboard/stream`，服务端连接后立即推送一次快照，此后每 2 秒推送一次；断线会自动重连，浏览器不支持 EventSource 时回退到定时请求 `/api/dashboard`。CPU 用量由两次 `/proc/stat` 快照计算（包含 iowait）；内存优先使用 `MemAvailable`，否则回退到 `MemFree + Buffers + Cached`；磁盘使用根文件系统的 `statfs`。采样结果缓存 2 秒，避免刷新页面时反复读取。数据不可用时显示「不可用」，不会让整页加载失败。

**读数传感器**：「传感器」页可添加、编辑、删除 DS18B20，并配置 GPIO 引脚与可选的 `28-xxxxxxxxxxxx` 设备地址。添加或编辑传感器时，面板会自动把 `dtoverlay=w1-gpio,gpiopin=<你的引脚>` 写入 `/boot/firmware/config.txt`（不存在时回退到 `/boot/config.txt`），写入前按时间戳备份原文件，并替换已有的 `w1-gpio` 行；**需要重启树莓派后才会生效**，页面会持续显示重启提示。服务启动时也会按已保存的传感器同步一次配置，因此早期添加的传感器在升级后同样会被配置。写入需要面板服务有 root 权限（或对该配置文件的写权限）；没有权限时传感器仍会保存，页面提示手动配置的方法。面板只从 `/sys/bus/w1/devices/28-*/w1_slave` 读取温度，校验 CRC 后把 `t=` 的毫摄氏度转换为一位小数；数据脚与 3.3V 之间仍需接一个 4.7kΩ 上拉电阻。留空地址时读取第一个发现的设备；接了多个传感器时建议填写地址。在 mock 后端下不会修改启动配置，也没有 sysfs 设备，页面会显示读数错误，但不影响其他功能。

**蓝牙设备**：在「蓝牙设备」页扫描并选择自己的设备，配对时在面板确认配对码或输入 PIN。页面会展示运行面板的蓝牙适配器协议版本（Linux 默认读取 `hci0`；系统未提供时会明确显示），设备条目也会显示系统可提供的设备固件版本（例如 macOS `system_profiler` 的 `device_firmwareVersion`）；固件版本不等于蓝牙协议版本。点击设备名称可查看设备标识、固件、信号和可获取的状态详情。点击「查看蓝牙拓扑」会自动扫描并在扫描结果区域展示所有扫描到的设备（包括已添加设备）；每轮扫描完成后等待 3 秒再扫描（实际间隔受操作系统扫描耗时影响），信号强度按约 10 dBm 分组到同心圆，信号越强越靠近圆心，未知信号显示在最外环。拓扑默认隐藏未命名设备，可通过「显示未命名设备」开关查看。设备信息档案维护在 [internal/bluetooth/device_database.yaml](./internal/bluetooth/device_database.yaml)，按广播名称匹配并显示说明、可信度和资料来源；名称匹配不能验证设备真伪，推测项也可能不准确。点击设备点位可查看详情，关闭拓扑会停止自动扫描。普通扫描过滤已添加的设备；扫描结果可选择隐藏不支持的设备，默认显示。经典蓝牙设备需处于可发现模式。设备类型依据蓝牙设备类别、BLE 服务或美的广播识别，信息不足时显示「未知类型」。删除面板设备不会解除系统配对。

美的风扇和空调采用 BLE 专用协议，添加时通过加密握手验证，并非系统蓝牙配对。当前支持部分美的 BLE 风扇的电源控制（设备类型 `FA`、协议类型 2 或 5），已在 macOS 和美的 AAF10MRB（类型 2）上实测；显示的疑似速度字段尚未确认对应档位或转速。部分美的空调（设备类型 `AC`）可读取和控制电源，已在一台空调上实测；其他型号未必兼容。空调控制会先读取状态并保留可识别的模式、温度、风速和扫风等设置；遇到不能安全还原的定时或高级设置时拒绝操作。部分高级设置无法读取，发送完整控制帧仍可能影响这些设置。扫描需要设备接电且处于蓝牙范围内，可能需要关闭手机上的美居 App 以释放连接。

服务启动后会在后台逐个读取一次已保存蓝牙设备的状态，不会阻塞面板启动；读取失败时状态为未知，可手动重试。首页「电子开关」同时显示 GPIO 和支持开关的蓝牙设备，蓝牙显示最后一次读取或操作的状态及时间；快照不会反复连接蓝牙设备。临时开启和定时任务目前仅支持 GPIO。

小米蓝牙 Mesh 设备通过本机 `bluetooth-mesh` 服务（BlueZ）控制。开关状态以设备回报为准：面板给本地 Gen OnOff Client 模型绑定 AppKey 后，设备对 `Generic OnOff Set/Get` 的 `OnOff Status` 会回写到面板存储；「小米蓝牙」页的「读取设备状态」会向每台设备发一次 `Generic OnOff Get`，只更新确实回报的设备，其余保留原值并标注「状态未确认」。设备不回报时（离线、超出 Mesh 范围），控制仍会下发并按请求值记录，同时明确提示未确认。面板在「小米蓝牙」页提供「Mesh 环境检查」：会检查本机是否为 Linux、是否有蓝牙适配器、`bluetooth-meshd` 与 `bluetooth-mesh.service` 是否安装、服务是否运行，并给出「本机能否使用 Mesh」的结论。缺少时按提示安装启用即可（Debian/Ubuntu 为 `sudo apt-get install -y bluez-meshd`，然后 `sudo systemctl enable --now bluetooth-mesh`）。面板以非 root 运行时只展示需要手动执行的命令，不会自行提权；以 root 运行时可在二次确认后自动安装，否则启动/安装失败的原因只会写进服务端日志。控制请求返回「蓝牙 Mesh 服务不可用」时，页面会自动打开该检查对话框。另外 `bluetooth-meshd` 依赖内核 AF_ALG AEAD（`algif_aead`，AES-CCM）：若系统为缓解 CVE 禁用了该模块，服务会一直停在 `activating` 且日志只有 `Mesh Crypto functions unavailable`，检查对话框会直接指出是哪个 modprobe 配置在拦截，并提示确认内核已修复对应漏洞后再放行。

Linux 使用 BlueZ 系统服务及默认 `hci0` 适配器，运行用户需要访问系统 D-Bus 和蓝牙的权限；树莓派 Linux 构建已交叉编译，尚未实机验证。macOS 使用 CoreBluetooth，须在系统设置中允许面板进程访问蓝牙；macOS 源码构建须启用 CGO（`make build` 默认启用），`CGO_ENABLED=0` 时蓝牙不可用。服务端没有适配器、权限不足或蓝牙关闭时，页面会提示，其他功能仍可使用。容器部署需要额外访问宿主机 BlueZ 和系统 D-Bus，默认镜像配置未提供此访问。

设备名称来自系统设备记录；耳机电量依赖系统和设备提供，未连接或无法获取时显示不可用。macOS 使用系统 `system_profiler`，Linux 读取 BlueZ 的设备和 `Battery1` 属性。macOS 的 CoreBluetooth 没有通用的主动 BLE 配对接口，普通 BLE 设备可以发现但暂不能在面板中主动配对；美的专用协议设备除外。Linux 通过 BlueZ 配对，是否支持配对取决于设备。

美的设备协议的密钥可由广播信息推导，附近其他人可能控制兼容设备，请注意使用环境。E104-BT12NSP 的出厂固件是 Mesh 节点，其串口接口不提供本功能需要的通用 BLE GATT 连接，不能作为普通蓝牙适配器使用。

**MCP**：面板内置 MCP 服务，与网页共用同一份 GPIO、传感器和定时任务状态，因此 MCP 里的开关操作会立即反映到首页，反之亦然。MCP 使用独立 Bearer Token 鉴权，不依赖浏览器会话；具体接入方式见下文「通过 MCP 控制设备」。

![系统设置页面](docs/screenshots/settings.png)

![定时任务页面](docs/screenshots/tasks.png)

## 硬件与系统要求

- **已验证**：Raspberry Pi 2 Model B Rev 1.1（BCM2836，armv7），Raspbian GNU/Linux 13，kernel 6.18，`/dev/gpiochip0`
- 其他 40-pin 树莓派型号会根据修订版本自动识别；26-pin 老款板卡按实际引脚表展示，但未逐一实测
- Linux 内核需要 GPIO 字符设备（`/dev/gpiochip0`）；Raspberry Pi OS 默认具备
- 运行用户需要在 `gpio` 组中；Raspberry Pi OS 的 `pi` 用户默认已加入。仅 GPIO 控制无需 root；若希望添加 DS18B20 时自动写入 1-Wire 启动配置，服务需要能写 `/boot/firmware/config.txt`（例如以 root 运行）
- 发布包按 CPU 代际区分：`linux/armv6` 适用于 Raspberry Pi 1B、Zero 等 ARMv6 板卡，`linux/armv7` 适用于 Pi 2B 及之后的 32 位系统，64 位系统请使用 `arm64` 包

### 高温保护的关机权限

保护功能默认启用。以 root 运行时直接调用 `/sbin/shutdown -h now`；以普通用户（例如 systemd user 服务中的 `pi`）运行时，需要允许该用户免密执行这一条命令：

```bash
sudo tee /etc/sudoers.d/pi-panel >/dev/null <<'EOF'
pi ALL=(root) NOPASSWD: /sbin/shutdown -h now *
EOF
sudo chmod 0440 /etc/sudoers.d/pi-panel
sudo visudo -cf /etc/sudoers.d/pi-panel
```

如果不需要自动关机，可在「系统设置」页关闭保护；关闭后只显示温度，不会执行关机命令。

### 自动配置 DS18B20 的权限

添加或编辑 DS18B20 时，面板会写入 `/boot/firmware/config.txt`。普通用户没有该文件的写权限，因此建议把服务改为 root 运行（同时也能直接使用 `/sbin/shutdown`，不再需要上面的 sudoers 规则）。以现有的 user 服务为例，迁移到系统服务：

```bash
# 保存 SSO 配置，避免迁移后丢失单点登录
sudo install -d -m 0700 /etc/pi-panel
sed -e '/^\[Service\]/d' -e 's/^Environment=//' \
  /home/pi/.config/systemd/user/pi-panel.service.d/sso.conf \
  | sudo tee /etc/pi-panel/sso.env >/dev/null
sudo chmod 0600 /etc/pi-panel/sso.env
sudo chown root:root /etc/pi-panel/sso.env

sudo tee /etc/systemd/system/pi-panel.service >/dev/null <<'EOF'
[Unit]
Description=Raspberry Pi device management panel
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
WorkingDirectory=/home/pi
EnvironmentFile=-/etc/pi-panel/sso.env
ExecStart=/home/pi/pi-panel/pi-panel serve --listen 0.0.0.0:18090 --data-dir /home/pi/.local/share/pi-panel
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF

XDG_RUNTIME_DIR=/run/user/1000 systemctl --user disable --now pi-panel.service || true
sudo systemctl daemon-reload
sudo systemctl enable --now pi-panel.service
sudo systemctl status pi-panel.service --no-pager
```

迁移后仍需**重启一次树莓派**才能让 1-Wire overlay 生效；以后在页面里添加或修改 DS18B20 会自动写入配置并再次提示重启。若不想让面板以 root 运行，可保持普通用户服务，按页面提示手动添加 `dtoverlay=w1-gpio,gpiopin=<引脚>`。

## 安装

### 方式一：发布二进制（推荐）

从 [Releases](https://github.com/LinuxSuRen/pi-panel/releases) 下载与系统匹配的包。Pi 2B 使用 `linux-armv7`，Pi 1B / Zero 等 ARMv6 板卡使用 `linux-armv6`（下例把 `linux-armv7` 换成 `linux-armv6` 即可）：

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

## 接入 home-gate 单点登录

统一身份认证默认关闭；配置后登录页才会出现「使用门户单点登录」，本地密码登录仍可用作应急通道。面板本身仍是单管理员：门户账号登录后获得与本地管理员相同的权限，且不会被强制修改面板的本地初始密码。

前置条件：home-gate 已运行，并设置了稳定的 `-issuer`（例如 `http://raspberrypi.local`）；其管理员密码已修改，且希望登录的用户有相应分组。

**推荐方式：在「系统设置」页配置**。登录面板后进入「系统设置 → 统一身份认证」，先到 home-gate 注册一个客户端（回调地址必须与面板对外地址完全一致）：

```bash
# 先通过 home-gate 管理界面或 API 申请 initial access token
curl -X POST http://raspberrypi.local/oauth2/register \
  -H "Authorization: Bearer <initial-token>" \
  -H 'Content-Type: application/json' \
  -d '{
    "client_name": "pi-panel",
    "redirect_uris": ["http://raspberrypi.local:18090/oauth/callback"],
    "scope": "openid profile email",
    "token_endpoint_auth_method": "client_secret_basic"
  }'
```

把响应中的 `client_id` 与 `client_secret`（secret 只返回一次）填到设置页，打开开关并保存。保存后立即生效：登录页出现门户登录按钮，`GET /api/sso` 返回 `{"data":{"enabled":true,...}}`。客户端密钥只保存在面板数据目录（权限 `0600`），不会回显到浏览器；留空保持不变。

- **Issuer**：与 home-gate 的 `-issuer` 完全一致，例如 `http://raspberrypi.local`。
- **回调地址**：与门户中注册的回调地址逐字一致，例如 `http://raspberrypi.local:18090/oauth/callback`。
- **允许分组（可选）**：逗号分隔，例如 `admin,ops`，限制允许登录的门户分组。
- **拨号地址（可选）**：如果浏览器能解析 `raspberrypi.local` 而 Pi 本机不能（常见 mDNS 场景），保留 Issuer 为浏览器地址，并填写本机可访问的 `192.168.1.2:80`；面板后端的发现/令牌请求会拨号到该地址，但发给浏览器的授权地址仍是 Issuer 主机名。

**兼容方式：启动参数（迁移到设置）**。仍支持 `--sso-*` 启动参数和同名 `PI_PANEL_SSO_*` 环境变量，但只作为首次引导：面板启动时会把它们写入数据目录的「统一身份认证」设置并开启，此后以「系统设置」页保存的值为准。可选参数 `--sso-allowed-group admin,ops`（逗号分隔）限制允许登录的分组。

已登录门户的用户打开面板时会**自动登录**：面板先用 `prompt=none` 静默探测门户会话，有会话就直接回调建立本地会话，没有会话则停留在面板登录页（仍可点按钮进入门户登录或直接使用本地密码）。失败或跳过探测后 5 分钟内不会反复自动跳转。

原理：面板在本地生成并校验 `state`/`nonce`/PKCE，令牌交换在服务端完成；ID token 按 JWKS 的 Ed25519 公钥验签，并校验 `iss`、`aud`、`exp`、`nonce`。面板只创建自己的 7 天会话，不保存门户 access token。退出时先清除面板会话，再跳到 home-gate 的 `end_session_endpoint` 完成单点登出。

> issuer 必须与 home-gate 的 `-issuer` 完全一致，回调地址必须与注册值逐字一致；home-gate 没有 CORS，所有令牌请求都由面板后端发起，不需要浏览器跨域。

## 通过 MCP 控制设备

面板内置 [Model Context Protocol](https://modelcontextprotocol.io/) 服务，使用 Streamable HTTP 传输，默认随 `serve` 启动，地址为 `http://<树莓派 IP>:8090/mcp`。MCP 客户端可以查询电子开关和传感器，也可以直接打开/关闭设备、临时开启和查看系统状态。

服务端使用独立的 Bearer Token 鉴权，与网页登录密码互不影响。未通过 `--mcp-token` 或 `PI_PANEL_MCP_TOKEN` 指定时，首次启动会在数据目录生成 `mcp-token` 文件（权限 `0600`）：

```bash
sudo cat /var/lib/pi-panel/mcp-token
```

在「系统设置」的 MCP 服务区域点击「复制 MCP 配置 JSON」，即可复制包含当前面板访问地址和令牌的配置；如浏览器阻止自动复制，页面会提供可手动复制的文本。配置包含令牌，请勿泄露。地址使用浏览器当前访问的地址；若 MCP 客户端无法通过该地址访问面板（例如使用了 `localhost`），请将其修改为客户端可访问的地址。

也可手动把地址和令牌配置到支持 Streamable HTTP 的 MCP 客户端。通用 JSON 配置示例（不同客户端的字段名可能略有差异，请以客户端文档为准）：

```json
{
  "mcpServers": {
    "pi-panel": {
      "type": "http",
      "url": "http://raspberrypi.local:8090/mcp",
      "headers": {
        "Authorization": "Bearer <mcp-token>"
      }
    }
  }
}
```

面板通过 [MCP Skills 扩展](https://modelcontextprotocol.io/extensions/skills/overview)发布
`skill://pi-panel/SKILL.md`，提供设备发现、工具选择和安全操作指南。支持该扩展的客户端
可以发现并按需加载；加载和授权方式取决于客户端。其他客户端可以手动复制
[pi-panel 技能目录](./internal/mcpserver/skills/pi-panel/)到其技能目录。技能文件与程序一起
嵌入发行版本，访问 MCP 资源仍需相同的 Bearer Token。

可用的工具：

| 工具 | 说明 |
|---|---|
| `list_switches` | 在 `switches` 中列出 GPIO 开关；在 `bluetooth_switches` 中列出蓝牙开关及上次读取的状态、时间，`on: null` 表示未知 |
| `get_switch` | 按别名或 BCM GPIO 编号查询一个开关 |
| `set_switch` | 按别名或 BCM GPIO 编号打开/关闭设备；自动处理低电平反相语义，并取消旧的临时开启定时器 |
| `get_bluetooth_switch` | 按设备 ID 实时读取蓝牙开关状态 |
| `set_bluetooth_switch` | 按设备 ID 打开/关闭蓝牙开关 |
| `set_switch_temporary` | 临时打开 GPIO 设备，默认 10 分钟，范围 1–1440 分钟，到点自动关闭 |
| `list_sensors` | 列出已配置的 DS18B20 及其读数，并列出 sysfs 中发现但未配置的设备 |
| `read_sensor` | 按 ID、名称或 1-Wire 地址读取温度；只有一个传感器时可省略参数 |
| `discover_sensors` | 发现当前 sysfs 中可读取的 DS18B20 地址和温度 |
| `get_system_status` | 主机名、型号、SoC 温度、CPU/内存/磁盘占用与 I2C/SPI/UART 总线状态 |
| `get_system_time` | 当前系统时间（RFC3339）、时区缩写和 UTC 偏移秒数 |
| `reboot_system` | 请求重启运行面板的树莓派；在返回的确认页面输入密码后执行 |
| `shutdown_system` | 请求关闭运行面板的树莓派；在返回的确认页面输入密码后执行 |

重启与关机工具只创建有效期为 5 分钟的一次性请求，不会直接执行。客户端将返回的 `confirmation_path` 拼接到面板地址，在浏览器打开，先登录面板，再确认操作并输入树莓派 `pi` 用户的 sudo 密码。密码不会放入 MCP 工具参数或结果。验证失败后请求失效，须重新调用工具。此功能要求面板以 root 运行、系统提供 `runuser` 和 `sudo`，且 `pi` 用户的 `sudo -v` 必须要求密码；mock 后端禁用电源操作。HTTP 会在局域网中明文传输密码，建议使用 HTTPS 或 SSH 隧道。

`set_switch` 返回的 `on` 已按「低电平开启」语义换算，`level` 始终是物理电平。MCP 与网页、定时任务共享同一把 GPIO 控制器，操作后状态会同步显示在首页。
查询工具声明 MCP `readOnlyHint`；开关操作不声明只读，由客户端决定是否要求确认。

可在「系统设置」中打开或关闭 MCP，设置立即生效并在重启后保留；关闭后新的 MCP 请求将被拒绝，已在执行的请求可能继续完成。也可加 `--mcp=false` 在启动时强制禁用，此时不能在页面开启，需修改启动参数并重启。令牌拥有与网页管理员相同的设备控制权限，请勿泄露。若面板需要跨公网访问，请务必放在 HTTPS 反向代理之后，或仅通过内网/VPN 暴露。

## 使用

- 用「已命名」/「全部引脚」标签页切换视图；默认展示「已命名」，刷新后会记住上次的选择。
- 点引脚卡片右上角的铅笔图标设置别名和电平语义，例如把 GPIO 17 命名为「摄像头开关」并设为「低电平开启（反相）」。
- 点卡片右下角的开关控制设备开/关；卡片同时显示物理电平（「高电平」/「低电平」）与「低电平为开」提示。
- 卡片底部选择时长后点「开启」可临时打开设备，到点自动关闭；卡片会显示自动关闭时间。期间手动切换开关会取消这次定时器，避免覆盖之后的人工操作。
- 顶栏「定时任务」进入独立页面：选择引脚、动作（打开/关闭设备）和重复方式（一次性/每天/每周），创建后可暂停、启用或删除。一次性任务使用浏览器本地时间填写，每天/每周任务使用面板所在时区的时间。
- 服务重启时会自动恢复上次的物理电平，并执行在停机期间到期的一次性任务（包括临时开启的自动关闭）。若某引脚在启动时被其他程序占用，卡片会显示「未接管」，服务日志记录具体原因。
- 状态栏按设备语义显示已开启数量、设备型号与 GPIO 后端。
- 首页 dashboard 展示 SoC 温度、CPU/内存/磁盘用量、已启用的传感器读数和已命名/已操作的电子开关；关闭状态的开关同样显示，可直接打开。数据通过 SSE 每 2 秒自动更新，页面显示「实时连接」和最后更新时间，无需手动刷新。
- 顶栏「传感器」进入管理页：添加 DS18B20 时选择型号、GPIO 引脚，并可填写系统发现的设备地址；可随时停用、编辑或删除。留空地址表示读取第一个发现的 DS18B20。

**接线前请确认**：

- 树莓派 GPIO 为 3.3V 电平，直接驱动继电器、电机或 5V 设备可能损坏主板；请使用合适的光耦/继电器模块与独立供电。
- 常见的低电平触发继电器模块，「开」往往对应低电平；请在引脚设置中选择「低电平开启（反相）」，让面板的开关与设备状态一致。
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
| `--data-dir` | `./data` | 数据目录，保存管理员、GPIO 状态、传感器、定时任务与系统设置 |
| `--backend` | `auto` | `auto`/`native` 使用 `/dev/gpiochip0`；`mock` 使用内存模拟 |
| `--mesh-backend` | `auto` | `auto`/`real` 使用本机 `bluetooth-mesh` 服务；`mock` 不访问 D-Bus（与 GPIO 后端无关） |
| `--mesh-state` | `<data-dir>/mesh-state.json` | 面板节点的 UUID 与 token；删除后下次控制会重新导入一个新节点 |
| `--chip` | `gpiochip0` | GPIO 字符设备名称 |
| `--debug` | `false` | 输出调试日志 |
| `--mcp` | `true` | 启用 MCP 服务（Streamable HTTP，位于 `/mcp`）；`--mcp=false` 关闭 |
| `--mcp-token` | 空 | MCP 访问令牌，建议用 `PI_PANEL_MCP_TOKEN` 提供；留空时自动生成并保存到数据目录 |
| `--sso-issuer` | 空 | home-gate 的 issuer；与下方参数一起作为首次引导，写入「统一身份认证」设置并开启 |
| `--sso-client-id` | 空 | OIDC 客户端 ID |
| `--sso-client-secret` | 空 | OIDC 客户端密钥，建议用 `PI_PANEL_SSO_CLIENT_SECRET` 提供 |
| `--sso-redirect-url` | 空 | 与 home-gate 注册的回调地址完全一致 |
| `--sso-allowed-group` | 空 | 允许的门户分组，逗号分隔；留空表示不限制 |
| `--sso-dial` | 空 | 将后端 SSO 请求强制拨号到 `host:port`，浏览器看到的 issuer 不变 |

SSO 参数也支持对应的 `PI_PANEL_SSO_ISSUER`、`PI_PANEL_SSO_CLIENT_ID`、`PI_PANEL_SSO_CLIENT_SECRET`、`PI_PANEL_SSO_REDIRECT_URL`、`PI_PANEL_SSO_ALLOWED_GROUP`、`PI_PANEL_SSO_DIAL` 环境变量。这些参数只用于首次引导：面板会把它们迁移到数据目录的「统一身份认证」设置，之后以「系统设置」页保存的值为准。

版本号由构建时注入，`pi-panel version` 与 Release tag、容器镜像 tag 同源。

## HTTP API

所有业务接口返回 `{"data": ...}`，错误返回稳定的 `{"error": {"code": "..."}}`。除登录和健康检查外，接口都需要会话 Cookie。

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/api/health` | 健康检查，无需登录 |
| `GET` | `/api/sso` | 是否启用 SSO、是否允许静默自动登录，以及登录/登出入口 |
| `GET` | `/oauth/login` | 跳转到 home-gate 授权（浏览器导航） |
| `GET` | `/oauth/callback` | home-gate 回调，校验后创建本地会话 |
| `GET` | `/oauth/logout` | 清除本地会话并跳转门户完成单点登出 |
| `POST` | `/api/login` | 本地密码登录，参数 `username`、`password` |
| `POST` | `/api/logout` | 退出登录 |
| `GET` | `/api/me` | 当前用户与是否必须改密 |
| `PUT` | `/api/password` | 修改密码，参数 `current_password`、`new_password` |
| `GET` | `/api/settings` | 系统设置与保护状态：`thermal` 为高温配置，`status` 为运行时检测结果，`mcp` 包含 `enabled` 和 `available`，`switches` 为二次确认开关，`sso` 为统一身份认证配置（不含客户端密钥，仅回传 `client_secret_set`） |
| `PUT` | `/api/settings/thermal` | 修改高温保护，参数 `enabled`、`shutdown_celsius`、`resume_celsius`、`sample_seconds`、`sustained_readings`、`cooldown_minutes`，可只提交部分字段 |
| `PUT` | `/api/settings/mcp` | 修改 MCP 开关，参数 `enabled`；启动参数强制禁用时返回 409 |
| `PUT` | `/api/settings/sso` | 修改统一身份认证，参数 `enabled`、`issuer`、`client_id`、`client_secret`（留空保持不变）、`redirect_url`、`allowed_groups`、`dial_address`；保存后立即生效 |
| `GET` | `/api/settings/mcp/token` | 已登录管理员获取 MCP 令牌，用于生成客户端配置；启动参数强制禁用时返回 409，响应不缓存 |
| `GET` | `/api/system` | 主机名、后端、版本、`board`（型号、修订版本、处理器、内存、制造商、排针数量与完整 `pinout`）、`temperature`（`celsius`、`source`）和 `buses`（I2C / SPI / UART 状态） |
| `GET` | `/api/dashboard` | 首页完整快照：`system`、`metrics`、`gpios`、`sensors` 与采样时间 `at` |
| `GET` | `/api/dashboard/stream` | SSE 实时流（需要会话 Cookie）：`event: snapshot`，立即推送一次，此后每 2 秒一次 |
| `GET` | `/api/metrics` | `cpu_percent`，以及 `memory`、`disk` 的 `total_bytes`、`used_bytes`、`percent`，用于首页资源监控 |
| `GET` | `/api/sensors` | 支持的型号、系统已发现的 DS18B20 设备、已配置传感器的当前读数或错误，以及 `one_wire` 启动配置状态（`configured`、`pin`、`active`、`reboot_required`） |
| `POST` | `/api/sensors` | 添加传感器，参数 `name`、`type`、`pin`、可选 `address` 与 `enabled`；响应中的 `one_wire` 说明是否写入配置及是否需要重启 |
| `PUT` | `/api/sensors/{id}` | 部分修改传感器，可提交 `name`、`type`、`pin`、`address`、`enabled`；修改引脚时会同步 1-Wire 启动配置 |
| `DELETE` | `/api/sensors/{id}` | 删除传感器 |
| `GET` | `/api/gpios` | 全部引脚、别名、当前电平与 `inverted` 语义 |
| `PUT` | `/api/gpios/{pin}` | 设置引脚配置，参数 `alias`（空字符串表示清除）和/或 `inverted`（布尔值） |
| `PUT` | `/api/gpios/{pin}/level` | 设置物理电平，参数 `level` 为 `0` 或 `1`；同时取消该引脚的临时开启定时器 |
| `POST` | `/api/gpios/{pin}/temporary` | 临时打开设备，参数 `minutes`（1–1440，默认 10）；到点自动关闭 |
| `GET` | `/api/tasks` | 定时任务列表，含 `next_run` 与引脚别名；临时自动关闭不在此列 |
| `POST` | `/api/tasks` | 创建任务，参数 `pin`、`action`（`on`/`off`）、`repeat`（`once`/`daily`/`weekly`）、`at` 或 `time`、`weekdays` |
| `PUT` | `/api/tasks/{id}` | 暂停或启用任务，参数 `enabled` 为布尔值 |
| `DELETE` | `/api/tasks/{id}` | 删除任务 |
| `POST`/`GET`/`DELETE` | `/mcp` | MCP Streamable HTTP 端点；使用 `Authorization: Bearer <token>`，不使用会话 Cookie |

`pin` 使用 BCM 编号，例如 `/api/gpios/17/level`。`at` 使用 RFC3339，`time` 使用 `HH:MM`，`weekdays` 为 `0`（周日）到 `6`（周六）的数组。所有定时任务都按设备语义执行：反相引脚的 `on` 会写入物理低电平。传感器配置错误码为 `sensor_invalid`、`sensor_conflict` 和 `sensor_missing`。MCP 端点需要独立的 `mcp-token`，不是 `pi_panel_session` Cookie。

## 数据与安全

- `panel.json`：管理员密码哈希（bcrypt）、引脚别名、电平与 `inverted` 语义、传感器配置、定时任务、系统设置与高温保护触发记录；文件权限 `0600`，数据目录 `0700`。
- `initial-admin-password`：仅在首次启动或重置密码时生成；修改密码成功后自动删除。
- `mcp-token`：MCP 的 Bearer Token，首次启用 MCP 时生成；权限 `0600`。可用 `--mcp-token` 或 `PI_PANEL_MCP_TOKEN` 覆盖，覆盖时不会写入文件。
- 初始密码使用 `crypto/rand` 生成，20 个字符，排除易混淆字符；不存在任何默认密码。
- 会话 Cookie 为 `HttpOnly` + `SameSite=Lax`，有效期 7 天；会话保存在内存中，服务重启后需要重新登录。SSO 会话会记录认证来源，因此不会被强制修改本地初始密码。
- 登录失败 5 次后按来源 IP 封禁 2 分钟。SSO 的 `state` 只允许使用一次（5 分钟内），ID token 会校验签名、发行者、受众、过期时间和 nonce；异常回调返回不含敏感信息的错误页。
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
internal/board     修订版本解析、物理排针表与可用 GPIO 映射
internal/gpio      原生 GPIO 字符设备与 mock 后端
internal/system    板卡温度、总线状态、CPU/内存/磁盘用量与主机信息只读检测
internal/sensor    DS18B20 1-Wire 设备发现、校验与读数
internal/store     JSON 状态持久化（GPIO、传感器、任务、设置）
internal/task      定时任务模型、校验与下次执行时间
internal/scheduler 后台任务调度与 GPIO 执行
internal/auth      密码、初始密码文件、会话
internal/sso       home-gate OIDC 依赖方（发现、PKCE、JWKS 验签）
internal/server    HTTP API、认证、静态资源
web/               Vue 3 前端（构建产物内嵌）
e2e/               Playwright 测试与截图脚本
deploy/            systemd unit
```

## 本阶段不做

输入读取与中断、PWM、多用户与权限模型、内置 TLS、摄像头，以及 DS18B20 之外的传感器型号（如 DHT11、I2C 传感器）。这些留给后续阶段。

## License

[MIT](LICENSE)
