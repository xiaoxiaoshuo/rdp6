//! The Mac only controls a Windows host. Mirror udp.go's R6U1 format and
//! never forward a reply unless a local client opened that flow first.
use crate::pair::UDP_ALPN;
use quinn::{Connection, crypto::rustls::HandshakeData};
use std::net::Ipv4Addr;
use std::{
    collections::{BTreeSet, HashMap},
    net::SocketAddr,
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};
use tokio::net::{TcpListener, UdpSocket};

const HEADER: usize = 24;
const CHUNK: usize = 1136;
pub(crate) const LIMIT: usize = 4096;
const MAX_FLOWS: usize = 8;
const MAX_PARTIAL: usize = 64;
const TTL: Duration = Duration::from_millis(500);
const WAIT: Duration = Duration::from_secs(8);
const QUIET: Duration = Duration::from_secs(15);

pub(crate) fn tcp_only() -> bool {
    std::env::var("RDP6_TCP_ONLY").as_deref() == Ok("1")
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
struct Key {
    stream: u64,
    flow: u32,
}
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
struct Id {
    key: Key,
    seq: u32,
}
struct Part<'a> {
    id: Id,
    size: usize,
    index: usize,
    data: &'a [u8],
}
impl<'a> Part<'a> {
    fn parse(b: &'a [u8]) -> Option<Self> {
        if b.len() <= HEADER || b.len() > HEADER + CHUNK || &b[..4] != b"R6U1" || b[23] != b'H' {
            return None;
        }
        let stream = u64::from_be_bytes(b[4..12].try_into().ok()?);
        let flow = u32::from_be_bytes(b[12..16].try_into().ok()?);
        let seq = u32::from_be_bytes(b[16..20].try_into().ok()?);
        let size = usize::from(u16::from_be_bytes([b[20], b[21]]));
        let index = usize::from(b[22]);
        if stream == 0
            || flow == 0
            || seq == 0
            || size > LIMIT
            || index * CHUNK >= size
            || b.len() - HEADER != CHUNK.min(size - index * CHUNK)
        {
            return None;
        }
        Some(Self {
            id: Id {
                key: Key { stream, flow },
                seq,
            },
            size,
            index,
            data: &b[HEADER..],
        })
    }
}

fn frame(id: Id, data: &[u8], index: usize) -> Vec<u8> {
    let offset = index * CHUNK;
    let chunk = &data[offset..data.len().min(offset + CHUNK)];
    let mut b = Vec::with_capacity(HEADER + chunk.len());
    b.extend_from_slice(b"R6U1");
    b.extend_from_slice(&id.key.stream.to_be_bytes());
    b.extend_from_slice(&id.key.flow.to_be_bytes());
    b.extend_from_slice(&id.seq.to_be_bytes());
    b.extend_from_slice(&(data.len() as u16).to_be_bytes());
    b.extend_from_slice(&[index as u8, b'C']);
    b.extend_from_slice(chunk);
    b
}

struct Pending {
    at: Instant,
    buf: Vec<u8>,
    mask: u8,
}
#[derive(Default)]
struct Assembly(HashMap<Id, Pending>);
impl Assembly {
    fn expire(&mut self, now: Instant) -> u64 {
        let n = self.0.len();
        self.0
            .retain(|_, v| now.saturating_duration_since(v.at) < TTL);
        (n - self.0.len()) as u64
    }
    fn accept(&mut self, p: Part<'_>, now: Instant) -> (Option<Vec<u8>>, u64) {
        if p.size <= CHUNK {
            return (Some(p.data.to_vec()), 0);
        }
        let drops = self.expire(now);
        if self.0.len() >= MAX_PARTIAL && !self.0.contains_key(&p.id) {
            return (None, drops + 1);
        }
        let v = self.0.entry(p.id).or_insert_with(|| Pending {
            at: now,
            buf: vec![0; p.size],
            mask: 0,
        });
        if v.buf.len() != p.size {
            return (None, drops + 1);
        }
        let bit = 1 << p.index;
        if v.mask & bit == 0 {
            let off = p.index * CHUNK;
            v.buf[off..off + p.data.len()].copy_from_slice(p.data);
            v.mask |= bit;
        }
        if v.mask != (1 << p.size.div_ceil(CHUNK)) - 1 {
            return (None, drops);
        }
        (self.0.remove(&p.id).map(|v| v.buf), drops)
    }
}

