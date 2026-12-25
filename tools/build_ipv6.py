"""Build the embedded offline IPv6 tables. Only Python 3.11+ stdlib is needed.

Pass the input directory, optionally with --fetch. No downloads happen when
building or running RDP6. Input files are pinned and intentionally not bundled.
See data/README.md for attribution, limitations and snapshot dates.
"""
import argparse
import collections
import csv
import gzip
import hashlib
import heapq
import math
import re
import socket
import struct
import urllib.request
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
XDB = ("https://media.githubusercontent.com/media/lionsoul2014/ip2region/"
       "6194a4c106f7f380e98d26a751079cd9994473ca/data/ip2region_v6.xdb")
DBIP = "https://download.db-ip.com/free/"
INPUTS = {
    "dbip-asn-lite-2026-12.csv.gz": (DBIP + "dbip-asn-lite-2026-12.csv.gz",
        "a376057e9bccfdce28dc9e64e9912a5a12d0bc56ef1989eddcbcb9056b940be1"),
    "dbip-city-lite-2026-12.csv.gz": (DBIP + "dbip-city-lite-2026-12.csv.gz",
        "2abbd3e236894e0ac2e4c618da9a9eb107409a9a672dc6cdb23537bb08882584"),
    "cities500.zip": ("https://download.geonames.org/export/dump/cities500.zip",
        "1c249916bb3d42258bf80d03ac6812a7727e0666e58f1260403fa36c5df6d0b7"),
    "cities.csv": ("https://raw.githubusercontent.com/modood/Administrative-divisions-of-China/"
        "c49d495b40ac73eb1a66f6eeae5f8fd10696f035/dist/cities.csv",
        "a9c818e8a5120189173668b40882ce8bf59a7ec2b057c49d7a724a04bec727f2"),
    "ipv6_source.txt": ("https://raw.githubusercontent.com/lionsoul2014/ip2region/"
        "6a53f6acfca7c3a5bdaa953cd1745fc7dc6b920f/data/ipv6_source.txt",
        "50148eba535b7d20a497c2cb84eba794257cdbad0351e9b744c13a5a2136bef3"),
    "xdb-names": (XDB, "9bf31e374e86234adf96c811d7b355dd02e2138cb319d94183c33fc2c74ee315",
                  "0-6585370"),
    "xdb-slice": (XDB, "95bb547626e28fb40559d70aa3412376955b9ae676c5494b671592bfc3cd3caa",
                  "68269745-72864096"),
}


def inputs(folder, fetch):
    folder.mkdir(parents=True, exist_ok=True)
    for name, (url, digest, *part) in INPUTS.items():
        path = folder / name
        if not path.exists() and fetch:
            headers = {"Range": "bytes=" + part[0]} if part else {}
            with urllib.request.urlopen(urllib.request.Request(url, headers=headers), timeout=120) as r:
                if part and r.status != 206:
                    raise ValueError("Range request failed")
                data = r.read(150 << 20)
                if hashlib.sha256(data).hexdigest() != digest:
                    raise ValueError(f"Snapshot changed: {name}. Review the new release first.")
                path.write_bytes(data)
        with path.open("rb") as f:
            if hashlib.file_digest(f, "sha256").hexdigest() != digest:
                raise ValueError("Unexpected input: " + name)


def distance(a, b):
    p, q = math.radians(a[0]), math.radians(b[0])
    h = math.sin((q-p)/2)**2 + math.cos(p)*math.cos(q)*math.sin(math.radians(a[1]-b[1])/2)**2
    return 12742 * math.asin(min(1, math.sqrt(h)))


def spread(points):
    # Round the 90th percentile of distinct settlement-pair distances outwards.
    pts = sorted(set(points))
    if len(pts) < 4:
        return 0
    values = sorted(distance(p, q) for i, p in enumerate(pts) for q in pts[:i])
    return 10 * math.ceil(values[math.ceil(len(values)*.90)-1] / 10)


