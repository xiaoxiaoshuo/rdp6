"""Check the Intel binary, minimum system, dependencies and packaged permissions."""
import hashlib
import plistlib
import stat
import struct
import sys
from pathlib import Path, PurePosixPath
from zipfile import ZipFile


def require(ok, message):
    if not ok:
        raise ValueError(message)


def binary(data):
    magic, cpu, _, kind, n, size = struct.unpack_from("<6I", data)
    require((magic, cpu, kind) == (0xFEEDFACF, 0x01000007, 2), "Expected an Intel x86_64 Mach-O executable")
    start = 32
    minimum = None
    libs = []
    for _ in range(n):
        cmd, length = struct.unpack_from("<II", data, start)
        require(length >= 8 and start + length <= 32 + size, "Bad Mach-O load command")
        if cmd == 0x32:  # LC_BUILD_VERSION
            platform, minimum = struct.unpack_from("<II", data, start + 8)
            require(platform == 1, "Expected macOS")
        if cmd == 0x24:  # LC_VERSION_MIN_MACOSX
            minimum = struct.unpack_from("<I", data, start + 8)[0]
        if cmd in {0xC, 0x80000018, 0x8000001F, 0x80000023}:
            pos = struct.unpack_from("<I", data, start + 8)[0]
            lib = data[start + pos:start + length].split(b"\0")[0].decode()
            require(lib.startswith(("/System/Library/Frameworks/", "/usr/lib/")), f"Non-system library {lib}")
            libs.append(lib)
        start += length
    require(minimum == 0xA0F00, f"Expected 10.15, found {minimum!r}")
    require(any("/AppKit.framework/" in path for path in libs), "Missing AppKit")
    print("Mach-O x86_64, macOS 10.15, system dependencies:", ", ".join(libs))
    print("RDP6 SHA256", hashlib.sha256(data).hexdigest())


def bundle(archive):
    prefix = "RDP6.app/Contents/"
    exe = prefix + "MacOS/RDP6"
    with ZipFile(archive) as package:
        require(package.testzip() is None, "Corrupt archive")
        names = package.namelist()
        require(len(names) == len(set(names)), "Duplicate entries")
        for info in package.infolist():
            name = PurePosixPath(info.filename)
            require(not name.is_absolute() and ".." not in name.parts and "\\" not in str(name), "Unsafe path")
            require(not stat.S_ISLNK(info.external_attr >> 16), "Unexpected symbolic link")
        plist = plistlib.loads(package.read(prefix + "Info.plist"))
        for k, v in {"LSMinimumSystemVersion": "10.15", "CFBundlePackageType": "APPL",
                     "CFBundleShortVersionString": "1.3.0", "CFBundleVersion": "130", "CFBundleExecutable": "RDP6",
                     "CFBundleIdentifier": "io.github.xiaoxiaoshuo.rdp6"}.items():
            require(plist.get(k) == v, f"Unexpected {k}")
        icon = package.read(prefix + "Resources/" + plist["CFBundleIconFile"])
        require(icon[:4] == b"icns" and len(icon) == int.from_bytes(icon[4:8], "big"), "Bad icon")
        require(package.getinfo(exe).external_attr >> 16 & 0o111, "Missing executable mode")
        require("README-zh.txt" in names and "THIRD-PARTY-NOTICES.txt" in names, "Missing instructions or licenses")
        notices = package.read("THIRD-PARTY-NOTICES.txt")
        require(package.read(prefix + "Resources/THIRD-PARTY-NOTICES.txt") == notices, "Missing in-app notices")
        require(b"IP Geolocation by DB-IP" in notices and b"GeoNames" in notices, "Missing network data credits")
        binary(package.read(exe))
    print("ZIP SHA256", hashlib.sha256(archive.read_bytes()).hexdigest())


if __name__ == "__main__":
    path = Path(sys.argv[1])
    if path.suffix == ".zip":
        bundle(path)
    else:
        binary(path.read_bytes())
