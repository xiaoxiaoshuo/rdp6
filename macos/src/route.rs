//! Read-only network and place lookups using the embedded R6G1 snapshot.
//! Ignore interface identifiers. Never submit an address to a lookup service.
use crate::{baseline::Band, pair::global};
use std::net::Ipv6Addr;
static DB: &[u8] = include_bytes!("../../data/ipv6.bin");

#[derive(Default, Clone, Copy, Debug)]
pub struct Endpoint {
    carrier: &'static str,
    area: &'static str,
    asn: u32,
    brand: u16,
    latitude: i16,
    longitude: i16,
    span: u16,
    tier: u8,
}

#[derive(Default, Clone, Copy, Debug)]
pub struct Route {
    pub here: Endpoint,
    pub there: Endpoint,
}

fn lookup(db: &[u8], key: u64, places: bool) -> Option<(&[u8], &str)> {
    let header = db.get(..16)?;
    if &header[..4] != b"R6G1" {
        return None;
    }
    let n = u32::from_be_bytes(header[4..8].try_into().ok()?) as usize;
    let m = u32::from_be_bytes(header[8..12].try_into().ok()?) as usize;
    let count = n.checked_add(m)?;
    if count > (db.len() - 16) / 20 {
        return None;
    }
    let base = 16 + 20 * count;
    let (mut i, mut j) = if places { (n, count) } else { (0, n) };
    while i < j {
        let k = (i + j) / 2;
        let entry = &db[16 + 20 * k..];
        if key < u64::from_be_bytes(entry[..8].try_into().ok()?) {
            j = k;
        } else if key > u64::from_be_bytes(entry[8..16].try_into().ok()?) {
            i = k + 1;
        } else {
            let off = u32::from_be_bytes(entry[16..20].try_into().ok()?) as usize;
            if off < base {
                return None;
            }
            let payload = db.get(off..)?;
            let prefix = payload.get(..8)?;
            let text = std::str::from_utf8(payload.get(8..8 + usize::from(prefix[7]))?).ok()?;
            return Some((prefix, text));
        }
    }
    None
}
fn identify(ip: Ipv6Addr) -> Endpoint {
    let mut e = Endpoint::default();
    if !global(ip) {
        return e;
    }
    let key = (u128::from(ip) >> 64) as u64;
    if let Some((b, text)) = lookup(DB, key, false) {
        e.asn = u32::from_be_bytes([b[0], b[1], b[2], b[3]]);
        e.brand = u16::from_be_bytes([b[4], b[5]]);
        e.carrier = text;
    }
    if let Some((b, text)) = lookup(DB, key, true) {
        if b[6] != 3 || e.asn != 0 {
            e.latitude = i16::from_be_bytes([b[0], b[1]]);
            e.longitude = i16::from_be_bytes([b[2], b[3]]);
            e.span = u16::from_be_bytes([b[4], b[5]]);
            e.tier = b[6];
            e.area = text;
        }
    }
    e
}

fn shorten(s: &str, limit: usize) -> String {
    if s.chars().count() <= limit {
        return s.into();
    }
    s.chars()
        .take(limit - 1)
        .chain(std::iter::once('…'))
        .collect()
}

impl Endpoint {
    fn network(&self) -> String {
        if self.brand != 0 && !self.carrier.is_empty() {
            return self.carrier.into();
        }
        if self.asn != 0 {
            return format!("AS{}", self.asn);
        }
        "运营商未知".into()
    }
    pub fn caption(&self) -> String {
        let area = if self.tier == 0 || self.area.is_empty() {
            "地区未知".into()
        } else if self.tier == 1 {
            format!("{}（省级）", self.area)
        } else {
            shorten(self.area, 8)
        };
        let carrier = if self.carrier.is_empty() {
            self.network()
        } else {
            shorten(self.carrier, 12)
        };
        format!("{area} · {carrier}")
    }
}

fn center_km(a: Endpoint, b: Endpoint) -> f64 {
    let rad = std::f64::consts::PI / 18000.;
    let (x, y) = (f64::from(a.latitude) * rad, f64::from(b.latitude) * rad);
    let u = ((x - y) / 2.).sin();
    let v = ((f64::from(a.longitude) - f64::from(b.longitude)) * rad / 2.).sin();
    12742.
        * (u * u + x.cos() * y.cos() * v * v)
            .clamp(0., 1.)
            .sqrt()
            .asin()
}