# GeoNames admin1 codes, English province spelling and labels.
PROVINCES = """01 Anhui 安徽
02 Zhejiang 浙江
03 Jiangxi 江西
04 Jiangsu 江苏
05 Jilin 吉林
06 Qinghai 青海
07 Fujian 福建
08 Heilongjiang 黑龙江
09 Henan 河南
10 Hebei 河北
11 Hunan 湖南
12 Hubei 湖北
13 Xinjiang 新疆
14 Tibet 西藏
15 Gansu 甘肃
16 Guangxi 广西
18 Guizhou 贵州
19 Liaoning 辽宁
20 Inner_Mongolia 内蒙古
21 Ningxia 宁夏
22 Beijing 北京
23 Shanghai 上海
24 Shanxi 山西
25 Shandong 山东
26 Shaanxi 陕西
28 Tianjin 天津
29 Yunnan 云南
30 Guangdong 广东
31 Hainan 海南
32 Sichuan 四川
33 Chongqing 重庆"""
DIRECT = {"北京", "上海", "天津", "重庆"}
PLACES = {}
PROVINCE = {}
CITY = {}
BY_NAME = {}
BY_POINT = collections.defaultdict(list)


def add_place(key, label, point, radius, tier):
    # Latitude/longitude are coarse centroids in hundredths of a degree.
    PLACES[key] = (label, round(point[0]*100), round(point[1]*100), radius, tier)
    return key


