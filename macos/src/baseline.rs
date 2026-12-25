//! Same bounded, low-latency sample selection as the Windows peer.
use std::{
    collections::VecDeque,
    time::{Duration, Instant},
};

#[derive(Default, Clone, Copy, Debug)]
pub struct Band {
    pub count: usize,
    pub low: Duration,
    pub high: Duration,
    pub center: Duration,
}

#[derive(Default)]
pub(crate) struct Window(VecDeque<(Instant, Duration)>);

impl Window {
    pub fn update(&mut self, at: Instant, rtt: Duration, fresh: bool) -> Band {
        if self.0.back().is_some_and(|(t, _)| {
            at <= *t || at.saturating_duration_since(*t) > Duration::from_secs(4)
        }) {
            self.0.clear();
        }
        while self
            .0
            .front()
            .is_some_and(|(t, _)| at.saturating_duration_since(*t) >= Duration::from_secs(60))
        {
            self.0.pop_front();
        }
        if fresh && !rtt.is_zero() {
            if self.0.len() == 60 {
                self.0.pop_front();
            }
            self.0.push_back((at, rtt));
        }
        let count = self.0.len();
        if count < 10 {
            return Band {
                count,
                ..Band::default()
            };
        }
        let mut times = [Duration::ZERO; 60];
        for (i, (_, sample)) in self.0.iter().enumerate() {
            times[i] = *sample
        }
        times[..count].sort_unstable();
        let k = count.div_ceil(5).max(4);
        // min_by_key returns the first minimum, favoring smaller RTTs on ties.
        let core = times[..count / 2]
            .windows(k)
            .min_by_key(|part| part[k - 1] - part[0])
            .unwrap();
        let left = core[(k - 1) / 2];
        let center = left + (core[k / 2] - left) / 2;
        Band {
            count,
            low: core[0],
            high: core[k - 1],
            center,
        }
    }
}

impl Band {
    pub fn stable(&self) -> bool {
        self.count >= 10
            && !self.center.is_zero()
            && self.high.saturating_sub(self.low) <= Duration::from_millis(2).max(self.center / 5)
    }
    pub fn label(&self) -> String {
        if self.count < 10 {
            return format!("采样 {}/10", self.count);
        }
        if !self.stable() {
            return "波动较大".into();
        }
        format!("{:.1} ms", self.center.as_secs_f64() * 1000.)
    }
    pub fn description(&self) -> String {
        if self.count < 10 {
            return self.label();
        }
        format!(
            "{}  取样区间 {:.1}–{:.1} ms（{} 个有效样本）",
            self.label(),
            self.low.as_secs_f64() * 1000.,
            self.high.as_secs_f64() * 1000.,
            self.count
        )
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    const SEC: Duration = Duration::from_secs(1);
    #[test]
    fn low_cluster_is_bounded_and_expires() {
        let mut w = Window::default();
        let mut b = Band::default();
        let t = Instant::now();
        let samples = [
            2000, 10000, 11000, 11100, 11200, 11300, 11400, 12600, 13200, 14300, 15000, 15200,
            15500, 16100, 17100, 17900, 19500, 20000, 40000, 150000,
        ];
        for (i, n) in samples.iter().enumerate() {
            b = w.update(t + SEC * i as u32, Duration::from_micros(*n), true);
            assert!(i >= 9 || !b.stable());
        }
        assert!(b.stable());
        assert_eq!(b.count, 20);
        assert_eq!(
            (b.low.as_micros(), b.center.as_micros(), b.high.as_micros()),
            (11000, 11150, 11300)
        );
        for i in 20..80 {
            b = w.update(t + SEC * i, Duration::from_millis(30), true);
        }
        assert_eq!((b.count, b.center.as_millis()), (60, 30));
        b = w.update(t + SEC * 80, Duration::from_millis(5), false);
        assert_eq!((b.count, b.center.as_millis()), (59, 30));
        b = w.update(t + SEC * 84, Duration::from_millis(5), false);
        assert_eq!(b.count, 0);
        for i in 0..10 {
            b = w.update(
                t + SEC * i,
                Duration::from_millis(10 * (u64::from(i) + 1)),
                true,
            );
        }
        assert!(!b.stable());
        assert_eq!(b.label(), "波动较大");
        b = w.update(t, Duration::ZERO, true);
        assert_eq!(b.label(), "采样 0/10");
    }
    #[test]
    fn lower_half_on_ties() {
        let t = Instant::now();
        let mut w = Window::default();
        let mut b = Band::default();
        for i in 0..60 {
            b = w.update(
                t + SEC * i,
                Duration::from_millis(10 + u64::from(i % 11)),
                true,
            );
        }
        assert!(b.stable());
        assert!(b.low.as_millis() >= 10 && b.high.as_millis() <= 15);
        assert_eq!(b.center.as_micros(), 10500);
    }
}
