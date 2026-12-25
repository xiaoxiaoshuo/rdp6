# RDP6 家宽远程桌面

让两台不同家庭宽带下的 Windows 电脑通过 IPv6 UDP 打洞，建立加密的远程桌面连接。双方现场配对，无需部署协调或中继服务器。

**[下载 Windows x64 免安装包](https://github.com/xiaoxiaoshuo/rdp6/releases/latest/download/RDP6-Windows-x64.zip)** · [版本与校验值](https://github.com/xiaoxiaoshuo/rdp6/releases/latest) · [完整使用说明](./使用说明.txt)

![RDP6 角色选择界面，网卡地址为示例](docs/home.png)

## 使用方法

1. 两端分别解压并运行 `RDP6.exe`，选择实际联网的网卡。一端选「控制端」，另一端选「被控端」。
2. 双方私下交换连接码，通过电话等独立渠道核对 8 位数字。一致后双方点击连接，被控端确认本次授权。
3. 控制端在自动打开的 Windows 远程桌面窗口中登录。完成后点「断开连接」，关闭本次隧道。

## 使用条件

- 目标平台为 Windows 10 / 11 x64。两端需要公网 IPv6 和双向可达的 UDP 路径。运营商或路由器限制可能导致直连失败，程序不提供中继。
- 被控端需要启用 Windows 远程桌面，使用 TCP 3389。Windows 家庭版可以作为控制端。
- 请保持系统防火墙开启，建议启用网络级别身份验证。无需在路由器上映射 3389。只向可信人员发送配对码，程序不会代为输入或保存 Windows 密码。
- 初始配对码有效期为 15 分钟。关闭远程桌面后可在 5 分钟内重新连接，连续 5 分钟没有桌面连接时自动关闭隧道。

## 传输路径

```text
控制端 mstsc → 127.0.0.2 动态端口 → IPv6 UDP / QUIC / TLS 1.3 → 被控端 127.0.0.1:3389
```

两端用一次性公钥互相认证。程序只转发远程桌面的 TCP 数据，不转发原生 RDP-UDP 附加通道。界面中的本机自检通过后，仍需在两条实际宽带之间验证连通性。

## 构建和验证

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

已包含图标及版本资源 rsrc_windows_amd64.syso。若要从零生成，先执行以下命令，然后重新构建。

    go run icon.go
    go install github.com/tc-hib/go-winres@v0.3.3
    & "$(go env GOPATH)\bin\go-winres.exe" simply --arch amd64 --manifest gui --product-version 1.0.0 --file-version 1.0.0 --file-description "RDP6 家宽远程桌面" --product-name RDP6 --original-filename RDP6.exe --icon app.png

## 结构

- pair.go 生成临时凭据、解析连接码、计算核对数字，对 TLS 1.3 双方的公钥进行固定验证。连接码不含私钥。CRC 仅用于发现复制错误，不能证明发送者身份。
- tunnel.go 只接收指定 IPv6 端点，使用同一个 UDP 套接字进行双向探测和 QUIC 通信。每条桌面 TCP 连接对应一条双向可靠流。默认不支持任意转发目标。
- network_windows.go 用 Windows IP Helper 读取候选地址，绑定指定网卡，读取 Windows 远程桌面配置并调用系统 mstsc。
- ui_windows.go、paint_windows.go、win32_windows.go 包含 GUI、确认流程和空闲通道清理逻辑。
- selfcheck.go 在回环建立双端，向临时回显服务发送随机字节并校验返回结果。
- *_test.go 覆盖错误连接码、公钥不匹配、取消、数据丢失、不同点击顺序、重连、界面状态以及可选的本机集成测试。

## 两地验收

在不同家庭网络分别选择两个角色，通话核对数字后连接。确认活动桌面能显示、操作，并检查双方流量计数。关闭 mstsc 后重新打开，再从任一端断开。确认旧的本机入口已关闭。不要在测试报告中粘贴连接码、账号或密码。
