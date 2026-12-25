# RDP6 离线 IPv6 数据

`ipv6.bin` 是网络归属和粗略位置的只读索引。Windows 和 Mac 在编译时嵌入同一个文件。程序只读取已配对的两个 IPv6 地址的前 64 位，在本机分别查询网络和地区。运行时无需另装数据库，不发起定位请求，不把地区或里程加到配对码或诊断报文中。

## 数据来源与署名

| 来源 | 快照与许可 | 在本项目中的处理 |
| --- | --- | --- |
| [IP Geolocation by DB-IP](https://db-ip.com) | [IP to ASN Lite](https://db-ip.com/db/download/ip-to-asn-lite) 及 [IP to City Lite](https://db-ip.com/db/download/ip-to-city-lite)，2026 年 12 月，[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) | 选取 IPv6 区间，提取自治系统号、机构和地区，归并运营商品牌，过滤过宽记录并生成索引 |
| [GeoNames](https://www.geonames.org/export/) | cities500，2026 年 12 月 25 日，[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) | 选取国内居民点和行政中心坐标，计算代表点和区间 |
| [ip2region](https://github.com/lionsoul2014/ip2region) | [IPv6 文本快照](https://github.com/lionsoul2014/ip2region/tree/6a53f6acfca7c3a5bdaa953cd1745fc7dc6b920f/data) 和 [历史 IPv6 区间](https://github.com/lionsoul2014/ip2region/tree/6194a4c106f7f380e98d26a751079cd9994473ca/data)，采用 MIT 许可 | 提取国内 IPv6 运营商、地区及历史细分网段，在主要家宽地址池内补充匹配 |
| [行政区划数据](https://github.com/modood/Administrative-divisions-of-China/tree/c49d495b40ac73eb1a66f6eeae5f8fd10696f035) | cities.csv，[WTFPL v2](https://github.com/modood/Administrative-divisions-of-China/blob/c49d495b40ac73eb1a66f6eeae5f8fd10696f035/LICENSE) | 关联地级行政区代码和中文简称 |

两份发行包的 [第三方声明](../THIRD-PARTY-NOTICES.txt) 包含署名、许可链接及 ip2region 的 MIT 许可原文。上表所列整合、过滤、坐标聚合和格式转换由 RDP6 完成。数据提供方没有对估距结果作出保证。

## 估距的含义

- 主要面向中国大陆家庭宽带。网络表优先使用 ASN 与机构名称，能识别品牌时归并到运营商。同一运营商可能使用多个 ASN。只有 ASN 时显示「同一 AS」或「不同 AS」，避免把它等同于是否跨运营商。两端的接入网归属无法说明中间经过哪些网络。
- 国内地区优先使用细分网段。对部分家宽地址池，剔除可能指向总部的宽泛默认位置。若某个 /30、/32、/36 或 /40 前缀内有多个细分样本，省级归属一致率至少 80% 才用作补充。城市级补充至少需 3 个样本，/32 需 5 个，一致率至少 85%。地址可能重新分配，归属信息可能过时。
- 用城市的主要行政中心作为代表点，缺少中心时取样本经纬度的中位数。同城时取不同区县行政中心之间球面距离的第 90 百分位，向上取整到 10 km，显示从 0 到这个值的参考范围。行政中心不足 4 个时用当地居民点补充。这个区间描述地理样本分布，不能当作用户实际距离的置信区间或上限。
- 跨城市用两个代表点间的球面距离，地球半径取 6371 km，结果四舍五入到 10 km。省级代表点取所辖城市中心的平均坐标，样本很少时补入区县驻地。省级区间以代表点距离为中心，向两侧各留出两地跨度之和的一半，最低为 0，向外取整到 10 km。
- 中国大陆之外的地区主要使用城市中心，港澳台以外只保留至少覆盖一个 /36 大小的区间。只匹配到同一个中心且没有区县样本时不输出 0 km。地区缺失、回环和保留地址均不推测距离。
- 当低延迟样本足够稳定时，用区间高端的 RTT 加 0.5 ms 余量，按每毫秒往返对应约 100 km 的理想光纤传播距离，核对估距的合理性。若连扣除地域跨度后的代表点距离仍明显过大，显示「距离与时延不符」。排队、接入和跨网延迟不会增加估算的公里数。这个检查不能验证定位一定正确。

## 生成与核对

源代码包已有索引。常规构建不需要下载原始数据。维护者重新生成索引时使用 Python 3.11 或更高版本，在仓库根目录运行下列命令。

```console
python tools/build_ipv6.py .tools/ipv6-inputs --fetch
python tools/build_ipv6.py .tools/ipv6-inputs --output .tools/ipv6-check.bin
```

生成器列出输入地址、所需的字节范围和 SHA-256。它只在指定 `--fetch` 时下载本地缺失的输入，哈希不符时停止。GeoNames 等上游地址会换版，复现旧版需要保存原始快照。更换快照时应核查许可、字段、行政区和典型网段，再更新固定摘要、数据日期及回归测试。

本版索引含 77,031 个网络区间和 200,573 个地区区间，大小 6,999,841 字节。SHA-256 为 `3aeb0f65489e60796d677dae8969cf80ab3495dae413f272fc0449a0e3a45941`。

## 文件布局

所有整数均为大端。文件头为 `R6G1` 和三个 uint32，依次表示网络区间数、地区区间数和快照年月。随后两张表按起点排序，表内区间互不重叠。每条记录占 20 字节，依次为 IPv6 高 64 位的闭区间起点、终点和指向字典的 uint32 文件偏移。

网络字典存放 uint32 ASN、uint16 品牌编号和一个保留字节。地区字典存放以 0.01 度为单位的两个 int16 坐标、uint16 地域跨度和一个精度等级字节。等级 1 表示省级，2 表示国内城市级，3 表示只有中心坐标。两种字典记录末尾均为单字节长度和相应长度的 UTF-8 文本。
