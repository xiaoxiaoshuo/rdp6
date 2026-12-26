//! Connection-only metrics. The host emits one bounded R6D1 datagram per second
//! after the viewer opts in. All time differences use local monotonic clocks.
use crate::{
    baseline::{Band, Window},
    route::Route,
};
use quinn::Connection;
use std::{
    collections::VecDeque,
    time::{Duration, Instant},
};

const NA: u16 = u16::MAX;
const INPUT: usize = 0;
const OUTPUT: usize = 1;
const ENCODING: usize = 2;
const SERVER: usize = 3;
const NETWORK: usize = 4;
const CLIENT: usize = 5;

#[derive(Clone, Copy, Debug)]
struct HostReport {
    arrival: Instant,
    seq: u32,
    loss: u16,
    frames: [u16; 6],
}

fn request(seq: u32, loss: u16) -> [u8; 23] {
    let mut bytes = [255; 23];
    bytes[..5].copy_from_slice(b"R6D1C");
    bytes[5..9].copy_from_slice(&seq.to_be_bytes());
    bytes[9..11].copy_from_slice(&loss.to_be_bytes());
    bytes
}

#[derive(Debug, Clone, Copy)]
struct Reading {
    at: Instant,
    rtt: Duration,
    minimum: Duration,
    sent: u64,
    received: u64,
    packets: u64,
    lost: u64,
}
impl Reading {
    fn sample(c: &Connection) -> Self {
        let s = c.stats();
        Self {
            at: Instant::now(),
            rtt: s.path.rtt,
            minimum: s.path.min_rtt,
            sent: s.udp_tx.bytes,
            received: s.udp_rx.bytes,
            packets: s.path.sent_packets,
            lost: s.path.lost_packets,
        }
    }
}

#[derive(Clone, Copy, Debug)]
pub struct Dashboard {
    pub udp: crate::udp::Stats,
    pub route: Route,
    pub band: Band,
    pub elapsed: Duration,
    pub rtt: Duration,
    pub minimum: Duration,
    pub swing: Option<Duration>,
    pub sent: u64,
    pub received: u64,
    pub rates: Option<(f64, f64)>,
    pub picture_loss: u16,
    pub control_loss: u16,
    pub frames: [u16; 6],
    pub active: bool,
    pub remote: bool,
}

pub(crate) struct Monitor {
    route: Route,
    window: Window,
    start: Instant,
    history: VecDeque<Reading>,
    host: Option<HostReport>,
    seq: u32,
}
impl Monitor {
    pub fn new(conn: &Connection, route: Route) -> Self {
        Self {
            route,
            ..Self::from_sample(Reading::sample(conn))
        }
    }
    fn from_sample(initial: Reading) -> Self {
        Self {
            start: initial.at,
            window: Window::default(),
            route: Route::default(),
            history: VecDeque::from([initial]),
            host: None,
            seq: 0,
        }
    }
    pub fn receive(&mut self, b: &[u8]) {
        if b.len() != 23 || &b[..5] != b"R6D1H" {
            return;
        }
        let seq = u32::from_be_bytes(b[5..9].try_into().unwrap());
        let loss = u16::from_be_bytes([b[9], b[10]]);
        if seq <= self.host.map_or(0, |h| h.seq) || (loss != NA && loss > 10000) {
            return;
        }
        let frames = std::array::from_fn(|i| u16::from_be_bytes([b[11 + 2 * i], b[12 + 2 * i]]));
        self.host = Some(HostReport {
            arrival: Instant::now(),
            seq,
            loss,
            frames,
        });
    }