def read_centers(folder):
    codes = {}
    for line in PROVINCES.splitlines():
        code, en, cn = line.split()
        codes[code] = cn
        for name in (en.replace("_", " "), cn, cn+"省", cn+"市"):
            PROVINCE[name] = cn
    with (folder / "cities.csv").open(encoding="utf8") as f:
        labels = {c: re.sub(r"市$", "", n) for c, n, _ in list(csv.reader(f))[1:]}
    groups = collections.defaultdict(list)
    admin_seats = collections.defaultdict(set)
    with zipfile.ZipFile(folder / "cities500.zip") as z, z.open("cities500.txt") as f:
        for raw in f:
            if b"\tCN\t" not in raw:
                continue
            r = raw.decode().rstrip("\n").split("\t")
            if r[8] != "CN" or r[10] not in codes:
                continue
            prov = codes[r[10]]
            if r[7] in ("PPLA3", "PPLA2", "PPLA", "PPLC"):
                admin_seats[prov].add((float(r[4]), float(r[5])))
            code = prov if prov in DIRECT else r[11]
            if prov not in DIRECT and (code not in labels or not code.isdigit() or len(code) != 4):
                continue
            if labels.get(code, "").startswith(("省直辖", "自治区直辖")):
                continue
            groups[prov, code].append((r[7], (float(r[4]), float(r[5])), int(r[14])))
    province_points = collections.defaultdict(list)
    for (prov, code), group in sorted(groups.items()):
        label = prov if prov in DIRECT else labels[code]
        seats = [xy for typ, xy, _ in group if typ in ("PPLA3", "PPLA2", "PPLA", "PPLC")]
        points = [xy for _, xy, _ in group]
        major = [(pop, xy) for typ, xy, pop in group if typ in ("PPLA2", "PPLA", "PPLC")]
        if major:
            center = max(major)[1]
        else:
            center = tuple(sorted(v)[len(v)//2] for v in zip(*(seats or points)))
        span = spread(seats if len(seats) >= 4 else points)
        if not span and prov not in DIRECT:
            continue
        key = add_place("c"+code, label, center, span, 2)
        province_points[prov].append(center)
        BY_POINT[prov].extend((xy, key) for xy in (seats or [center]))
        BY_NAME[prov, label] = key
        if prov in DIRECT:
            CITY[prov] = key
    for prov, points in province_points.items():
        if prov not in DIRECT:
            # Hainan has fewer than four sampled prefecture-level cities.
            # Include district and directly administered county seats instead.
            if len(points) < 4:
                points = sorted(admin_seats[prov])
            center = tuple(sum(v)/len(v) for v in zip(*points))
            if span := spread(points):
                CITY[prov] = add_place("p"+prov, prov, center, span, 1)
    if missing := set(codes.values()) - set(CITY):
        raise ValueError(f"Missing province-level geometry: {sorted(missing)}")


def get_prov(name):
    return PROVINCE.get(name) or next((p for p in CITY if name.startswith(p)), None)


def locate_cn(prov, name, point=None):
    if prov not in CITY or prov in DIRECT:
        return CITY.get(prov)
    if point is None:
        label = re.sub(r"市$", "", name)
        return BY_NAME.get((prov, label), CITY[prov])
    nearest, key = min((distance(point, xy), key) for xy, key in BY_POINT[prov])
    return key if nearest <= 65 else CITY[prov]

def ip64(ip):
    return int.from_bytes(socket.inet_pton(socket.AF_INET6, ip)[:8], "big")


def complete(first, last):
    # Never round a partial subnet outwards.
    a = int.from_bytes(socket.inet_pton(socket.AF_INET6, first), "big")
    b = int.from_bytes(socket.inet_pton(socket.AF_INET6, last), "big")
    return (a + (1 << 64) - 1) >> 64, ((b+1) >> 64) - 1


def label_bytes(name):
    name = "".join(ch for ch in name if ch.isprintable() and ch not in "<>\t\r\n")
    return name.strip()[:42].encode("utf-8")


def pack(text, part):
    return part + bytes([len(text)]) + text


def pack_site(site):
    label, lat, lon, width, tier = PLACES[site]
    return pack(label_bytes(label), struct.pack(">hhHB", lat, lon, width, tier))


CARRIERS = ("", "中国电信", "中国联通", "中国移动", "中国广电", "教育网", "科技网", "中华电信")
SHORT = {"电信": 1, "联通": 2, "移动": 3, "中国广电": 4, "中国教育网": 5,
         "中国教育科研网": 5, "中国科技网": 6, "中华电信": 7}


def carrier(asn, org):
    label = re.sub("[^a-z0-9]", "", org.lower())
    if asn in (4134, 4809) or "chinanet" in label or "chinatelecom" in label:
        return 1
    if asn in (4837, 9929) or "chinaunicom" in label or label.startswith("unicom"):
        return 2
    if asn in (9808, 58453) or "chinamobile" in label or "cmnet" in label:
        return 3
    if "chinabroadcastingnetwork" in label or "chinabroadnet" in label:
        return 4
    if asn in (4538, 23910) or "cernet" in label:
        return 5
    if asn == 7497 or "cstnet" in label:
        return 6
    if asn == 3462 or "chunghwa" in label:
        return 7
    return 0


def pack_net(asn, brand, org=""):
    if brand:
        org = CARRIERS[brand]
    else:
        org = re.sub(r"(?i)[ ,]*(company|inc|llc|co|ltd|limited|corp|corporation)[,. ]*$", "", org).strip()
        if len(org) > 21:
            org = org[:20].strip()+"…"
    return pack(label_bytes(org or f"AS{asn}"), struct.pack(">IHB", asn, brand, 0))


def networks(folder):
    with gzip.open(folder / "dbip-asn-lite-2026-12.csv.gz", "rt", encoding="utf8") as f:
        for first, last, code, org in csv.reader(f):
            if ":" not in first or not code.isdigit() or int(code) == 0:
                continue
            lo, hi = complete(first, last)
            if lo <= hi:
                asn = int(code)
                yield lo, hi, 3, pack_net(asn, carrier(asn, org), org)


def ip2region(folder, brands):
    # Historical /48 records complement the more aggressively merged recent snapshot.
    dictionary = (folder / "xdb-names").read_bytes()
    blob = (folder / "xdb-slice").read_bytes()
    for start, end, length, off in struct.iter_unpack("<16s16sHI", blob):
        if start[:2].hex() not in ("2408", "2409", "240e") or start[:3].hex() == "240940":
            continue
        country, province, city, _ = dictionary[off:off+length].decode().split("|")
        if country != "中国" or start[8:] != bytes(8) or end[8:] != bytes([255])*8:
            continue
        lo, hi = int.from_bytes(start[:8]), int.from_bytes(end[:8])
        yield lo, hi, get_prov(province), city, None, 1
    with (folder / "ipv6_source.txt").open("rb") as f:
        for line in f:
            if b"|" + "中国".encode() + b"|" not in line:
                continue
            first, last, _, province, city, org, _ = line.decode().rstrip().split("|")
            lo, hi = complete(first, last)
            if lo > hi:
                continue
            if org in SHORT:
                brands.append((lo, hi, 1, pack_net(0, SHORT[org])))
            yield lo, hi, get_prov(province), city, None, 3


def locations(folder, world):
    with gzip.open(folder / "dbip-city-lite-2026-12.csv.gz", "rb") as f:
        for line in f:
            if line[:1] not in (b"2", b"3"):
                continue
            first, last, _, cc, _ = line.split(b",", 4)
            if b":" not in first or cc == b"ZZ":
                continue
            first, last = first.decode(), last.decode()
            lo = ip64(first)
            hi = ip64(last)
            # Keep all mainland, HK, MO and TW records. Outside this region
            # only store rows covering at least a /36, without filling gaps.
            if cc not in (b"CN", b"TW", b"HK", b"MO") and hi-lo+1 < 1 << 28:
                continue
            lo, hi = complete(first, last)
            if lo > hi:
                continue
            _, _, _, cc, province, city, lat, lon = next(csv.reader([line.decode()]))
            if not lat or not lon or not city:
                continue
            point = float(lat), float(lon)
            if point == (0, 0) or (cc == "CH" and city == "Murten/Morat"):
                continue
            if cc == "CN":
                yield lo, hi, get_prov(province), city, point, 2
            else:
                if cc in ("HK", "MO"):
                    city = {"HK": "香港", "MO": "澳门"}[cc]
                else:
                    city = cc + "·" + city.split(" (")[0]
                # No district sampling outside mainland China. Use centroids only.
                key = add_place(("w", city, *point), city, point, 0, 3)
                world.append((lo, hi, 1, key))


def routes(folder):
    nets, result = list(networks(folder)), []
    evidence = collections.defaultdict(dict)
    # Ignore known coarse registration defaults within the three consumer pools.
    # Fine-grained, non-default subnets vote for a coarse regional fallback.
    pools = {0x240e03, 0x240e04, 0x240e09, 0x240e0b, 0x240882, 0x240884,
             0x240989, 0x24098a, 0x24098b, 0x24098c, 0x24098d}
    labels = []
    raw = list(ip2region(folder, labels)) + list(locations(folder, result))
    # Do not let a foreign registry default fill an unmapped household pool.
    result = [row for row in result
              if not any(row[0] >> 40 <= x <= row[1] >> 40 for x in pools)]
    # Prefer the ASN for each end, but retain explicit brand information
    # for residential networks whose organization text has no usable name.
    regions = flatten(labels)
    cursor = 0
    enriched = []
    for lo, hi, _, payload in sorted(nets):
        if lo >> 40 not in pools or payload[4:6] != bytes(2):
            continue
        while cursor < len(regions) and regions[cursor][1] < lo:
            cursor += 1
        for i in range(cursor, len(regions)):
            start, end, brand = regions[i]
            if start > hi:
                break
            if brand[4:6] in (b"\x00\x01", b"\x00\x02", b"\x00\x03"):
                enriched.append((max(lo, start), min(hi, end), 4, payload[:4]+brand[4:]))
    nets += enriched + labels
    for lo, hi, prov, name, point, src in raw:
        if not prov:
            continue
        key = locate_cn(prov, name, point)
        if not key:
            continue
        pool = lo >> 40
        size = hi-lo+1
        # Reject overbroad registrations even when they *start* before
        # a residential pool (e.g. 240e:87c:: through 240e:980::).
        if size > (1 << 34) and any(pool <= x <= hi >> 40 for x in pools):
            continue
        if pool in pools:
            if pool >> 8 in (0x240e, 0x2408) and prov == "北京":
                # Beijing may be the network HQ for addresses in many provinces.
                if lo >> 34 not in (0x240e0304 >> 2, 0x24088204 >> 2, 0x24088404 >> 2):
                    continue
            if pool >> 8 == 0x2409 and PLACES[key][0] == "广州" and size > 1 << 24:
                continue
            if size <= 1 << 32:
                for prefix in (30, 32, 36, 40):
                    shift = 64-prefix
                    if lo >> shift == hi >> shift:
                        evidence[prefix, lo >> shift][lo >> 16] = prov, key
        if size > (1 << 28) and prov not in DIRECT:
            key = CITY[prov]
        score = 200 - size.bit_length()*3 + src
        if PLACES[key][4] == 1:
            score = 50 + score//8
        result.append((lo, hi, score, key))
    for (prefix, group), votes in sorted(evidence.items()):
        prov, n = collections.Counter(p for p, _ in votes.values()).most_common(1)[0]
        if n < 2 or n < .8*len(votes):
            continue
        top, count = collections.Counter(k for p, k in votes.values() if p == prov).most_common(1)[0]
        key = CITY[prov]
        # Sparse records cannot justify a city-level inference.
        if prefix >= 32 and count >= (5 if prefix == 32 else 3) and count >= .85*len(votes):
            key = top
        start = group << (64-prefix)
        score = prefix + (40 if PLACES[key][4] == 2 else 0)
        result.append((start, start+(1 << (64-prefix))-1, score, key))
    return nets, result

def flatten(rows):
    # Sweep interval endpoints; prefer narrower, more credible evidence.
    ordered = sorted(rows, key=lambda r: r[0])
    pending = []
    prev = 0
    pos = 0
    out = []
    for x in sorted({boundary for lo, hi, _, _ in rows for boundary in (lo, hi+1)}):
        if pending:
            value = ordered[pending[0][2]][3]
            if out and out[-1][1] == prev-1 and out[-1][2] == value:
                out[-1] = out[-1][0], x-1, value
            else:
                out.append((prev, x-1, value))
        while pos < len(ordered) and ordered[pos][0] == x:
            _, hi, score, _ = ordered[pos]
            heapq.heappush(pending, (-score, hi-x, pos))
            pos += 1
        while pending and ordered[pending[0][2]][1] < x:
            heapq.heappop(pending)
        prev = x
    return out


def emit(nets, sites):
    nets, sites = flatten(nets), flatten(sites)
    output = bytearray(struct.pack(">4sIII", b"R6G1", len(nets), len(sites), 202612))
    base = len(output) + (len(nets)+len(sites))*20
    index = {}
    dictionary = bytearray()
    for items, encode in ((nets, bytes), (sites, pack_site)):
        last = -1
        for lo, hi, key in items:
            if not last < lo <= hi:
                raise ValueError("Overlapping ranges")
            last = hi
            value = encode(key)
            if value not in index:
                index[value] = base + len(dictionary)
                dictionary.extend(value)
            output.extend(struct.pack(">QQI", lo, hi, index[value]))
    output.extend(dictionary)
    print(len(nets), "networks,", len(sites), "locations,", len(output), "bytes")
    print("SHA256", hashlib.sha256(output).hexdigest())
    return output


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    parser.add_argument("--fetch", action="store_true")
    parser.add_argument("--output", type=Path, default=ROOT/"data"/"ipv6.bin")
    args = parser.parse_args()
    inputs(args.folder, args.fetch)
    read_centers(args.folder)
    data = emit(*routes(args.folder))
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_bytes(data)


if __name__ == "__main__":
    main()
