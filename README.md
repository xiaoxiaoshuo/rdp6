# RDP6 家宽远程桌面

用 Mac 或 Windows 电脑连接另一条家庭宽带上的 Windows 桌面。两边各有一人操作，通过一次性配对码建立 IPv6 UDP 直连，无需协调服务器或中继。

| 电脑 | 下载 | 用途 |
| --- | --- | --- |
| Intel Mac，目标系统为 macOS 10.15 Catalina | [RDP6.app 1.2.0](https://github.com/xiaoxiaoshuo/rdp6/releases/download/v1.2.0/RDP6-macOS-10.15-Intel.zip) | 控制端，调用本机已安装的 Microsoft Remote Desktop 或 Windows App |
| Windows 10 / 11 x64 | [RDP6.exe 1.2.0](https://github.com/xiaoxiaoshuo/rdp6/releases/download/v1.2.0/RDP6-Windows-x64.zip) | 可选控制端或被控端，提供 Windows 桌面帧率和编码统计 |

[版本与 SHA-256](https://github.com/xiaoxiaoshuo/rdp6/releases/tag/v1.2.0) · [Mac 使用说明](macos/README-zh.txt) · [Windows 使用说明](使用说明.txt)

## 用 Mac 连接 Windows

1. 在 Mac 上解压 ZIP，将 `RDP6.app` 拖入「应用程序」。先确认现有的微软远程桌面能独立打开。Mac 上无需 Go、Rust、Python 或额外驱动。
2. 在 Windows 上打开 `RDP6.exe`，选择「被控端」。Mac 打开 RDP6 后已是控制端。两边都要选择有公网 IPv6 的联网网卡。
3. 私下交换各自的 `R6-` 连接码，通过电话等独立渠道核对 8 位数字。一致后双方点击连接，由 Windows 端明确同意本次授权。
4. Mac 会尝试打开微软远程桌面。如果没有自动弹出，在 RDP6 点「复制入口」，到微软应用中选「添加电脑」，把完整的 `127.0.0.1:端口` 粘贴到「PC 名称」。仅在微软客户端里登录 Windows。
5. 使用过程中保留两边的 RDP6 窗口。结束时点「断开连接」。再次配对必须使用新码，旧入口不能复用。

若两端均使用 Windows，分别选择「控制端」和「被控端」，以同样步骤配对，控制端由系统的 mstsc 打开桌面。

![Windows 端角色选择，网卡地址为示例](docs/home.png)

## v1.2.0 连接诊断

建议两端同时升级。直连后每秒刷新，沿用原来的长码和数字核对方式。与旧版可以连接，对方不支持的项目显示为横线。下图是 Windows 被控端的模拟数据。

![被控端连接诊断示例，当前往返 23.8 ms，曾低至 6.5 ms](docs/online.png)

### 先观察 30 秒

1. 连上桌面后让画面静止约 10 秒，记下「本次最低」和「当前往返」。尽量用网线，先暂停网盘同步和大文件传输。
2. 连续拖动窗口或滚动页面约 10 秒，卡顿时点「复制诊断」。停止操作后等 10 秒再复制一次。把两段文字分别粘贴保存，先比较延迟增量和波动，再检查丢包、跳帧及编码。
3. 每次只改变一个因素。如果暂停上传或切换网线后明显好转，先查带宽排队或无线网络。如果两端有线空载时最低值也持续偏高，可在相似时段对比同网和跨运营商连接。换网后需重新配对。

| 读数 | 可以怎样判断 |
| --- | --- |
| 当前往返、本次最低、增量 | 当前是 QUIC 平滑 RTT，最低是本次连接的最小 RTT。增量是两者之差，包含多种延迟来源，无法直接当成排队时间。 |
| 近 10 秒波动 | 一秒采样一次，用窗口内平滑 RTT 的最大值减最小值。短于采样间隔的尖峰可能被忽略。波动或增量达到 15 ms 时提示复查。 |
| 上行、下行、发送、接收 | 按本端视角统计实际隧道流量。速率按相邻样本的实际间隔换算为 Mbps，累计量为 MiB。包含协议开销。桌面静止时用量低很正常，不能代表宽带上限。 |
| 画面、操作方向丢包 | 画面方向从被控端到控制端，操作方向相反。两端分别按近 10 秒 QUIC 判丢包数与发送包数的增量估算，不区分包内具体内容。少于 20 个发送包时显示横线。达到 1% 时提示检查，单次读数可能受包重排序和检测延迟影响。 |
| 主机输出 FPS、编码时间 | 由 Windows 的 RemoteFX Graphics 计数器提供。帧率反映主机输出，无法测量控制端屏幕的实际刷新或输入到显示的总耗时。画面静止时低帧正常，持续操作时编码达到 33 ms 可优先检查主机 CPU、GPU 和分辨率。 |
| 主机、网络、控制端跳帧 | Windows 对三个原因分别统计每秒跳过的帧数。观察是否持续增长，偶发一次不足以认定瓶颈。性能计数器不可用、缺少活动远程会话或有多个活动远程会话时可能没有读数。 |

[查看控制端示例](docs/online-viewer.png) · [微软远程桌面图形性能计数器](https://learn.microsoft.com/zh-cn/azure/virtual-desktop/remotefx-graphics-performance-counters) · [QUIC 往返时间和丢包判定](https://www.rfc-editor.org/rfc/rfc9002.html)

### 同城 50 公里，往返 23.8 ms 怎么看

「参考距离」预填 50 km，按实际情况改成 1 到 20000 的整数或清空。该数值只在本机参与计算。按光纤每公里单程约 5 微秒，50 km 沿直线路径的理想往返传播约 0.50 ms。接入、Wi-Fi、设备处理、流量排队和跨运营商绕行都会增加实测值。程序不会按 RTT 反推地理位置，也不会请求 IP 定位服务或探测路由跳数。[ITU-T G.114 传播时延参考](https://www.itu.int/rec/T-REC-G.114-200305-I/en)

普通办公更要看延迟是否稳定。同城有线空载可把 10 ms 以内视为很顺畅，10 到 20 ms 作为一般参考，20 ms 以上值得对照测试。这是排查经验，不能当成运营商承诺。填入不超过 50 km 时，程序会在最低往返达到 20 ms 时提醒检查基础路径。跨运营商互联方式确实会改变时延，[浙江省通信管理局记录的宁波案例](https://zjca.miit.gov.cn/xwdt/gzdt/qydt/art/2025/art_125bc1407e4e4a2baa03b5e47d53eaa1.html)中当地网间时延从 16.72 ms 降至 5 ms。该数据不能直接套用到两户家庭。

例如上图的 23.8 ms 比本次最低 6.5 ms 多出 17.3 ms，可先检查无线干扰和上传排队。如果始终在 22 到 24 ms 左右且没有明显丢包，先对比网络路径，再结合帧率与跳帧排查主机或控制端。

### 诊断数据范围

两端完成身份确认后，支持诊断的控制端在原加密连接内发送固定 23 字节的 QUIC 数据报。被控端收到请求后才回报。每端每秒最多发送一次，内容仅含协议标识、角色、序号、丢包和图形计数。超过约 4 秒未收到的对端数据不再展示。统计缺失不会阻止远程桌面连接。

「复制诊断」由用户手动操作，包含本机参考距离、统计和建议，不包含连接码、IP、端口、账户、设备名、窗口内容或剪贴板原文。程序不会主动向第三方发送诊断。

## 使用条件和边界

- 两端都需要可用的公网 IPv6 与双向 UDP。运营商、VPN 和路由器的限制会影响成功率。程序不提供中继或 IPv4 回退。
- Windows 被控端需要支持且已启用远程桌面，服务使用默认 TCP 3389。Windows 家庭版可以作为控制端。Mac 端只负责发起访问。
- 保持防火墙开启，建议启用网络级别身份验证。不要将 3389 映射到公网。程序不修改系统配置，不读取用户密码。本机回环入口可被同机其他进程访问，只在可信设备上使用。
- 连接码含临时公钥和 IPv6 地址，有效期 15 分钟。每次配对等待最多 2 分钟。连接码到期不会中断已建立的会话。关闭桌面后可在 5 分钟内重连，连续 5 分钟无桌面连接时自动关闭隧道。
- 远程桌面可能显示本机地址与证书名称不符。请通过独立渠道核实目标电脑和证书，无法确认时取消。服务端账号权限由 Windows 管理。
- Mac 包未使用 Apple Developer ID 签名或公证，Windows 包也没有商业代码签名。请核对来源和散列值并遵循设备的安全策略，不要关闭安全保护。
- macOS 10.15 是构建目标。请在实际的 Intel Mac 与两端宽带环境中验证打开桌面和登录。

## 下载后校验

在「终端」进入下载目录，运行 `shasum -a 256 RDP6-macOS-10.15-Intel.zip`。在 Windows 的 PowerShell 中运行 `Get-FileHash .\RDP6-Windows-x64.zip -Algorithm SHA256`。核对发布页 `SHA256SUMS.txt` 中对应文件的一整行散列值，结果不符请勿打开。

## 传输路径

```text
Mac 的微软远程桌面 → 127.0.0.1 动态端口 → QUIC / TLS 1.3 → Windows 端 127.0.0.1:3389
Windows 的 mstsc  → 127.0.0.2 动态端口 → QUIC / TLS 1.3 → Windows 端 127.0.0.1:3389
```

每次配对都生成新的临时身份，双方用连接码里的公钥验证对端。每条桌面 TCP 连接对应一条 QUIC 双向流，程序不转发原生 RDP-UDP 附加通道。详细设置见 [微软的 Mac 客户端说明](https://learn.microsoft.com/en-us/previous-versions/remote-desktop-client/remote-desktop-macos)。

## v1.2.0 验证范围

- 在 Windows 上构建 Win64 程序并交叉编译 Intel Mac 应用。Mac 端检查 AppKit 编译、Mach-O 架构与最低系统、系统依赖、临时签名完整性和 ZIP 可执行权限。此版没有在 macOS 真机启动。
- 在本机用 Mac 客户端的 Rust 网络模块与 Go 被控端做 IPv6 回环测试，覆盖延迟点击、双向握手、错误密钥拒绝、传输、重连、诊断数据及旧版兼容。在 Windows 上验证单端模拟丢包的方向和桌面服务登录前的握手。回显测试中的帧率为合成读数，Windows 原生计数器另行测试。
- 未覆盖实际 Catalina 桌面、微软客户端自动启动、两条家庭宽带之间的连通性或用户登录。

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
CGO_ENABLED=0 go test -c -o "$RDP6_GO_PEER" pair.go tunnel.go diagnostics.go mac_interop_test.go mac_interop_darwin_test.go
cargo test --locked --release --manifest-path macos/Cargo.toml --target x86_64-apple-darwin --test go_v1 -- --ignored --nocapture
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

命令行自检只访问本机回环。诊断报告显示网卡名、地址数量、绑定结果和 RDP 配置提示。默认不输出完整连接码和 IP 地址。

可选本机集成测试需要明确设置环境变量。测试只连接本机已有的 Windows RDP TCP 服务，不发送登录信息。另一个测试绑定本机网卡的两个 IPv6 地址，只在本机传输握手数据。这些测试不能验证跨运营商直连。

    $env:RDP6_CHECK_LOCAL_WINDOWS="1"
    go test -v -run "TestWindowsService|TestLocalAdapterPath" .
    Remove-Item Env:RDP6_CHECK_LOCAL_WINDOWS

要在 Windows 上检查 Mac 端的网络代码，可安装 Rust 后执行以下命令。测试使用 Go 被控端和回显服务，测试中的真实本机 RDP 协商需要另外设置 `RDP6_CHECK_LOCAL_WINDOWS=1` 并移除 `--skip windows_v1_local_rdp`，只访问本机已有的服务。

    $env:RDP6_GO_PEER = Join-Path $env:TEMP ("rdp6-peer-" + [guid]::NewGuid() + ".exe")
    go test -c -o "$env:RDP6_GO_PEER" pair.go tunnel.go diagnostics.go network_windows.go mac_interop_test.go
    cargo test --locked --release --manifest-path macos/Cargo.toml --lib
    cargo test --locked --release --manifest-path macos/Cargo.toml --test go_v1 -- --ignored --nocapture --skip windows_v1_local_rdp
    Remove-Item -LiteralPath $env:RDP6_GO_PEER
    Remove-Item Env:RDP6_GO_PEER

已包含图标及版本资源 rsrc_windows_amd64.syso。若要从零生成，先执行以下命令，然后重新构建。

    go run icon.go
    go install github.com/tc-hib/go-winres@v0.3.3
    & "$(go env GOPATH)\bin\go-winres.exe" simply --arch amd64 --manifest gui --product-version 1.2.0 --file-version 1.2.0 --file-description "RDP6 家宽远程桌面" --product-name RDP6 --original-filename RDP6.exe --icon app.png

## 结构

- diagnostics.go 和 macos/src/diagnostics.rs 以同一格式交换统计、计算时间窗口并生成排查建议。graphics_windows.go 使用 Windows 自带的 WTS 和 PDH 接口读取单一活动远程会话的图形计数器。
- macos/src 包含 Mac 原生 AppKit 界面、临时连接码、TLS 认证、QUIC 隧道与微软客户端启动逻辑。macos/tests/go_v1.rs 对接 Windows 主机逻辑。
- pair.go 生成临时凭据、解析连接码、计算核对数字，对 TLS 1.3 双方的公钥进行固定验证。连接码不含私钥。CRC 仅用于发现复制错误，不能证明发送者身份。
- tunnel.go 只接收指定 IPv6 端点，使用同一个 UDP 套接字进行双向探测和 QUIC 通信。每条桌面 TCP 连接对应一条双向可靠流。默认不支持任意转发目标。
- network_windows.go 用 Windows IP Helper 读取候选地址，绑定指定网卡，读取 Windows 远程桌面配置并调用系统 mstsc。
- ui_windows.go、paint_windows.go、win32_windows.go 包含 GUI、确认流程和空闲通道清理逻辑。
- selfcheck.go 在回环建立双端，向临时回显服务发送随机字节并校验返回结果。
- *_test.go 覆盖错误连接码、公钥不匹配、取消、数据丢失、不同点击顺序、重连、界面状态以及可选的本机集成测试。

## 两地验收

在不同家庭网络分别选择两个角色，通话核对数字后连接。确认活动桌面能显示、操作，并检查双方流量计数。关闭微软远程桌面客户端后从 RDP6 重新打开，再从任一端断开。确认旧的本机入口已关闭。不要在测试报告中粘贴连接码、账号或密码。
