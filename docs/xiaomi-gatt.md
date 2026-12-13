# 小米插座 GATT 直连控制（MIoT BLE Spec v2）

本文记录 `internal/xiaomi/gatt_*.go` 实现所依据的协议、帧格式与验证方法。
适用设备：禹泰电工蓝牙插座 `yutai.plug.fsov7m`（云 `model` 含 `.plug.`），
以及同一套米家"安全芯片 + MIoT BLE Spec v2"通道的其他设备（如
`xiaomi.diffuser.xw002`）。

## 为什么需要 GATT 直连

米家把这类插座登记为 BLE Mesh 设备，网关控制走 Mesh 广播。但米家 App 在手机
附近时并不会等网关，而是直接连插座做 **MIoT BLE 点对点 GATT 会话**；云端
`/v2/blemesh/query_dev` 返回的 `gatt_ltmk`（32 字节）就是这条通道的长期密钥。

BlueZ Mesh 的 `Node1.Send` 只保证"消息已发出"，无法确认设备是否响应。GATT
直连可以读到 `SetPropertyResp` 并回读属性，因此服务端策略是：

1. `Model` 含 `.plug.` 且存有 `gatt_ltmk` → 先走 GATT 直连；
2. GATT 失败（未登录、缺特征、超时、密钥错误等）→ 回退 BlueZ Mesh；
3. 其他设备维持原有 Mesh 路径，错误码不变。

## 协议依据（公开来源）

| 内容 | 来源 |
| --- | --- |
| 同型号 `yutai.plug.fsov7m` / `fsov8m` 的完整 GATT 客户端（登录、CTR 分包、spec 帧、属性编号） | <https://github.com/jsdfhasuh/ha-yutai-ble>（`custom_components/yutai_ble/protocol/`，对应米家 App 11.7.707） |
| `xiaomi.diffuser.xw002` 的 MIoT BLE Spec-v2 实测文档（同样的 0x0010/0x0016/0x001A/0x001B/0x001C 通道与 `gatt_ltmk` 登录） | <https://github.com/clairefiorettiythzr6802-eng/xiaomi-diffuser-ble/blob/main/docs/protocol-xw002-zh.md> |
| FE95 服务与特征用途（0x0004/0x0010/0x0016 …） | <https://github.com/pvvx/ATC_MiThermometer/blob/master/InfoMijiaBLE/Mijia%20BLE%20connection%20protocol-Mi%20Service%20v4.md> |
| 小米 BLE Mesh 与"GATT 直连"并存的官方说明 | <https://github.com/MiEcosystem/miio_open/blob/master/ble/04-%E8%93%9D%E7%89%99Mesh%E6%8E%A5%E5%85%A5%E5%BC%80%E5%8F%91.md> |

## GATT 特征（服务 `0000fe95-0000-1000-8000-00805f9b34fb`）

| 特征 | 属性 | 用途 |
| --- | --- | --- |
| `0x0004` | read | 固件版本（可选，仅日志） |
| `0x0010` | write/notify | 控制：`A4` 协商、`50 00 00 00` 登录请求、`51/52` 登录结果 |
| `0x0016` | write/notify | 认证：MNG 协商、CTR 分包、ECDH 公钥、登录证明 |
| `0x001A` | write/notify | 数据上行（App → 设备），通道层 ACK |
| `0x001B` | write/notify | 数据下行（设备 → App），需逐帧 ACK |
| `0x001C` | write/notify | MCU 信息交换（写 `00` / `08 01 00` / `03`） |

不同固件可能缺少部分特征。缺少 `0x0016/0x001A/0x001B/0x001C` 时本实现会返回
明确错误并回退 Mesh。

## 登录流程

1. 向 `0x001C` 依次写 `00`、`08 01 00`、`03`，每步间隔约 250 ms。
2. 向 `0x0010` 写 `A4`，设备发起 MNG 协商（`00 00 04 …` / `00 00 05 …`），
   协商后的 `dmtu = ATT MTU - 5`（MTU 247 → 242，MTU 116 → 111）。