#[derive(Debug, Clone, Copy, Default)]
pub struct Stats {
    pub mode: &'static str,
    pub sent: u64,
    pub received: u64,
    pub dropped: u64,
}
impl Stats {
    pub fn summary(&self) -> String {
        format!(
            "桌面传输  {}  |  UDP 发 {} 包  收 {} 包  本端丢弃 {} 次",
            self.mode, self.sent, self.received, self.dropped
        )
    }
}

struct Flow {
    addr: SocketAddr,
    tx: Instant,
    rx: Instant,
    sent: u64,
    received: u64,
}
#[derive(Default)]
pub(crate) struct Client {
    disabled: Option<&'static str>,
    streams: BTreeSet<u64>,
    flows: HashMap<Key, Flow>,
    assembly: Assembly,
    seq: u32,
    next: u32,
    since: Option<Instant>,
    first: Option<Instant>,
    stats: Stats,
}

pub(crate) type Shared = Arc<Mutex<Client>>;

// Drop on normal close, timeout and task cancellation alike. No lock spans
// an await. One accepted TCP stream is a prerequisite for every local flow.
pub(crate) struct Lease(Shared, u64);
impl Drop for Lease {
    fn drop(&mut self) {
        let mut client = self.0.lock().unwrap();
        client.streams.remove(&self.1);
        client.flows.retain(|k, _| k.stream != self.1);
        client.assembly.0.retain(|id, _| id.key.stream != self.1);
    }
}

pub(crate) fn begin(client: &Shared, stream: u64) -> Lease {
    let mut v = client.lock().unwrap();
    if stream != 0 && v.disabled.is_none() {
        if v.streams.is_empty() {
            v.since = Some(Instant::now());
            v.first = None;
            v.stats = Stats::default();
        }
        v.streams.insert(stream);
    }
    Lease(client.clone(), stream)
}

pub(crate) async fn bind(
    conn: &Connection,
) -> std::io::Result<(TcpListener, Shared, Option<UdpSocket>)> {
    let mut listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await?;
    let mut client = Client::default();
    let mut socket = None;
    let negotiated = conn
        .handshake_data()
        .and_then(|v| v.downcast::<HandshakeData>().ok())
        .is_some_and(|h| h.protocol.as_deref() == Some(UDP_ALPN));
    if tcp_only() {
        client.disabled = Some("TCP · 已关闭 RDP-UDP");
    } else if !negotiated || conn.max_datagram_size().unwrap_or(0) < HEADER + CHUNK {
        client.disabled = Some("TCP · 未协商 UDP 转发");
    } else {
        // macOS may choose a TCP port already in use for UDP. Try another
        // pair, always retaining a usable TCP listener as the fallback.
        for attempt in 0..3 {
            if attempt != 0 {
                let Ok(next) = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await else {
                    break;
                };
                listener = next;
            }
            if let Ok(s) = UdpSocket::bind(listener.local_addr()?).await {
                socket = Some(s);
                break;
            }
        }
        if socket.is_none() {
            client.disabled = Some("TCP · UDP 入口不可用")
        }
    }
    Ok((listener, Arc::new(Mutex::new(client)), socket))
}

impl Client {
    fn source(&mut self, src: SocketAddr, now: Instant) -> Option<Key> {
        if !src.ip().is_loopback() || !src.is_ipv4() || src.port() == 0 {
            return None;
        }
        if let Some((&k, _)) = self.flows.iter().find(|(_, f)| f.addr == src) {
            return Some(k);
        }
        let stream = *self.streams.last()?;
        if self.flows.len() >= MAX_FLOWS {
            let stale = self
                .flows
                .iter()
                .find(|(_, f)| {
                    now.saturating_duration_since(f.tx.max(f.rx)) > Duration::from_secs(30)
                })
                .map(|(k, _)| *k)?;
            self.flows.remove(&stale);
            self.assembly.0.retain(|id, _| id.key != stale);
        }
        self.next = self.next.wrapping_add(1).max(1);
        let key = Key {
            stream,
            flow: self.next,
        };
        self.flows.insert(
            key,
            Flow {
                addr: src,
                tx: now,
                rx: now,
                sent: 0,
                received: 0,
            },
        );
        Some(key)
    }