    fn add(&mut self, now: Reading, active: bool) -> Dashboard {
        let mut rates = None;
        let mut fresh = false;
        if let Some(last) = self.history.back() {
            let dt = now.at.saturating_duration_since(last.at).as_secs_f64();
            if dt <= 0.
                || dt > 4.
                || now.sent < last.sent
                || now.received < last.received
                || now.packets < last.packets
            {
                self.history.clear();
                self.window = Window::default();
            } else {
                // Do not count stale RTT values while either direction is quiet.
                fresh = now.received > last.received && now.sent > last.sent;
                rates = Some((
                    (now.sent - last.sent) as f64 * 8. / 1e6 / dt,
                    (now.received - last.received) as f64 * 8. / 1e6 / dt,
                ));
            }
        }
        while self.history.len() >= 11
            || self.history.front().is_some_and(|v| {
                now.at.saturating_duration_since(v.at) > Duration::from_millis(10500)
            })
        {
            self.history.pop_front();
        }
        self.history.push_back(now);
        let first = self.history[0];
        let swing = if self.history.len() > 1 {
            let (lo, hi) = self.history.iter().fold((now.rtt, now.rtt), |(lo, hi), v| {
                (lo.min(v.rtt), hi.max(v.rtt))
            });
            Some(hi - lo)
        } else {
            None
        };
        let count = now.packets - first.packets;
        let control_loss = if count < 20 {
            NA
        } else {
            let lost = now.lost.saturating_sub(first.lost).min(count);
            (10000. * (lost as f64) / (count as f64)).round() as u16
        };
        let host = self
            .host
            .filter(|v| now.at.saturating_duration_since(v.arrival) < Duration::from_secs(4));
        Dashboard {
            udp: crate::udp::Stats::default(),
            elapsed: now.at.saturating_duration_since(self.start),
            route: self.route,
            band: self.window.update(now.at, now.rtt, fresh),
            rtt: now.rtt,
            minimum: now.minimum,
            swing,
            sent: now.sent,
            received: now.received,
            rates,
            picture_loss: host.map_or(NA, |h| h.loss),
            control_loss,
            frames: host.filter(|_| active).map_or([NA; 6], |h| h.frames),
            active,
            remote: host.is_some(),
        }
    }

    pub fn tick(&mut self, conn: &Connection, active: bool) -> Dashboard {
        let d = self.add(Reading::sample(conn), active);
        if conn.max_datagram_size().is_some_and(|n| n >= 23) {
            self.seq = self.seq.wrapping_add(1);
            let _ = conn.send_datagram(request(self.seq, d.control_loss).to_vec().into());
        }
        d
    }
}