3. 向 `0x0010` 写 `50 00 00 00`。
4. 生成 P-256 临时密钥，通过 CTR 分包把 64 字节公钥（X‖Y，不含 `0x04`）
   发到 `0x0016`：先写 `00 00 00 03 01 00`，等设备回 `00 00 01 01`，再写
   `01 00 ‖ 公钥`。
5. 设备回 `00 00 02 03 ‖ 64B 设备公钥`，随后 `00 00 01 00`（收齐）；
   App 回 `00 00 03 00`。
6. 派生会话密钥：

   ```
   ikm  = ECDH_shared(32B) ‖ gatt_ltmk(32B)
   okm  = HKDF-SHA256(ikm, salt="miot-mesh-login-salt", info="miot-mesh-login-info", 64)
   rxKey = okm[0:16]   txKey = okm[16:32]
   rxIV  = okm[32:36]  txIV  = okm[36:40]
   proof = AES-CCM(txKey, nonce=0x10..0x1B, tag=4, pt=CRC32(设备公钥) LE32)
   ```

7. 用 CTR 分包（`pkg=5`）把 8 字节 `proof` 发到 `0x0016`；设备在 `0x0010`
   回 `51 00 00 00` 表示成功，`52 …` 表示密钥错误。
8. **登录成功后约 50 ms 内**必须在 `0x001A` 上发送一次 F0 版本交换
   （`05 20 01 00 F0` 的加密帧），否则设备只回通道层 ACK，不再响应 spec 请求。

## 通道层帧

```
MNG      00 00 04 <id> <payload>
MNG_ACK  00 00 05 <id> <payload>
CTR      00 00 00 <pkg> <frames LE16>
ACK      00 00 01 <status> [seq LE16 …]     status=1 就绪，0 收齐
SINGLE   00 00 02 <pkg> <payload>
S_ACK    00 00 03 <code>
```

认证分包（`0x0016`）：App 先声明 `00 00 00 <pkg> 01 00`，等 `00 00 01 01`，
再发 `01 00 ‖ payload`。

数据通道（`0x001A` 上行 / `0x001B` 下行）：

```
nonce(12) = IV(4) ‖ 00 00 00 00 ‖ counter(2 LE) ‖ roll(2 LE)
上行帧    = 01 00 ‖ counter(2 LE) ‖ AES-CCM(txKey, plaintext, tag=4)
下行帧    = 00 00 02 00 ‖ counter(2 LE) ‖ AES-CCM(rxKey, plaintext, tag=4)
```

每收到一个下行帧必须向 `0x001B` 回 `00 00 03 00`；`counter` 逐帧递增，
单次短会话 `roll` 恒为 0。

## spec v2 属性帧

```
[u16 (2<<12)|总长][u16 tid LE][u8 opcode][body]
```

| opcode | 名称 | body |
| --- | --- | --- |
| `0x00` | SetProperty | `count(1) + [siid(1)+piid(2)+typelen(2)+value]` |
| `0x01` | SetPropertyResp | `count(1) + [siid(1)+piid(2)+code(2)]` |
| `0x02` | GetProperty | `count(1) + [siid(1)+piid(2)]` |
| `0x03` | GetPropertyResp | `count(1) + [siid(1)+piid(2)+status(2)[+typelen(2)+value]]` |
| `0x04` | PropertyChanged | 设备主动上报（忽略） |
| `0xF0` | ProtocolExchange | 空 |

开关属性：`siid=2, piid=1`，bool，`typelen=0x0001`，value 为 `00/01`。
`SetProperty` 的 body 为 `01 02 01 00 01 00 <value>`。

控制流程与米家 App 一致：读初值（counter 1）→ 需要时写一次（counter 2）→
回读确认（counter 2 或 3）。已处于目标状态时不重复写继电器。