    pub(crate) fn send(&mut self, conn: &Connection, src: SocketAddr, data: &[u8]) {
        if self.streams.is_empty() || self.disabled.is_some() {
            return;
        }
        let now = Instant::now();
        // Quinn's nonblocking send can evict older datagrams. Leave space
        // for the whole packet and the next diagnostic report, or drop it.
        if data.is_empty()
            || data.len() > LIMIT
            || conn.datagram_send_buffer_space()
                < data.len() + HEADER * data.len().div_ceil(CHUNK) + 64
        {
            self.stats.dropped += 1;
            return;
        }
        let Some(key) = self.source(src, now) else {
            self.stats.dropped += 1;
            return;
        };
        self.first.get_or_insert(now);
        self.seq = self.seq.wrapping_add(1).max(1);
        let id = Id { key, seq: self.seq };
        for i in 0..data.len().div_ceil(CHUNK) {
            if conn.send_datagram(frame(id, data, i).into()).is_err() {
                self.stats.dropped += 1;
                return;
            }
        }
        let flow = self.flows.get_mut(&key).unwrap();
        flow.tx = now;
        flow.sent += 1;
        self.stats.sent += 1;
    }

    fn decode(&mut self, b: &[u8]) -> Option<(Key, SocketAddr, Vec<u8>)> {
        let part = Part::parse(b)?;
        let key = part.id.key;
        let addr = self.flows.get(&key)?.addr;
        let (payload, drops) = self.assembly.accept(part, Instant::now());
        self.stats.dropped += drops;
        Some((key, addr, payload?))
    }

    pub(crate) fn fail(&mut self) {
        self.disabled = Some("TCP · UDP 入口不可用");
        self.flows.clear();
        self.assembly.0.clear();
    }

    pub(crate) fn snapshot(&mut self, now: Instant) -> Stats {
        self.stats.dropped += self.assembly.expire(now);
        let mut s = self.stats;
        s.mode = if let Some(reason) = self.disabled {
            reason
        } else if self.streams.is_empty() {
            "TCP · 等待桌面"
        } else if let Some(first) = self.first {
            let mut mode = if now.saturating_duration_since(first) >= WAIT {
                "TCP · UDP 未确认"
            } else {
                "TCP · UDP 探测中"
            };
            for f in self.flows.values() {
                if f.sent >= 2 && f.received >= 2 {
                    mode = "TCP · UDP 已静默";
                    if now.saturating_duration_since(f.tx.min(f.rx)) < QUIET {
                        mode = "TCP + UDP · 双向收发";
                        break;
                    }
                }
            }
            mode
        } else if self
            .since
            .is_some_and(|t| now.saturating_duration_since(t) >= WAIT)
        {
            "TCP · 未检测到 RDP-UDP"
        } else {
            "TCP · 等待 RDP-UDP"
        };
        s
    }
}

