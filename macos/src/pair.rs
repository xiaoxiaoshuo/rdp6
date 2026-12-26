//! RDP6/1 invitations. The 59 bytes are encoded identically to pair.go.
use anyhow::{Context, Result, ensure};
use base64::{Engine, engine::general_purpose::URL_SAFE_NO_PAD};
use rcgen::{CertificateParams, KeyPair, PKCS_ED25519};
use ring::digest::{SHA256, digest};
use std::{
    net::{Ipv6Addr, SocketAddrV6, UdpSocket},
    time::{SystemTime, UNIX_EPOCH},
};
use time::{Duration, OffsetDateTime};

pub const UDP_ALPN: &[u8] = b"rdp6-direct/2";
pub const ALPN: &[u8] = b"rdp6-direct/1";
pub const PROBE: &[u8] = b"\0RDP6/1/PUNCH";
const VALIDITY: u32 = 900;

pub fn now() -> u32 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs() as u32
}
pub fn global(ip: Ipv6Addr) -> bool {
    let [a, b, c, ..] = ip.segments();
    a >> 13 == 1
        && a != 0x2002
        && !(a == 0x3fff && b < 4096)
        && !(a == 0x2001
            && (b == 0 || b == 0xdb8 || (b == 2 && c == 0) || (0x10..0x30).contains(&b)))
}

#[derive(Clone, Debug, PartialEq)]
pub struct Card {
    pub side: u8,
    pub addr: SocketAddrV6,
    pub until: u32,
    pub public: [u8; 32],
}
pub struct Invitation {
    pub card: Card,
    pub socket: UdpSocket,
    pub key: KeyPair,
    pub der: Vec<u8>,
}

impl Card {
    pub fn code(&self) -> String {
        let mut b = [0u8; 59];
        b[0] = self.side;
        b[1..17].copy_from_slice(&self.addr.ip().octets());
        b[17..19].copy_from_slice(&self.addr.port().to_be_bytes());
        b[19..23].copy_from_slice(&self.until.to_be_bytes());
        b[23..55].copy_from_slice(&self.public);
        let crc = crc32fast::hash(&b[..55]);
        b[55..].copy_from_slice(&crc.to_be_bytes());
        format!("R6-{}", URL_SAFE_NO_PAD.encode(b))
    }

    pub fn host(&self, text: &str) -> Result<Card> {
        ensure!(text.len() <= 512, "请只粘贴 Windows 被控端的连接码");
        let code: String = text.chars().filter(|c| !c.is_whitespace()).collect();
        let short = "请粘贴完整的 R6- 连接码";
        let raw = URL_SAFE_NO_PAD
            .decode(code.strip_prefix("R6-").context(short)?)
            .context(short)?;
        ensure!(
            raw.len() == 59 && crc32fast::hash(&raw[..55]).to_be_bytes() == raw[55..],
            "连接码不完整或已损坏，请重新复制"
        );
        let host = Card {
            side: raw[0],
            addr: SocketAddrV6::new(
                Ipv6Addr::from(<[u8; 16]>::try_from(&raw[1..17])?),
                u16::from_be_bytes(raw[17..19].try_into()?),
                0,
                0,
            ),
            until: u32::from_be_bytes(raw[19..23].try_into()?),
            public: raw[23..55].try_into()?,
        };
        ensure!(
            host.public != self.public && host.addr != self.addr,
            "这是本机的连接码，请使用对方的码"
        );
        ensure!(
            host.side == b'H' && self.side == b'C',
            "请让 Windows 端选择「被控端」"
        );
        ensure!(
            host.public != [0; 32] && host.addr.port() >= 1024,
            "连接码中的公钥或端口无效"
        );
        let t = now();
        ensure!(
            host.until.min(self.until) > t,
            "连接码已过期，请两端重新生成并交换"
        );
        ensure!(
            host.until <= t + VALIDITY + 180,
            "请先同步两台电脑的系统时间"
        );
        if self.addr.ip().is_loopback() {
            ensure!(host.addr.ip().is_loopback(), "自检只允许本机回环");
        } else {
            ensure!(global(*host.addr.ip()), "对方连接码缺少可用的公网 IPv6");
        }
        Ok(host)
    }

    pub fn digits(&self, host: &Card) -> String {
        let hash = digest(
            &SHA256,
            format!("{}{}", host.code(), self.code()).as_bytes(),
        );
        let h = hash.as_ref();
        let part = |b: &[u8]| u32::from_be_bytes([b[0], b[1], b[2], b[3]]) % 10000;
        format!("{:04} {:04}", part(&h[..4]), part(&h[4..8]))
    }
}
impl Invitation {
    pub fn new(ip: Ipv6Addr, ifindex: Option<u32>) -> Result<Self> {
        ensure!(global(ip) || ip.is_loopback(), "请选择可用的公网 IPv6 地址");
        let socket = UdpSocket::bind((ip, 0)).context("无法绑定该地址，请刷新网卡")?;
        bind_adapter(&socket, ifindex)?;
        socket.set_nonblocking(true)?;
        let addr = SocketAddrV6::new(ip, socket.local_addr()?.port(), 0, 0);
        let key = KeyPair::generate_for(&PKCS_ED25519)?;
        let mut params = CertificateParams::default();
        let time = OffsetDateTime::now_utc();
        params.not_before = time - Duration::minutes(5);
        params.not_after = time + Duration::minutes(16);
        params.distinguished_name = rcgen::DistinguishedName::new();
        params
            .distinguished_name
            .push(rcgen::DnType::CommonName, "RDP6 Mac temporary identity");
        let der = params.self_signed(&key)?.der().to_vec();
        let card = Card {
            side: b'C',
            addr,
            until: now() + VALIDITY,
            public: key.public_key_raw().try_into()?,
        };
        Ok(Self {
            card,
            key,
            der,
            socket,
        })
    }
}

