# RDP6 家宽远程桌面 · v1.3.0 直连诊断版

[下载 Windows x64 诊断版](https://github.com/xiaoxiaoshuo/rdp6/releases/download/v1.3.0-diag.1/RDP6-Windows-x64-diag.zip) · [预发布说明](https://github.com/xiaoxiaoshuo/rdp6/releases/tag/v1.3.0-diag.1) · [SHA-256 校验值](https://github.com/xiaoxiaoshuo/rdp6/releases/download/v1.3.0-diag.1/SHA256SUMS.txt)

如果双方都点击了连接，界面却一直显示「尚未收到对端探测包」，可在一台或两台 Windows 10 / 11 x64 电脑上使用此版本。原有配对和身份验证流程不变。连接成功后可以正常使用远程桌面。Mac 应用沿用原版。

1. 解压后运行 `RDP6.exe`，每台电脑只用一个配对窗口。选择正在使用的网卡和不同角色，私下交换本轮生成的连接码。
2. 通过电话核对 8 位数字，两边都点击连接，被控端还要确认允许。
3. 双方确认后等约 20 秒。如果仍在等待，点击**复制排查结果**。两边都用诊断版时，可直接比较两个方向的计数。超时弹窗也会显示摘要。

![诊断版等待页面示例，核对数字和计数均为模拟数据](docs/windows-connection-check.png)

| 观察到的情况 | 如何解读 |
| --- | --- |
| 发送失败大于 0 | Windows 返回了发送错误。记录错误码，确认所选网卡及 IPv6 地址仍然可用。 |
| 探测提交增加，所有接收计数均为 0 | 本机系统接受了发送请求。仅凭本端计数无法判断数据在哪里丢失，需核对另一端同一时段的结果。 |
| 同地址异端口或不同地址大于 0 | 收到了来源不符的探测标记。程序会丢弃这些包，无法确认发送者。 |
| 匹配探测大于 0 | 收到了来源地址、端口与标记都匹配的包。仍需完成 QUIC 双向验证。 |
| 系统默认选择与套接字绑定不同 | 比较所选网卡到目标的路由查询结果。仅凭编号差异无法断定包经过了代理。 |

复制的排查摘要不含 IP、连接码、核对数字或账号。请勿分享配对页截图。诊断版不会写入连接日志，也不会修改代理、防火墙或路由。详细操作见[诊断说明](docs/windows-connection-check.txt)。

## v1.3.0 原版与使用方法

用 Mac 或 Windows 电脑连接另一条家庭宽带上的 Windows 桌面。两边各有一人操作，通过一次性配对码建立 IPv6 UDP 直连，无需协调服务器或中继。

**下表提供原版 v1.3.0 测试包。** 想继续用稳定版，可以下载 [v1.2.1](https://github.com/xiaoxiaoshuo/rdp6/releases/tag/v1.2.1)。使用原生 RDP-UDP 转发时，请两端都升级到 v1.3.0。原来的配对流程不变。

| 电脑 | 测试版下载 | 用途 |
| --- | --- | --- |
| Intel Mac，目标系统为 macOS 10.15 Catalina | [RDP6.app 1.3.0](https://github.com/xiaoxiaoshuo/rdp6/releases/download/v1.3.0/RDP6-macOS-10.15-Intel.zip) | 控制端，调用本机已安装的 Microsoft Remote Desktop 或 Windows App |
| Windows 10 / 11 x64 | [RDP6.exe 1.3.0](https://github.com/xiaoxiaoshuo/rdp6/releases/download/v1.3.0/RDP6-Windows-x64.zip) | 可选控制端或被控端，提供 Windows 桌面帧率和编码统计 |

[版本与 SHA-256](https://github.com/xiaoxiaoshuo/rdp6/releases/tag/v1.3.0) · [Mac 使用说明](macos/README-zh.txt) · [Windows 使用说明](使用说明.txt)

## 用 Mac 连接 Windows

1. 在 Mac 上解压 ZIP，将 `RDP6.app` 拖入「应用程序」。先确认现有的微软远程桌面能独立打开。Mac 上无需 Go、Rust、Python 或额外驱动。
2. 在 Windows 上打开 `RDP6.exe`，选择「被控端」。Mac 打开 RDP6 后已是控制端。两边都要选择有公网 IPv6 的联网网卡。
3. 私下交换各自的 `R6-` 连接码，通过电话等独立渠道核对 8 位数字。一致后双方点击连接，由 Windows 端明确同意本次授权。
4. Mac 会尝试打开微软远程桌面。如果没有自动弹出，在 RDP6 点「复制入口」，到微软应用中选「添加电脑」，把完整的 `127.0.0.1:端口` 粘贴到「PC 名称」。仅在微软客户端里登录 Windows。
5. 使用过程中保留两边的 RDP6 窗口。结束时点「断开连接」。再次配对必须使用新码，旧入口不能复用。

若两端均使用 Windows，分别选择「控制端」和「被控端」，以同样步骤配对，控制端由系统的 mstsc 打开桌面。

![Windows 端角色选择，网卡地址为示例](docs/home.png)

## 测试原生 RDP-UDP

Windows 控制端和 Intel Mac 控制端都能转发微软远程桌面发出的原生 UDP 报文。Windows 被控端仍使用本机远程桌面服务。TCP 主连接先建立并在整个会话中保留，客户端和系统决定是否启用附加的 RDP-UDP 通道。服务端策略、客户端版本或本机入口不支持 UDP 时，继续使用 TCP。无需更改注册表或路由器设置。[微软的传输策略说明](https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-admx-terminalserver#ts_select_transport)

**TCP 回退只作用于远程桌面这一层。** 两台电脑之间的 QUIC 隧道仍需要双向 IPv6 UDP。若家宽网络无法建立隧道，切换到桌面 TCP 也无法绕过网络限制。Mac 端仍需已安装的微软客户端，尚未确认 Catalina 上的旧版客户端会为普通 Windows 桌面启用 UDP。

### 登录后如何确认

1. 按原方式登录，在桌面上拖动窗口或滚动页面约 10 秒。查看 Windows 连接页右上角，或 Mac「连接诊断」上方的传输状态。
2. 点「复制诊断」查看本端的 UDP 发包数、收包数和丢弃次数。发送按交给 QUIC 的完整原始报文计数，接收按成功交给本机应用的完整报文计数。丢弃包括超长、队列压力、重组超时或本机收发错误，不能用来计算公网丢包率。
3. 「双向收发」仅表示已观察到同一 UDP 通道多次往返。画面实际走哪条通道由微软客户端和主机决定。若客户端提供“连接信息”，可在那里进一步核实。

| 传输状态 | 怎样理解 |
| --- | --- |
| TCP · 等待桌面 / 等待 RDP-UDP | 正在等待桌面主连接或首个 UDP 包。 |
| TCP · 未检测到 RDP-UDP | 桌面主连接建立 8 秒后仍未看到 UDP。先确认已登录，后续如有流量会自动更新。 |
| TCP · UDP 探测中 / UDP 未确认 | 已有请求，尚未观察到持续往返。首次尝试 8 秒后仍未确认会保留 TCP 提示。 |
| TCP + UDP · 双向收发 | 同一来源的发送和接收各至少 2 包，最近 15 秒内两个方向均有数据。 |
| TCP · UDP 已静默 | 曾观察到双向收发，最近至少一个方向安静了 15 秒。桌面闲置也可能出现此提示。恢复活动后再看。 |
| TCP · 未协商 UDP 转发 / 已关闭 RDP-UDP / UDP 入口不可用 | 对端版本或能力受限、手动禁用，或本机端口不可用。TCP 保持可用。 |

如需对照同一网络下的体验，断开后只在一端以临时环境变量启动，再重新配对。默认启动恢复自动模式。下面的命令都不修改系统设置。

- Windows 在解压目录的 PowerShell 里运行 `cmd.exe /d /c "set RDP6_TCP_ONLY=1&&RDP6.exe"`。
- Mac 在终端运行 `RDP6_TCP_ONLY=1 /Applications/RDP6.app/Contents/MacOS/RDP6`。

## 自动估距和连接诊断

配对方式不变。连接后，Windows 与 Mac 会在本机按 IPv6 识别地区、运营商和是否跨网，并自动估算距离。无需手填，不需要定位权限、外部查询服务或中继。建议两端同时升级。新版仍可连接旧版，对方不支持的项目显示为横线。

下图是 Windows 被控端的模拟数据。两端都识别到上海，跨运营商的连接往返 23.8 ms，高于 6.9 ms 的稳定基线，适合先排查无线干扰和上传排队。

![被控端连接诊断示例，当前往返 23.8 ms，曾低至 6.5 ms](docs/online.png)

### 怎样用这些读数排查卡顿

1. 连上桌面后让画面静止约 15 秒，待「稳定基线」采到至少 10 个有效样本，记下它和「当前往返」。尽量用网线，先暂停网盘同步和大文件传输。
2. 连续拖动窗口或滚动页面约 10 秒，卡顿时点「复制诊断」。停止操作后等 10 秒再复制一次。把两段文字分别粘贴保存，先比较高于基线的时间和波动，再检查丢包、跳帧及编码。
3. 每次只改变一个因素。如果暂停上传或切换网线后明显好转，先查带宽排队或无线网络。如果两端有线空载时基线也持续偏高，可在相似时段对比同网和跨运营商连接。换网后需重新配对。

| 读数 | 可以怎样判断 |
| --- | --- |
| 本机、对端、运营商 | 按两端 IPv6 匹配网络。运营商品牌相同或不同时分别显示「同运营商」或「跨运营商」。只能识别自治系统号时显示 AS 关系，无法确认时显示「归属待定」。 |
| 估距 | 同城显示区县间距的参考范围，跨城显示中心直线距离，省级只能给出较宽的范围。缺少地区数据时显示未知。 |
| 当前往返、稳定基线、高于基线 | 当前是 QUIC 平滑 RTT。基线取最近 60 秒低延迟样本中最集中一组的中位数。高于基线的时间包含多种来源，无法直接当作排队时间。 |
| 最低、低延迟区间 | 最低是本次连接的最小 RTT，诊断摘要保留当前值相对最低值的增量。低延迟区间显示计算基线时选取的一组样本的两端。 |
| 近 10 秒波动 | 一秒采样一次，用窗口内平滑 RTT 的最大值减最小值。短于采样间隔的尖峰可能被忽略。波动或高于基线的时间达到 15 ms 时提示复查。基线尚不可用时和本次最低值比较。 |
| 上行、下行、发送、接收 | 按本端视角统计实际隧道流量。速率按相邻样本的实际间隔换算为 Mbps，累计量为 MiB。包含协议开销。桌面静止时用量低很正常，不能代表宽带上限。 |
| 画面、操作方向丢包 | 画面方向从被控端到控制端，操作方向相反。两端分别按近 10 秒 QUIC 判丢包数与发送包数的增量估算，不区分包内具体内容。少于 20 个发送包时显示横线。达到 1% 时提示检查，单次读数可能受包重排序和检测延迟影响。 |
| 主机输出 FPS、编码时间 | 由 Windows 的 RemoteFX Graphics 计数器提供。帧率反映主机输出，无法测量控制端屏幕的实际刷新或输入到显示的总耗时。画面静止时低帧正常，持续操作时编码达到 33 ms 可优先检查主机 CPU、GPU 和分辨率。 |
| 主机、网络、控制端跳帧 | Windows 对三个原因分别统计每秒跳过的帧数。观察是否持续增长，偶发一次不足以认定瓶颈。性能计数器不可用、缺少活动远程会话或有多个活动远程会话时可能没有读数。 |

[查看控制端示例](docs/online-viewer.png) · [微软远程桌面图形性能计数器](https://learn.microsoft.com/zh-cn/azure/virtual-desktop/remotefx-graphics-performance-counters) · [QUIC 往返时间和丢包判定](https://www.rfc-editor.org/rfc/rfc9002.html)

### 自动估距和低延迟样本

两端用同一份离线索引，对已通过身份确认的两个 IPv6 地址分别查询。地区和运营商归属来自网段记录，可能受 VPN、运营商集中出口、注册地及地址重新分配影响。展示范围用于解释网络表现，无法定位家庭住址，也不测量实际布线路径。未添加路由跳数探测。

- 同城时按当地不同区县行政中心或居民点之间的距离分布取第 90 百分位，向上取整到 10 km。例如上海样本对应 0–60 km，深圳对应 0–40 km。该范围不能保证覆盖每一对用户。
- 跨城市时按两个代表点计算球面距离，取整到 10 km。至少有一端只有省级信息时，用两地跨度扩大参考范围。若缺少地区信息，保留能识别的运营商，距离显示未知。
- 每秒观察一次平滑往返，收发字节均有增长时才加入样本。保留最近 60 秒、最多 60 个样本，间隔超过 4 秒重置。至少 10 个有效样本后，按延迟升序取较低的一半，在其中取宽度最小的一组，样本数为总数的 20% 向上取整且至少 4 个。同宽时优先低延迟组。以组内中位数为基线。若组内跨度大于 2 ms 和中位数的 20% 两者中的较大值，显示「波动较大」。
- 稳定区间用于检查估距是否合理。若按理想光纤传播速度也很难解释该距离，显示「距离与时延不符」。延迟升高不会抬高地理距离。[估距细节与数据来源](data/README.md) · [ITU-T G.114 传播时延参考](https://www.itu.int/rec/T-REC-G.114-200305-I/en)

### 同城往返 23.8 ms 怎么看

一次读数不足以判断原因。对照上图，当前 23.8 ms 比稳定基线 6.9 ms 多 16.9 ms，近 10 秒又波动 19 ms，可以先暂停网盘上传，换网线复测。如果长期稳定在 22 到 24 ms 且没有明显丢包，优先比较两端宽带接入和运营商路径。主机和控制端的处理时间需结合编码与跳帧另行判断。

程序把同城基线达到 20 ms 作为排查提示，阈值属于经验值。运营商不同只说明两端接入网不同，无法据此认定跨网导致卡顿。[浙江省通信管理局记录的宁波案例](https://zjca.miit.gov.cn/xwdt/gzdt/qydt/art/2025/art_125bc1407e4e4a2baa03b5e47d53eaa1.html)展示了互联路径改变对时延的影响，具体家庭线路仍需实测。

### 诊断数据范围

两端完成身份确认后，支持诊断的控制端在原加密连接内发送固定 23 字节的 QUIC 数据报。被控端收到请求后才回报。每端每秒最多发送一次，内容仅含协议标识、角色、序号、丢包和图形计数。超过约 4 秒未收到的对端数据不再展示。统计缺失不会阻止远程桌面连接。

「复制诊断」由用户手动操作，包含可识别的运营商品牌或 AS 号、粗略估距、统计和建议，不包含地区名、坐标、连接码、IP、端口、账户、设备名、窗口内容或剪贴板原文。程序不会主动向第三方发送诊断。分享截图前注意遮挡地区和地址。

[IP Geolocation by DB-IP](https://db-ip.com) · [GeoNames](https://www.geonames.org/) · [ip2region](https://github.com/lionsoul2014/ip2region) · [城市代码](https://github.com/modood/Administrative-divisions-of-China) · [快照、修改与许可](data/README.md)

## 使用条件和边界

- 两端都需要可用的公网 IPv6 与双向 UDP。运营商、VPN 和路由器的限制会影响成功率。程序不提供中继或 IPv4 回退。
- Windows 被控端需要支持且已启用远程桌面，服务使用默认 TCP 3389。Windows 家庭版可以作为控制端。Mac 端只负责发起访问。
- 保持防火墙开启，建议启用网络级别身份验证。不要将 3389 映射到公网。程序不修改系统配置，不读取用户密码。本机回环入口可被同机其他进程访问，只在可信设备上使用。
- 连接码含临时公钥和 IPv6 地址，有效期 15 分钟。每次配对等待最多 2 分钟。连接码到期不会中断已建立的会话。关闭桌面后可在 5 分钟内重连，连续 5 分钟无桌面连接时自动关闭隧道。
- 远程桌面可能显示本机地址与证书名称不符。请通过独立渠道核实目标电脑和证书，无法确认时取消。服务端账号权限由 Windows 管理。
- Mac 包未使用 Apple Developer ID 签名或公证，Windows 包也没有商业代码签名。请核对来源和散列值并遵循设备的安全策略，不要关闭安全保护。
- macOS 10.15 是构建目标。请在实际的 Intel Mac 与两端宽带环境中验证打开桌面和登录。

## 下载后校验

诊断版可在下载目录打开 PowerShell，运行 `Get-FileHash .\RDP6-Windows-x64-diag.zip -Algorithm SHA256`，与诊断版发布页的 SHA-256 值对照。

校验原版时，在「终端」进入下载目录，运行 `shasum -a 256 RDP6-macOS-10.15-Intel.zip`。在 Windows 的 PowerShell 中运行 `Get-FileHash .\RDP6-Windows-x64.zip -Algorithm SHA256`。核对发布页 `SHA256SUMS.txt` 中对应文件的一整行散列值，结果不符请勿打开。

## 传输路径

```text
Mac 的微软远程桌面 → 127.0.0.1 动态端口 → QUIC / TLS 1.3 → Windows 端 127.0.0.1:3389
Windows 的 mstsc  → 127.0.0.2 动态端口 → QUIC / TLS 1.3 → Windows 端 127.0.0.1:3389
```

每次配对都生成新的临时身份，双方用连接码里的公钥验证对端。每条桌面 TCP 连接对应一条可靠的 QUIC 双向流。控制端在同一个回环地址与动态端口接收本机 UDP。只有已认证连接协商了新版协议、支持 QUIC DATAGRAM 且存在已接通的桌面 TCP 流，才能转发 UDP。被控端只把报文交给本机 UDP 3389，回包按原来源端口分发。没有独立的公网 UDP 监听服务。协议、限制与测试方法见 [RDP-UDP 转发说明](docs/rdp-udp.md)。微软客户端设置见 [微软的 Mac 客户端说明](https://learn.microsoft.com/en-us/previous-versions/remote-desktop-client/remote-desktop-macos)。

## v1.3.0 测试版验证范围

- 在 Windows 上构建 Win64 程序并交叉编译 Intel Mac 应用。Mac 端检查 AppKit 编译、Mach-O 架构与最低系统、系统依赖、临时签名完整性和 ZIP 可执行权限。此版没有在 macOS 真机启动。
- 在本机用 Mac 客户端的 Rust 网络模块与 Go 被控端做 IPv6 回环测试，覆盖延迟点击、双向握手、错误密钥拒绝、传输、重连、诊断数据及旧版兼容。在 Windows 上验证单端模拟丢包的方向和桌面服务登录前的握手。回显测试中的帧率为合成读数，本版未通过账户登录验证实际桌面的帧率。
- UDP 回显验证两种控制端与 Windows 被控端之间的报文边界、多来源、重组和诊断共存。另测 Windows 双端丢包与突发流量、UDP 无回应时的 TCP 连接，以及两个方向与 v1.2.1 的兼容性。
- 本机直接连接和经隧道连接时，Windows 服务均响应 TCP 登录前握手，未回应未登录状态下单独构造的 RDP-UDP 初始化请求。尚未验证微软客户端登录后的原生 UDP 协商、实际画面传输、Catalina 真机启动或两条家庭宽带之间的连通性。测试版没有延时或帧率提升承诺。

## 构建 Mac 版

在具备 Xcode 命令行工具、Rust 1.88 或更新版本和 Python 3 的 Mac 上，从仓库根目录运行。构建过程使用 `macos/Cargo.lock`，目标固定为 Intel x86_64，产物位于 `dist/RDP6-macOS-10.15-Intel.zip`。

```bash
rustup target add x86_64-apple-darwin
export MACOSX_DEPLOYMENT_TARGET=10.15
bash macos/package.sh
python3 macos/verify.py dist/RDP6-macOS-10.15-Intel.zip
cargo test --locked --release --manifest-path macos/Cargo.toml --target x86_64-apple-darwin --lib
```

打包脚本生成本机临时签名，检查应用标识、Mach-O 最低系统版本、系统库、ZIP 权限及文件完整性。在 Intel Mac 上可运行以下互通测试，Go 仅用于从本版 Windows 代码编译回环测试端。它用本机临时回显服务替代 Windows 桌面，不接受外部地址。

```bash
export RDP6_GO_PEER="$(mktemp -d)/rdp6-local-host"
CGO_ENABLED=0 go test -c -o "$RDP6_GO_PEER" pair.go tunnel.go diagnostics.go baseline.go route.go udp.go mac_interop_test.go mac_interop_darwin_test.go
cargo test --locked --release --manifest-path macos/Cargo.toml --target x86_64-apple-darwin --test go_v1 -- --ignored --nocapture --test-threads=1
```

`RDP6.app/Contents/MacOS/RDP6 --ui-smoke` 仅在本机生成测试码，打开窗口核对控件状态后退出。不会连接真实电脑或读取剪贴板。

## 构建 Windows 版

使用 Windows x64 上的 Go 1.27.5，进入本目录执行下列 PowerShell 命令。首次构建需要下载 go.mod 中列出的开源依赖。无需安装 C 编译器。

    $env:CGO_ENABLED = "0"
    go mod download
    go mod verify
    go vet ./...
    go test -count=1 -v -timeout 90s ./...
    go build -trimpath -buildvcs=false -ldflags "-H=windowsgui -s -w" -o RDP6.exe .
    .\RDP6.exe --self-test | Out-String
    .\RDP6.exe --diagnose | Out-String

命令行自检只访问本机回环，默认校验双向 2 MiB 的可靠流传输以及 1132 和 1232 字节的 UDP 回显。诊断报告显示网卡名、地址数量、绑定结果和 RDP 配置提示。默认不输出完整连接码和 IP 地址。

可选本机集成测试需要明确设置环境变量。测试只连接本机已有的 Windows RDP TCP 服务，不发送登录信息。另一个测试绑定本机网卡的两个 IPv6 地址，只在本机传输握手数据。这些测试不能验证跨运营商直连。

    $env:RDP6_CHECK_LOCAL_WINDOWS="1"
    go test -v -run "TestWindowsService|TestLocalAdapterPath" .
    Remove-Item Env:RDP6_CHECK_LOCAL_WINDOWS

要在 Windows 上检查 Mac 端的网络代码，可安装 Rust 后执行以下命令。测试使用 Go 被控端和回显服务，测试中的真实本机 RDP 协商需要另外设置 `RDP6_CHECK_LOCAL_WINDOWS=1` 并移除 `--skip windows_v1_local_rdp`，只访问本机已有的服务。

    $env:RDP6_GO_PEER = Join-Path $env:TEMP ("rdp6-peer-" + [guid]::NewGuid() + ".exe")
    go test -c -o "$env:RDP6_GO_PEER" pair.go tunnel.go diagnostics.go baseline.go route.go udp.go network_windows.go pathinfo_windows.go mac_interop_test.go
    cargo test --locked --release --manifest-path macos/Cargo.toml --lib
    cargo test --locked --release --manifest-path macos/Cargo.toml --test go_v1 -- --ignored --nocapture --test-threads=1 --skip windows_v1_local_rdp
    Remove-Item -LiteralPath $env:RDP6_GO_PEER
    Remove-Item Env:RDP6_GO_PEER

已包含图标及版本资源 rsrc_windows_amd64.syso。若要从零生成，先执行以下命令，然后重新构建。

    go run icon.go
    go install github.com/tc-hib/go-winres@v0.3.3
    & "$(go env GOPATH)\bin\go-winres.exe" simply --arch amd64 --manifest gui --product-version 1.3.0 --file-version 1.3.0 --file-description "RDP6 家宽远程桌面" --product-name RDP6 --original-filename RDP6.exe --icon app.png

## 结构

- route.go 和 macos/src/route.rs 在两端读取 [data/ipv6.bin](data/README.md)。该索引已随源码提供，日常构建不需要重新下载或生成。baseline.go 和 macos/src/baseline.rs 在本地选取稳定的低延迟样本。

- diagnostics.go 和 macos/src/diagnostics.rs 以同一格式交换统计、计算时间窗口并生成排查建议。graphics_windows.go 使用 Windows 自带的 WTS 和 PDH 接口读取单一活动远程会话的图形计数器。
- macos/src 包含 Mac 原生 AppKit 界面、临时连接码、TLS 认证、QUIC 隧道与微软客户端启动逻辑。macos/tests/go_v1.rs 对接 Windows 主机逻辑。
- pair.go 生成临时凭据、解析连接码、计算核对数字，对 TLS 1.3 双方的公钥进行固定验证。连接码不含私钥。CRC 仅用于发现复制错误，不能证明发送者身份。
- udp.go 和 macos/src/udp.rs 负责仅限回环的原生 UDP 转发、报文分片和重组、映射回收与状态统计。
- tunnel.go 只接收指定 IPv6 端点，使用同一个 UDP 套接字进行双向探测和 QUIC 通信。每条桌面 TCP 连接对应一条双向可靠流。默认不支持任意转发目标。
- pathinfo_windows.go 统计连接期间的探测包和发送错误，从本机查询网卡与路由，生成可复制的排查摘要。
- network_windows.go 用 Windows IP Helper 读取候选地址，绑定指定网卡，读取 Windows 远程桌面配置并调用系统 mstsc。
- ui_windows.go、paint_windows.go、win32_windows.go 包含 GUI、确认流程和空闲通道清理逻辑。
- selfcheck.go 在回环建立双端，向临时回显服务发送随机字节并校验返回结果。
- *_test.go 覆盖错误连接码、公钥不匹配、取消、数据丢失、不同点击顺序、重连、界面状态以及可选的本机集成测试。

## 两地验收

在不同家庭网络分别选择两个角色，通话核对数字后连接。确认活动桌面能显示、操作，对照两边的传输状态和 UDP 计数，再按上文只用 TCP 复测。关闭微软远程桌面客户端后从 RDP6 重新打开，再从任一端断开。确认旧的本机入口已关闭。不要在测试报告中粘贴连接码、账号或密码。