## 测试

离线测试（任意平台，无需蓝牙）：

```sh
go test ./internal/xiaomi/ -run 'TestMIOT|TestCCM|TestHKDF|TestDerive'
go test ./internal/server/ -run 'TestXiaomiPower|TestDecodeGATTLTMK|TestXiaomiDevicesHides'
```

真实设备测试（Linux + BlueZ，默认跳过）：

```sh
PI_PANEL_GATT_IT=1 \
PI_PANEL_GATT_MAC=98:17:1A:5C:88:9E \
PI_PANEL_GATT_LTMK=<64 位十六进制> \
PI_PANEL_GATT_ON=0 \
go test ./internal/xiaomi/ -run TestGATTSetPowerIntegration -v
```

`PI_PANEL_GATT_ON` 必须显式设为 `0` 或 `1`；`PI_PANEL_GATT_FORCE=1` 会写入与
当前状态相同的值（验证 SET 路径但不改变继电器），`PI_PANEL_GATT_DEBUG=1`
打开帧级调试日志。

可选环境变量：`PI_PANEL_GATT_ADAPTER`（默认 `hci0`）、`PI_PANEL_GATT_SIID`
（默认 2）、`PI_PANEL_GATT_PIID`（默认 1）。

## 实机验证结果（2026-12-13）

设备：`yutai.plug.fsov7m`，MAC `98:17:1A:5C:88:9E` / `98:17:1A:66:5D:C4`，
固件 `2.1.2_0012`。此前现场只报告了 `0x0004` 与 `0x0010` 两个特征，重新枚举
后确认完整特征表与上表一致（`0x0016/0x001A/0x001B/0x001C` 均存在）。

- **登录闭环**：用云端 `gatt_ltmk` 完成 ECDH + HKDF + proof，设备返回
  `51 00 00 00`；F0 版本交换返回 `05 20 01 00 F0`。
- **属性读写**：`GET (2,1)` → `SetProperty`（同值）→ `GET` 回读均成功，
  `SetPropertyResp code=0`。
- **真实开关**：通过 GATT 直连把 `98:17:1A:5C:88:9E` 打开（回读 1），
  随后关闭（回读 0），恢复原状态。生产代码（Linux/BlueZ 5.82）对两台插座
  均跑通，包括 BlueZ 缓存过期后的扫描回退；Linux 上连续两次会话也成功。
- **关键参数**：BlueZ 把 ATT MTU 协商到 116，设备要求 `dmtu = MTU - 5 = 111`。
  若按 `MTU - 3 = 113` 回复 MNG0，设备不会发 MNG1，握手停在 MNG 阶段。
  代码已固定该公式，并在 MTU 不足时回退 Mesh。

## 遗留风险

- 只对 `yutai.plug.fsov7m` 做了真机验证；其他型号即使 `Model` 含 `.plug.`
  也可能用不同的 siid/piid 或协议版本。服务端目前对 `.plug.` 统一使用
  `siid=2, piid=1`，型号白名单可后续收紧。
- 每次控制都新建会话，一次约 7-9 秒（含扫描/连接/登录）；没有做米家 App 那种
  "保留已鉴权连接"的复用。短时间连续点击会各建一次连接，设备本身在 Linux 上
  允许连续会话。
- BlueZ 会把未再出现的设备移出缓存；代码会在连接失败时做一次 6 秒扫描回退。
  若 `bluetooth-meshd` 同时占用扫描，回退可能失败，此时报错并回退 Mesh。
- macOS 上未做产品化支持（CoreBluetooth 不暴露真实 MAC，无法按云端 MAC 连接）；
  验证用的临时 probe 只用于确认协议，不在仓库内。
- 设备拒绝登录时返回 `52 00 00 00`，代码映射为 `ErrGATTRejected` 并回退 Mesh；
  日志与 API 响应都不包含 `gatt_ltmk`/`device_key`。