#[cfg(target_os = "macos")]
fn bind_adapter(sock: &UdpSocket, index: Option<u32>) -> Result<()> {
    use std::os::fd::AsRawFd;
    if let Some(i) = index.filter(|i| *i != 0) {
        // SAFETY: Darwin IPV6_BOUND_IF reads a u_int for the duration of this call.
        let result = unsafe {
            libc::setsockopt(
                sock.as_raw_fd(),
                libc::IPPROTO_IPV6,
                libc::IPV6_BOUND_IF,
                (&i as *const u32).cast(),
                std::mem::size_of_val(&i) as libc::socklen_t,
            )
        };
        if result != 0 {
            return Err(std::io::Error::last_os_error()).context("无法绑定所选网卡，请刷新网络");
        }
    }
    Ok(())
}
#[cfg(not(target_os = "macos"))]
fn bind_adapter(_sock: &UdpSocket, _index: Option<u32>) -> Result<()> {
    Ok(())
}

#[cfg(target_os = "macos")]
pub struct Adapter {
    pub label: String,
    pub ip: Ipv6Addr,
    pub id: Option<u32>,
}
#[cfg(target_os = "macos")]
pub fn adapters() -> Result<Vec<Adapter>> {
    use std::net::IpAddr;
    let mut out = Vec::new();
    for a in get_if_addrs::get_if_addrs()? {
        if a.oper_status == get_if_addrs::IfOperStatus::Down {
            continue;
        }
        if let IpAddr::V6(ip) = a.ip() {
            if global(ip) && UdpSocket::bind((ip, 0)).is_ok() {
                out.push(Adapter {
                    label: format!("{}     {}", a.name, ip),
                    ip,
                    id: a.index,
                });
            }
        }
    }
    out.sort_by_key(|a| !a.label.starts_with("en"));
    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn two_cards() -> (Card, Card) {
        let local = Invitation::new(Ipv6Addr::LOCALHOST, None).unwrap();
        let mut other = Invitation::new(Ipv6Addr::LOCALHOST, None).unwrap().card;
        other.side = b'H';
        (local.card, other)
    }

    #[test]
    fn invitation_round_trip_and_corruption() {
        let (me, host) = two_cards();
        let code = host.code();
        assert_eq!(code.len(), 82);
        let pasted = format!("  {}\n {} \r\n", &code[..32], &code[32..]);
        assert_eq!(me.host(&pasted).unwrap(), host);
        assert_eq!(me.digits(&host).len(), 9);
        let mut corrupt = code.clone().into_bytes();
        corrupt[40] = if corrupt[40] == b'X' { b'Y' } else { b'X' };
        for s in [
            me.code(),
            code[3..].into(),
            code[..77].into(),
            String::from_utf8(corrupt).unwrap(),
            " ".repeat(513),
            String::new(),
        ] {
            assert!(me.host(&s).is_err());
        }
    }

    #[test]
    fn invalid_peers_are_rejected() {
        let (me, host) = two_cards();
        for bad in [
            Card {
                side: b'C',
                ..host.clone()
            },
            Card {
                public: [0; 32],
                ..host.clone()
            },
            Card {
                public: me.public,
                ..host.clone()
            },
            Card {
                addr: me.addr,
                ..host.clone()
            },
            Card {
                addr: "[::1]:80".parse().unwrap(),
                ..host.clone()
            },
            Card {
                addr: "[240e::2]:59988".parse().unwrap(),
                ..host.clone()
            },
            Card {
                until: now() - 1,
                ..host.clone()
            },
            Card {
                until: now() + 1900,
                ..host.clone()
            },
        ] {
            assert!(me.host(&bad.code()).is_err());
        }
        let public = Card {
            addr: "[2408::1]:59987".parse().unwrap(),
            ..me
        };
        assert!(public.host(&host.code()).is_err());
        assert!(
            public
                .host(
                    &Card {
                        addr: "[240e::2]:59988".parse().unwrap(),
                        ..host
                    }
                    .code()
                )
                .is_ok()
        );
    }

    #[test]
    fn address_filter_follows_windows_v1() {
        for address in [
            "::",
            "::1",
            "fe80::1",
            "fd00::1",
            "::ffff:127.0.0.1",
            "ff02::1",
            "2002::1",
            "2001::1",
            "2001:db8::1",
            "2001:2::1",
            "2001:1f::1",
            "2001:20::1",
            "3fff:fff::1",
        ] {
            assert!(!global(address.parse().unwrap()), "{address}");
        }
        for address in ["2408::1", "240e::1", "2409::1", "2001:4860::1"] {
            assert!(global(address.parse().unwrap()), "{address}");
        }
    }
}
