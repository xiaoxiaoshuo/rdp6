//! Run our actual controller against the Go v1 host without real credentials.
use rdp6_mac::{
    pair::Invitation,
    tunnel::{Event, spawn},
};
use std::{
    io::{BufRead, BufReader, Read, Write},
    net::{Ipv6Addr, Shutdown, TcpStream, UdpSocket},
    process::{Child, Command, Stdio},
    time::{Duration, Instant},
};

struct Peer(Child);
impl Drop for Peer {
    fn drop(&mut self) {
        let _ = self.0.kill();
        let _ = self.0.wait();
    }
}

#[derive(Copy, Clone, PartialEq)]
enum Scenario {
    Normal,
    Delay,
    WrongClient,
    WrongHost,
    WindowsService,
    Metrics,
    Udp,
    TcpOnly,
    Legacy,
}
fn check_session(scenario: Scenario) {
    let reject = matches!(scenario, Scenario::WrongClient | Scenario::WrongHost);
    let delay = scenario == Scenario::Delay;
    let service = scenario == Scenario::WindowsService;
    let udp = scenario == Scenario::Udp;
    let tcp_only = scenario == Scenario::TcpOnly;
    let metrics = scenario == Scenario::Metrics || udp || tcp_only;
    let legacy = scenario == Scenario::Legacy;
    let server = std::env::var_os(if legacy {
        "RDP6_LEGACY_PEER"
    } else {
        "RDP6_GO_PEER"
    })
    .expect("set RDP6_GO_PEER to the path of a trusted, locally built host test");
    let mut peer = Peer(
        Command::new(server)
            .args(["-test.run=^TestMacInteropPeer$", "-test.timeout=48s"])
            .env("RDP6_LOCAL_INTEROP", "1")
            .env("RDP6_INTEROP_UDP", if udp { "1" } else { "0" })
            .env("RDP6_TCP_ONLY", if tcp_only { "1" } else { "0" })
            .env("RDP6_INTEROP_METRICS", if metrics { "1" } else { "0" })
            .env("RDP6_CHECK_LOCAL_WINDOWS", if service { "1" } else { "0" })
            .env("RDP6_INTEROP_DELAY", if delay { "1" } else { "0" })
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .spawn()
            .unwrap(),
    );
    let mut lines = BufReader::new(peer.0.stdout.take().unwrap())
        .lines()
        .map(Result::unwrap);
    let one = lines
        .find(|l| l.starts_with("INVITE "))
        .expect("host invite");
    let i = Invitation::new(Ipv6Addr::LOCALHOST, None).unwrap();
    let mut host = i.card.host(&one[7..]).expect("host invitation");
    let mut sent = i.card.clone();
    if scenario == Scenario::WrongClient {
        sent.public[12] ^= 1;
    }
    writeln!(peer.0.stdin.as_mut().unwrap(), "{}", sent.code()).unwrap();
    let check = lines.find(|l| l.starts_with("CHECK ")).expect("host check");
    assert_eq!(&check[6..], sent.digits(&host));
    if scenario == Scenario::WrongHost {
        host.public[5] ^= 1;
    }
    let (rx, stop) = spawn(i, host);
    let until = Instant::now() + Duration::from_secs(25);
    let addr = loop {
        let event = rx
            .recv_timeout(until.saturating_duration_since(Instant::now()))
            .expect("handshake timeout");
        match event {
            Event::Ready(addr) => break addr,
            Event::End(message) if reject => {
                assert!(
                    message.contains("身份验证") || message.contains("未接受"),
                    "unexpected rejection: {message}"
                );
                return;
            }
            Event::End(message) => panic!("early disconnect: {message}"),
            _ => {}
        }
    };
    assert!(!reject, "wrong client key must not get a local port");
    assert!(addr.ip().is_loopback());
    if service {
        // A single X.224 RDP negotiation request on our local listener. Stop before
        // starting any login, do not exchange a username, credentials or desktop data.
        let mut tcp = TcpStream::connect_timeout(&addr, Duration::from_secs(2)).unwrap();
        tcp.set_read_timeout(Some(Duration::from_secs(6))).unwrap();
        tcp.write_all(&[3, 0, 0, 19, 14, 0xe0, 0, 0, 0, 0, 0, 1, 0, 8, 0, 3, 0, 0, 0])
            .unwrap();
        let mut reply = [0; 19];
        tcp.read_exact(&mut reply).unwrap();
        assert_eq!(&reply[..6], &[3, 0, 0, 19, 14, 0xd0]);
        assert_eq!(reply[11], 2, "Windows declined RDP negotiation");
        assert_eq!(&reply[13..15], &[8, 0]);
        println!("RDP X.224 connection confirmation received on the encrypted loopback tunnel");
    } else {
        for size in [48, 2097152, 16385] {
            let mut tcp = TcpStream::connect_timeout(&addr, Duration::from_secs(2)).unwrap();
            tcp.set_read_timeout(Some(Duration::from_secs(8))).unwrap();
            let mut data = vec![0; size];
            use ring::rand::SecureRandom;
            ring::rand::SystemRandom::new().fill(&mut data).unwrap();
            if size == 48 {
                // A small client request may close the write side before reading its response.
                tcp.write_all(&data).unwrap();
                tcp.shutdown(Shutdown::Write).unwrap();
                let mut reply = Vec::new();
                tcp.read_to_end(&mut reply).unwrap();
                assert!(data == reply);
                continue;
            }
            let mut writer = tcp.try_clone().unwrap();
            let sending = std::thread::spawn(move || {
                writer
                    .set_write_timeout(Some(Duration::from_secs(8)))
                    .unwrap();
                writer.write_all(&data).unwrap();
                data
            });
            let mut back = vec![0; size];
            tcp.read_exact(&mut back).unwrap();
            assert!(
                back == sending.join().unwrap(),
                "round trip payload changed"
            );
            if udp {
                // Same port as the TCP listener. Bind two local UDP sources
                // to exercise independent mapping, framing and reconnects.
                let mut sockets = Vec::new();
                for _ in 0..2 {
                    let socket = UdpSocket::bind("127.0.0.1:0").unwrap();
                    socket.connect(addr).unwrap();
                    socket
                        .set_read_timeout(Some(Duration::from_secs(3)))
                        .unwrap();
                    sockets.push(socket);
                }
                for n in [1, 1132, 1136, 1137, 1232, 1400, 4096] {
                    for (i, socket) in sockets.iter().enumerate() {
                        let body: Vec<_> = (0..n).map(|v| (v + i + size) as u8).collect();
                        assert_eq!(socket.send(&body).unwrap(), n);
                        let mut answer = [0u8; 4097];
                        let got = socket.recv(&mut answer).expect("missing native UDP reply");
                        assert_eq!(got, n);
                        assert!(body == answer[..got], "incorrect UDP source or reassembly");
                    }
                }
                if size == 2097152 {
                    // Must never arrive before the following valid packet.
                    sockets[0].send(&[0xa5; 4097]).unwrap();
                    sockets[0].send(b"after oversize").unwrap();
                    let mut answer = [0u8; 8192];
                    let got = sockets[0].recv(&mut answer).unwrap();
                    assert_eq!(&answer[..got], b"after oversize");
                }
            }
            if (metrics || legacy) && size == 2097152 {
                // Keep the session open until the host had time to receive the opt-in and reply.
                let deadline = Instant::now() + Duration::from_secs(8);
                loop {
                    match rx
                        .recv_timeout(deadline.saturating_duration_since(Instant::now()))
                        .expect("missing diagnostic update")
                    {
                        Event::Stats(d)
                            if d.active
                                && (d.remote || d.elapsed >= Duration::from_secs(5))
                                && (!udp || d.udp.received >= 15) =>
                        {
                            assert!(d.received >= size as u64 && d.sent >= size as u64);
                            assert!(d.rates.is_some() && d.control_loss != u16::MAX);
                            if udp {
                                assert_eq!(d.udp.mode, "TCP + UDP · 双向收发");
                                assert_eq!(d.udp.received, 15);
                                assert_eq!(d.udp.sent, 15);
                                assert_eq!(d.udp.dropped, 1);
                                assert!(d.summary().contains("UDP 发 15 包"));
                            } else if tcp_only || legacy {
                                assert_eq!(d.udp.mode, "TCP · 未协商 UDP 转发");
                                assert_eq!(d.udp.received, 0);
                                // A legacy host must not activate a local UDP listener.
                                UdpSocket::bind(addr).expect("unexpected native UDP listener");
                            }
                            if legacy {
                                assert!(!d.remote && d.picture_loss == u16::MAX);
                                assert_eq!(d.frames, [u16::MAX; 6]);
                                // Loss and latency warnings take priority and may
                                // appear on a busy loopback interface. Test the
                                // legacy message with a deterministic quiet path.
                                if d.control_loss >= 100 {
                                    assert_eq!(d.advice().0, "操作方向有丢包");
                                }
                                let mut quiet = d;
                                quiet.control_loss = 0;
                                quiet.rtt = Duration::from_millis(1);
                                quiet.minimum = quiet.rtt;
                                quiet.swing = Some(Duration::ZERO);
                                assert_eq!(quiet.advice().0, "仅有本端统计");
                            } else {
                                assert!(d.remote && d.picture_loss != u16::MAX);
                                assert_eq!(d.frames, [300, 275, 64, 0, 0, 0]);
                                assert_eq!(d.values()[3], "27.5 FPS");
                            }
                            break;
                        }
                        Event::End(msg) => panic!("diagnostic exchange ended: {msg}"),
                        _ => {}
                    }
                }
                if scenario == Scenario::Metrics {
                    // While the desktop is idle only the normal diagnostic reports
                    // travel. Check that they produce fresh samples without any pings.
                    let until = Instant::now() + Duration::from_secs(20);
                    loop {
                        match rx
                            .recv_timeout(until.saturating_duration_since(Instant::now()))
                            .expect("no fresh RTT window")
                        {
                            Event::Stats(d) if d.band.count >= 10 => {
                                assert!(d.active && d.remote);
                                assert!(!d.band.center.is_zero());
                                assert!(d.summary().contains("地理距离未知"));
                                assert!(!d.summary().contains("::1"));
                                break;
                            }
                            Event::End(msg) => panic!("idle diagnostic session ended: {msg}"),
                            _ => {}
                        }
                    }
                }
                tcp.write_all(b"still open").unwrap();
                let mut tail = [0u8; 10];
                tcp.read_exact(&mut tail).unwrap();
                assert_eq!(&tail, b"still open");
            }
            tcp.shutdown(Shutdown::Write).expect("FIN after echo");
            let mut tail = [0u8; 1];
            assert_eq!(tcp.read(&mut tail).unwrap(), 0);
        }
    }
    stop.send(()).unwrap();
    let end = Instant::now() + Duration::from_secs(5);
    while !matches!(
        rx.recv_timeout(end.saturating_duration_since(Instant::now()))
            .unwrap(),
        Event::End(_)
    ) {}
    assert!(TcpStream::connect_timeout(&addr, Duration::from_millis(500)).is_err());
    if udp {
        UdpSocket::bind(addr).expect("UDP listener not released");
    }
    while peer.0.try_wait().unwrap().is_none() {
        assert!(Instant::now() < end, "host did not notice disconnect");
        std::thread::sleep(Duration::from_millis(30));
    }
    assert!(peer.0.wait().unwrap().success());
}
#[test]
#[ignore = "needs the opt-in Go loopback test fixture"]
fn windows_v1_round_trip_and_reopen() {
    check_session(Scenario::Normal)
}
#[test]
#[ignore = "needs the opt-in Go loopback test fixture"]
fn windows_v1_staggered_start() {
    check_session(Scenario::Delay)
}
#[test]
#[ignore = "needs the opt-in Go loopback test fixture"]
fn windows_v1_rejects_other_key() {
    check_session(Scenario::WrongClient)
}