pub(crate) async fn receive(client: &Shared, socket: &UdpSocket, b: &[u8]) {
    let decoded = client.lock().unwrap().decode(b);
    let Some((key, addr, data)) = decoded else {
        return;
    };
    let sent = tokio::time::timeout(Duration::from_millis(10), socket.send_to(&data, addr)).await;
    let mut c = client.lock().unwrap();
    if let Some(f) = c.flows.get_mut(&key) {
        if matches!(sent,Ok(Ok(n)) if n==data.len()) {
            f.rx = Instant::now();
            f.received += 1;
            c.stats.received += 1;
        } else {
            c.stats.dropped += 1
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const ID: Id = Id {
        key: Key {
            stream: 0x0102030405060708,
            flow: 0x11223344,
        },
        seq: 0x55667788,
    };

    fn reply(id: Id, data: &[u8], index: usize) -> Vec<u8> {
        let mut b = frame(id, data, index);
        b[23] = b'H';
        b
    }

    #[test]
    fn wire_compatible_with_go_and_strict_lengths() {
        let b = frame(ID, &[0xde, 0xad], 0);
        assert_eq!(
            b,
            [
                0x52, 0x36, 0x55, 0x31, 1, 2, 3, 4, 5, 6, 7, 8, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66,
                0x77, 0x88, 0, 2, 0, b'C', 0xde, 0xad
            ]
        );
        assert!(Part::parse(&b).is_none());
        let valid = reply(ID, &[0xde, 0xad], 0);
        let p = Part::parse(&valid).unwrap();
        assert_eq!(p.id, ID);
        assert_eq!(p.data, &[0xde, 0xad]);
        for i in 0..valid.len() {
            assert!(Part::parse(&valid[..i]).is_none());
        }
        for range in [0..4, 4..12, 12..16, 16..20, 20..22, 23..24] {
            let mut invalid = valid.clone();
            invalid[range].fill(0);
            assert!(Part::parse(&invalid).is_none());
        }
        for (i, v) in [(22, 1), (22, 255), (20, 0x11), (21, 3)] {
            let mut invalid = valid.clone();
            invalid[i] = v;
            assert!(Part::parse(&invalid).is_none());
        }
    }

    #[test]
    fn reassembly_is_atomic_bounded_and_expires() {
        let mut a = Assembly::default();
        let now = Instant::now();
        for size in [1usize, 1132, 1136, 1137, 1232, 1400, 2272, 2273, 3408, 4096] {
            let data: Vec<_> = (0..size).map(|n| (n * 11 + size) as u8).collect();
            for i in (0..size.div_ceil(CHUNK)).rev() {
                let b = reply(ID, &data, i);
                assert!(b.len() <= 1160);
                let (out, drops) = a.accept(Part::parse(&b).unwrap(), now);
                assert_eq!(drops, 0);
                if i == 0 {
                    assert_eq!(out.as_deref(), Some(data.as_slice()));
                    assert!(a.0.is_empty());
                } else {
                    assert!(out.is_none());
                    assert_eq!(a.accept(Part::parse(&b).unwrap(), now), (None, 0));
                }
            }
        }
        for seq in 1..=MAX_PARTIAL + 1 {
            let b = reply(
                Id {
                    seq: seq as u32,
                    ..ID
                },
                &[1; 1232],
                1,
            );
            let expected = u64::from(seq > MAX_PARTIAL);
            assert_eq!(a.accept(Part::parse(&b).unwrap(), now), (None, expected));
        }
        assert_eq!(a.0.len(), MAX_PARTIAL);
        let b = reply(Id { seq: 1, ..ID }, &[1; 1232], 0);
        assert_eq!(
            a.accept(Part::parse(&b).unwrap(), now + TTL),
            (None, MAX_PARTIAL as u64)
        );
        assert_eq!(a.expire(now + 2 * TTL), 1);
        assert!(a.0.is_empty());
    }

    #[test]
    fn only_known_flows_while_a_desktop_is_open() {
        let c = Shared::default();
        let src = "127.0.0.1:49001".parse().unwrap();
        assert!(c.lock().unwrap().source(src, Instant::now()).is_none());
        let lease = begin(&c, 1);
        let now = Instant::now();
        let key = {
            let mut v = c.lock().unwrap();
            assert_eq!(v.snapshot(now + WAIT).mode, "TCP · 未检测到 RDP-UDP");
            assert!(v.source("192.0.2.1:49000".parse().unwrap(), now).is_none());
            let key = v.source(src, now).unwrap();
            assert_eq!(v.source(src, now), Some(key));
            assert_eq!(key.stream, 1);
            assert!(v.decode(&reply(ID, b"unknown flow", 0)).is_none());
            for p in 2..=MAX_FLOWS {
                assert!(
                    v.source(format!("127.0.0.1:{}", 49000 + p).parse().unwrap(), now)
                        .is_some()
                )
            }
            assert!(v.source("127.0.0.1:50000".parse().unwrap(), now).is_none());
            v.first = Some(now);
            v.flows.get_mut(&key).unwrap().sent = 2;
            assert_eq!(v.snapshot(now).mode, "TCP · UDP 探测中");
            assert_eq!(v.snapshot(now + WAIT).mode, "TCP · UDP 未确认");
            v.flows.get_mut(&key).unwrap().received = 2;
            assert_eq!(v.snapshot(now).mode, "TCP + UDP · 双向收发");
            assert_eq!(v.snapshot(now + QUIET).mode, "TCP · UDP 已静默");
            let b = reply(Id { key, seq: 1 }, &[1; 1232], 0);
            assert!(v.decode(&b).is_none());
            assert_eq!(v.assembly.0.len(), 1);
            key
        };
        drop(lease);
        let _next = begin(&c, 3);
        let mut v = c.lock().unwrap();
        assert!(v.assembly.0.is_empty() && v.flows.is_empty());
        let new = v.source(src, Instant::now()).unwrap();
        assert_ne!(new.flow, key.flow);
        assert_eq!(new.stream, 3);
        assert!(v.decode(&reply(Id { key, seq: 1 }, b"stale", 0)).is_none());
        let (k, addr, data) = v
            .decode(&reply(Id { key: new, seq: 1 }, b"current", 0))
            .unwrap();
        assert_eq!((k, addr, data), (new, src, b"current".to_vec()));
        v.fail();
        assert!(v.snapshot(now).mode.contains("入口不可用"));
        assert!(v.flows.is_empty());
    }
}