impl Route {
    pub fn new(local: Ipv6Addr, peer: Ipv6Addr) -> Self {
        Self {
            here: identify(local),
            there: identify(peer),
        }
    }
    pub fn relation(&self) -> &'static str {
        let (a, b) = (self.here, self.there);
        if a.brand != 0 && b.brand != 0 {
            return if a.brand == b.brand {
                "同运营商"
            } else {
                "跨运营商"
            };
        }
        if a.asn != 0 && b.asn != 0 {
            return if a.asn == b.asn {
                "同一 AS"
            } else {
                "不同 AS"
            };
        }
        "归属待定"
    }
    pub fn same_city(&self) -> bool {
        let (a, b) = (self.here, self.there);
        a.tier == 2
            && b.tier == 2
            && a.area == b.area
            && a.latitude == b.latitude
            && a.longitude == b.longitude
    }
    pub fn distance(&self, band: &Band) -> String {
        let (a, b) = (self.here, self.there);
        if a.tier == 0 || b.tier == 0 {
            return "地理距离未知".into();
        }
        let d = center_km(a, b);
        let spread = (f64::from(a.span) + f64::from(b.span)) / 2.;
        // Propagation sanity check only. Extra RTT is not extra physical distance.
        if band.stable() && d - spread > (band.high.as_secs_f64() * 1000. + 0.5) * 100. {
            return "距离与时延不符".into();
        }
        if self.same_city() && a.span > 0 {
            return format!("同城约 0–{} km", a.span);
        }
        if a.tier == 1 || b.tier == 1 {
            let low = ((d - spread) / 10.).floor().max(0.) as u32 * 10;
            let high = ((d + spread) / 10.).ceil() as u32 * 10;
            return format!("省级约 {low}–{high} km");
        }
        if d < 5. {
            return "同区域 · 距离未知".into();
        }
        format!("城际约 {} km", (d / 10.).round() as u32 * 10)
    }
    pub fn summary(&self, band: &Band) -> String {
        // Never include a city, coordinate, arbitrary organization name or address.
        format!(
            "本机 {}  对端 {}  {}  预估 {}",
            self.here.network(),
            self.there.network(),
            self.relation(),
            self.distance(band)
        )
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;
    fn path(here: &str, there: &str) -> Route {
        Route::new(here.parse().unwrap(), there.parse().unwrap())
    }
    fn band(us: u64) -> Band {
        let d = Duration::from_micros(us);
        Band {
            count: 60,
            low: d,
            high: d,
            center: d,
        }
    }
    #[test]
    fn operator_and_distance_match_windows() {
        let b = band(23800);
        for (a, z, network, relation, distance) in [
            (
                "240e:389::",
                "2409:8a1e::",
                "中国电信",
                "跨运营商",
                "同城约 0–60 km",
            ),
            (
                "2408:820c::",
                "240e:389::",
                "中国联通",
                "跨运营商",
                "同城约 0–60 km",
            ),
            (
                "2409:8a1e::",
                "2409:8a01::",
                "中国移动",
                "同运营商",
                "城际约 1070 km",
            ),
            (
                "240e:390::",
                "240e:389::",
                "中国电信",
                "同运营商",
                "城际约 160 km",
            ),
            (
                "240e:900::",
                "2409:8a1e::",
                "中国电信",
                "跨运营商",
                "地理距离未知",
            ),
            (
                "240e:328::",
                "240e:328::ffff",
                "中国电信",
                "同运营商",
                "同城约 0–40 km",
            ),
            (
                "240e:3a0::",
                "240e:3a0::1",
                "中国电信",
                "同运营商",
                "省级约 0–330 km",
            ),
            ("::1", "::1", "运营商未知", "归属待定", "地理距离未知"),
        ] {
            let p = path(a, z);
            assert_eq!(p.here.network(), network);
            assert_eq!(p.relation(), relation);
            assert_eq!(p.distance(&b), distance);
            assert_eq!(path(z, a).distance(&b), distance);
        }
        let island = path("240e:314::", "2408:8460::");
        assert_eq!(island.relation(), "跨运营商");
        assert_eq!(island.distance(&b), "省级约 0–310 km");
        let far = path("2409:8a01::", "240e:389::");
        assert_eq!(far.distance(&band(2000)), "距离与时延不符");
        assert!(far.distance(&Band::default()).starts_with("城际约"));
        let near = path("240e:389::", "2409:8a1e::");
        assert!(near.same_city());
        assert_eq!(near.here.caption(), "上海 · 中国电信");
        assert_eq!(near.distance(&b), near.distance(&band(80000)));
        let prov = path("240e:3a0::", "240e:3a0::1");
        assert!(!prov.same_city() && prov.here.caption().contains("省级"));
        for ip in [
            "::1",
            "fe80::1",
            "2001:db8::1",
            "fc00::a",
            "::ffff:192.0.2.1",
        ] {
            let e = identify(ip.parse().unwrap());
            assert_eq!((e.asn, e.brand, e.tier), (0, 0, 0));
        }
        let mut p = Route::default();
        p.here.asn = 65000;
        p.here.carrier = "private org";
        p.there.asn = 65001;
        assert_eq!(p.relation(), "不同 AS");
        assert!(p.summary(&b).contains("AS65000") && !p.summary(&b).contains("private org"));
        p.there.asn = 65000;
        assert_eq!(p.relation(), "同一 AS");
    }
    #[test]
    fn validate_index_and_reject_invalid_records() {
        assert_eq!(&DB[..4], b"R6G1");
        let number = |i| u32::from_be_bytes(DB[i..i + 4].try_into().unwrap()) as usize;
        let (n, m) = (number(4), number(8));
        assert_eq!(number(12), 202612);
        assert!(n > 50000 && m > 100000);
        for (places, range) in [(false, 0..n), (true, n..n + m)] {
            let mut last = None;
            for i in range {
                let off = 16 + i * 20;
                let key = |p| u64::from_be_bytes(DB[p..p + 8].try_into().unwrap());
                let (lo, hi) = (key(off), key(off + 8));
                assert!(lo <= hi && last.is_none_or(|x| x < lo));
                last = Some(hi);
                for probe in [lo, hi] {
                    let (b, text) = lookup(DB, probe, places).unwrap();
                    assert_eq!(b.as_ptr(), DB[number(off + 16)..].as_ptr());
                    assert!(!text.is_empty());
                    if places {
                        assert!((1..=3).contains(&b[6]));
                    } else {
                        assert!(b[6] == 0 && u16::from_be_bytes([b[4], b[5]]) <= 7);
                    }
                }
            }
        }
        for len in [0, 1, 15, 16, 36, 1000, DB.len() / 2] {
            assert!(lookup(&DB[..len], 0, false).is_none());
        }
        let mut bad = [0u8; 44];
        bad[..4].copy_from_slice(b"R6G1");
        bad[7] = 1;
        bad[35] = 36;
        bad[43] = 255;
        assert!(lookup(&bad, 0, false).is_none());
        bad[4..8].fill(255);
        assert!(lookup(&bad, 0, false).is_none());
    }
}