#[test]
#[ignore = "needs the opt-in Go loopback test fixture"]
fn windows_v1_rejects_wrong_host() {
    check_session(Scenario::WrongHost)
}

#[test]
#[ignore = "needs an opt-in Go v1.2 loopback test host"]
fn windows_diagnostics_exchange() {
    check_session(Scenario::Metrics)
}

#[test]
#[ignore = "needs a locally built legacy Go peer without diagnostics"]
fn windows_legacy_host_no_metrics() {
    if std::env::var_os("RDP6_LEGACY_PEER").is_some() {
        check_session(Scenario::Legacy)
    }
}

#[cfg(target_os = "windows")]
#[test]
#[ignore = "requires explicit opt-in to the local Windows RDP service"]
fn windows_v1_local_rdp() {
    if std::env::var("RDP6_CHECK_LOCAL_WINDOWS").as_deref() == Ok("1") {
        check_session(Scenario::WindowsService)
    }
}

#[test]
#[ignore = "needs a locally built Go v1.3 host with a loopback UDP echo service"]
fn windows_udp_and_diagnostics() {
    check_session(Scenario::Udp)
}

#[test]
#[ignore = "needs a locally built Go host offering only the legacy ALPN"]
fn windows_tcp_only_fallback() {
    check_session(Scenario::TcpOnly)
}