fn ms(t: Duration) -> String {
    format!("{:.1} ms", t.as_secs_f64() * 1000.)
}
fn percent(v: u16) -> String {
    if v == NA {
        "—".into()
    } else {
        format!("{:.2}%", f64::from(v) / 100.)
    }
}
fn tenths(v: u16) -> String {
    if v == NA {
        "—".into()
    } else {
        format!("{:.1}", f64::from(v) / 10.)
    }
}
impl Dashboard {
    pub fn elapsed_text(&self) -> String {
        let s = self.elapsed.as_secs();
        format!("{:02}:{:02}:{:02}", s / 3600, s / 60 % 60, s % 60)
    }
    pub fn values(&self) -> [String; 12] {
        [
            ms(self.rtt),
            ms(self.minimum),
            self.swing.map_or("—".into(), ms),
            format!("{} FPS", tenths(self.frames[OUTPUT])),
            self.rates
                .map_or("—".into(), |(tx, _)| format!("{tx:.2} Mbps")),
            self.rates
                .map_or("—".into(), |(_, recv)| format!("{recv:.2} Mbps")),
            format!("{:.2} MiB", self.sent as f64 / 1048576.),
            format!("{:.2} MiB", self.received as f64 / 1048576.),
            percent(self.picture_loss),
            percent(self.control_loss),
            format!("{} ms", tenths(self.frames[ENCODING])),
            format!("+{}", ms(self.rtt.saturating_sub(self.minimum))),
        ]
    }
    pub fn above_baseline(&self) -> String {
        if !self.band.stable() {
            return "—".into();
        }
        format!("+{}", ms(self.rtt.saturating_sub(self.band.center)))
    }
    pub fn advice(&self) -> (&'static str, &'static str, bool) {
        let f = self.frames;
        let positive = |v: u16| v != NA && v > 0;
        let high = |v: u16| v != NA && v >= 100;
        if !self.active {
            return (
                "等待桌面连接",
                "连接桌面后可查看主机帧率。空闲 5 分钟后自动断开。",
                false,
            );
        }
        if high(self.picture_loss) || high(self.control_loss) {
            return if self.picture_loss != NA
                && (self.control_loss == NA || self.picture_loss >= self.control_loss)
            {
                (
                    "画面方向有丢包",
                    "检查被控端上行和控制端 Wi-Fi，暂停上传后再比较。",
                    true,
                )
            } else {
                (
                    "操作方向有丢包",
                    "检查控制端上行和被控端网络，换网线对比输入延迟。",
                    true,
                )
            };
        }
        if positive(f[NETWORK]) {
            return (
                "网络导致跳帧",
                "Windows 报告传输受限。先降低桌面分辨率，检查上行占用。",
                true,
            );
        }
        if positive(f[SERVER]) || (f[ENCODING] != NA && f[ENCODING] >= 330 && positive(f[INPUT])) {
            return (
                "主机图形处理偏慢",
                "检查被控端 CPU 和 GPU 负载，尝试降低桌面分辨率。",
                true,
            );
        }
        if positive(f[CLIENT]) {
            return (
                "控制端处理偏慢",
                "Windows 报告客户端资源不足。检查控制端负载或减少显示器。",
                true,
            );
        }
        let baseline = if self.band.stable() {
            self.band.center
        } else {
            self.minimum
        };
        if self.swing.unwrap_or_default() >= Duration::from_millis(15)
            || self.rtt.saturating_sub(baseline) >= Duration::from_millis(15)
        {
            return (
                "延迟有波动",
                "暂停下载或上传，改用网线再测。若恢复，优先检查排队和 Wi-Fi。",
                true,
            );
        }
        let local = self.route.same_city();
        if local && self.band.stable() && self.band.center >= Duration::from_millis(20) {
            let hint = if self.route.relation() == "跨运营商" {
                "两端运营商不同。先用网线空载复测，再换同运营商网络对比。"
            } else {
                "先用网线空载复测。若延迟仍高，检查宽带接入或运营商绕路。"
            };
            return ("同城基线偏高", hint, true);
        }
        if self.rtt >= Duration::from_millis(80) {
            return (
                "往返延迟偏高",
                "两端用网线空载复测，再换网络对比基础延迟。",
                true,
            );
        }
        if !self.remote && self.elapsed >= Duration::from_secs(5) {
            return (
                "仅有本端统计",
                "对端数据暂不可用，请确认两端均为 v1.2.0 或更高版本。",
                false,
            );
        }
        if f[OUTPUT] == NA {
            return (
                "正在观察链路",
                "主机帧率暂不可用。请确认已登录且仅有一个活动远程会话。",
                false,
            );
        }
        if f[OUTPUT] < 100 && f[INPUT] < 100 {
            return (
                "画面更新较少",
                "静止画面低帧常见。拖动窗口，观察帧率与网络波动。",
                false,
            );
        }
        if local && self.rtt >= Duration::from_millis(20) {
            return (
                "同城延迟略高",
                "对比空闲和操作时的往返时间，再检查两端 Wi-Fi 与带宽占用。",
                false,
            );
        }
        (
            "未见明显瓶颈",
            "如果仍卡顿，拖动窗口时对比帧率、编码耗时和两个方向的丢包。",
            false,
        )
    }
    pub fn graphics_text(&self) -> String {
        let f = self.frames;
        if f == [NA; 6] {
            return "帧率取自 Windows 主机输出，横线表示没有可用样本。".into();
        }
        format!(
            "主机输入 {} FPS      每秒跳帧    主机 {}      网络 {}      控制端 {}",
            tenths(f[INPUT]),
            tenths(f[SERVER]),
            tenths(f[NETWORK]),
            tenths(f[CLIENT])
        )
    }
    pub fn summary(&self) -> String {
        let (title, detail, _) = self.advice();
        let v = self.values();
        let f = self.frames;
        [
            format!("RDP6 v1.3.0 测试版 · IPv6 直连 · {}", self.elapsed_text()),
            self.udp.summary(),
            self.route.summary(&self.band),
            format!(
                "稳定基线  {}  高于基线 {}",
                self.band.description(),
                self.above_baseline()
            ),
            format!(
                "往返  {}  最低  {}  增量  {}  近 10 秒波动  {}",
                v[0], v[1], v[11], v[2]
            ),
            format!(
                "上行  {}  下行  {}  发送  {}  接收  {}",
                v[4], v[5], v[6], v[7]
            ),
            format!("近 10 秒 QUIC 丢包  画面方向 {}  操作方向 {}", v[8], v[9]),
            format!(
                "主机输入 {} FPS  输出 {}  编码 {}",
                tenths(f[INPUT]),
                v[3],
                v[10]
            ),
            format!(
                "每秒跳帧  主机 {}  网络 {}  控制端 {}",
                tenths(f[SERVER]),
                tenths(f[NETWORK]),
                tenths(f[CLIENT])
            ),
            format!("{title}  {detail}"),
        ]
        .join("\n")
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    const SECOND: Duration = Duration::from_secs(1);

    fn reading(t: Instant, rtt: u64, packets: u64, lost: u64) -> Reading {
        Reading {
            at: t,
            rtt: Duration::from_millis(rtt),
            minimum: Duration::from_millis(5),
            sent: packets * 12500,
            received: packets * 50000,
            packets,
            lost,
        }
    }

    #[test]
    fn wire_and_expiry() {
        let bytes = [
            0x52, 0x36, 0x44, 0x31, b'H', 1, 2, 3, 4, 0, 125, 1, 44, 1, 19, 0, 64, 0, 0, 0, 1, 255,
            255,
        ];
        let mut viewer = bytes;
        viewer[4] = b'C';
        viewer[11..].fill(255);
        assert_eq!(request(0x01020304, 125), viewer);
        let mut m = Monitor::from_sample(reading(Instant::now(), 5, 0, 0));
        for n in 0..bytes.len() {
            m.receive(&bytes[..n]);
        }
        m.receive(&viewer);
        m.receive(&[bytes.as_slice(), &[0]].concat());
        let mut invalid = bytes;
        invalid[9] = 0x30;
        m.receive(&invalid);
        invalid = bytes;
        invalid[5..9].fill(0);
        m.receive(&invalid);
        assert!(m.host.is_none());
        m.receive(&bytes);
        let first = m.host.unwrap();
        assert_eq!(first.frames, [300, 275, 64, 0, 1, NA]);
        for n in [4, 3] {
            let mut late = bytes;
            late[8] = n;
            late[10] = 0;
            m.receive(&late);
        }
        assert_eq!(m.host.unwrap().loss, 125);
        let d = m.add(reading(first.arrival + SECOND, 9, 100, 1), true);
        assert_eq!((d.picture_loss, d.control_loss), (125, 100));
        assert_eq!(d.values()[3], "27.5 FPS");
        let d = m.add(reading(first.arrival + 2 * SECOND, 9, 120, 1), false);
        assert!(d.remote && d.frames == [NA; 6]);
        let d = m.add(reading(first.arrival + 4 * SECOND, 9, 180, 1), true);
        assert!(!d.remote && d.picture_loss == NA && d.frames == [NA; 6]);
    }

    #[test]
    fn rolling_window_and_resets() {
        let t = Instant::now();
        let mut m = Monitor::from_sample(reading(t, 24, 0, 2));
        let d = m.add(reading(t + SECOND, 5, 10, 2), true);
        assert_eq!(d.control_loss, NA);
        let d = m.add(reading(t + 3 * SECOND, 9, 30, 3), true);
        assert_eq!(d.control_loss, 333);
        assert_eq!(d.rates, Some((1., 4.)));
        assert_eq!(d.swing, Some(Duration::from_millis(19)));
        let d = m.add(reading(t + 4 * SECOND, 8, 40, 1), true);
        assert_eq!(d.control_loss, 0);
        for i in 5..=14 {
            let d = m.add(reading(t + i * SECOND, 8, u64::from(i) * 10, 1), true);
            if i == 14 {
                assert_eq!(d.swing, Some(Duration::ZERO));
                assert!(d.band.stable());
                assert_eq!(d.band.center, Duration::from_millis(8));
            }
        }
        assert_eq!(m.history.len(), 11);
        let d = m.add(reading(t + 15 * SECOND, 8, 140, 1), true);
        assert_eq!(d.band.count, 13);
        let d = m.add(reading(t + 20 * SECOND, 8, 150, 1), true);
        assert_eq!(d.band.count, 0);
        assert!(d.swing.is_none() && d.rates.is_none() && d.control_loss == NA);
        let d = m.add(reading(t + 21 * SECOND, 8, 170, 50), true);
        assert_eq!(d.control_loss, 10000);
        let d = m.add(reading(t + 22 * SECOND, 8, 1, 0), true);
        assert!(d.swing.is_none() && d.rates.is_none() && d.control_loss == NA);
    }

    #[test]
    fn prioritizes_likely_causes_and_keeps_zeros() {
        let t = Instant::now();
        let mut m = Monitor::from_sample(reading(t, 8, 0, 0));
        let mut d = m.add(reading(t + SECOND, 9, 30, 0), true);
        d.remote = true;
        d.frames = [300, 295, 64, 0, 0, 0];
        assert_eq!(d.advice().0, "未见明显瓶颈");
        assert_eq!(d.values()[8], "—");
        assert_eq!(d.values()[9], "0.00%");
        d.rtt = Duration::from_micros(23800);
        assert_eq!(d.advice().0, "延迟有波动");
        d.minimum = Duration::from_millis(22);
        d.route = Route::new(
            "240e:389::".parse().unwrap(),
            "2409:8a1e::".parse().unwrap(),
        );
        d.band = Band {
            count: 60,
            low: d.minimum,
            high: d.minimum,
            center: d.minimum,
        };
        assert_eq!(d.advice().0, "同城基线偏高");
        assert!(d.advice().1.contains("运营商不同"));
        let text = d.summary();
        assert!(
            text.contains("中国电信")
                && text.contains("跨运营商")
                && text.contains("同城约 0–60 km")
        );
        assert!(!text.contains("上海") && !text.contains("240e:") && !text.contains("R6-"));
        d.route = Route::default();
        assert_eq!(d.advice().0, "未见明显瓶颈");
        d.frames[CLIENT] = 10;
        assert_eq!(d.advice().0, "控制端处理偏慢");
        d.frames[ENCODING] = 330;
        assert_eq!(d.advice().0, "主机图形处理偏慢");
        d.frames[NETWORK] = 10;
        assert_eq!(d.advice().0, "网络导致跳帧");
        d.control_loss = 100;
        assert_eq!(d.advice().0, "操作方向有丢包");
        d.picture_loss = 225;
        assert_eq!(d.advice().0, "画面方向有丢包");
        d.active = false;
        assert_eq!(d.advice().0, "等待桌面连接");
        d.active = true;
        d.picture_loss = NA;
        d.control_loss = 0;
        d.frames = [0; 6];
        assert_eq!(d.advice().0, "画面更新较少");
        d.frames = [NA; 6];
        assert_eq!(d.advice().0, "正在观察链路");
        d.remote = false;
        d.elapsed = 90 * SECOND;
        assert_eq!(d.advice().0, "仅有本端统计");
        assert_eq!(d.elapsed_text(), "00:01:30");
        assert!(d.summary().contains("地理距离未知"));
    }
}
