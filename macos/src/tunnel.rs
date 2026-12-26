use crate::{
    diagnostics::{Dashboard, Monitor},
    pair::{self, Card, Invitation, PROBE},
    route::Route,
    tls, udp,
};
use anyhow::{Context, Result, bail, ensure};
use quinn::{
    AsyncUdpSocket, Connection, Endpoint, Runtime, TokioRuntime, UdpPoller,
    udp::{RecvMeta, Transmit},
};
use std::{
    io::{self, IoSliceMut},
    net::SocketAddr,
    pin::Pin,
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
        mpsc::Sender,
    },
    task::{Context as PollContext, Poll, ready},
    time::Duration,
};
use tokio::{
    io::AsyncWriteExt,
    net::TcpStream,
    sync::oneshot,
    task::JoinSet,
    time::{Instant, interval, timeout},
};

#[derive(Debug)]
pub enum Event {
    Status(String),
    Ready(SocketAddr),
    Stats(Dashboard),
    End(String),
}

#[derive(Debug)]
struct PeerOnly {
    inner: Arc<dyn AsyncUdpSocket>,
    host: SocketAddr,
    seen: AtomicBool,
}
impl AsyncUdpSocket for PeerOnly {
    fn create_io_poller(self: Arc<Self>) -> Pin<Box<dyn UdpPoller>> {
        self.inner.clone().create_io_poller()
    }
    fn try_send(&self, t: &Transmit<'_>) -> io::Result<()> {
        if t.destination != self.host {
            return Err(io::ErrorKind::PermissionDenied.into());
        }
        self.inner.try_send(t)
    }
    fn local_addr(&self) -> io::Result<SocketAddr> {
        self.inner.local_addr()
    }
    fn may_fragment(&self) -> bool {
        self.inner.may_fragment()
    }
    fn poll_recv(
        &self,
        cx: &mut PollContext,
        buf: &mut [IoSliceMut<'_>],
        meta: &mut [RecvMeta],
    ) -> Poll<io::Result<usize>> {
        for _ in 0..32 {
            let n = ready!(self.inner.poll_recv(cx, buf, meta))?;
            let mut keep = 0;
            for j in 0..n {
                let src = meta[j].addr;
                if src.ip() != self.host.ip() || src.port() != self.host.port() {
                    continue;
                }
                if &buf[j][..meta[j].len] == PROBE {
                    self.seen.store(true, Ordering::Relaxed);
                    continue;
                }
                meta[j].addr = self.host;
                if j != keep {
                    let len = meta[j].len;
                    let (before, after) = buf.split_at_mut(j);
                    before[keep][..len].copy_from_slice(&after[0][..len]);
                    meta.swap(keep, j);
                }
                keep += 1;
            }
            if keep > 0 {
                return Poll::Ready(Ok(keep));
            }
        }
        cx.waker().wake_by_ref();
        Poll::Pending
    }
}

fn notify(tx: &Sender<Event>, s: impl Into<String>) {
    let _ = tx.send(Event::Status(s.into()));
}
const SEC: Duration = Duration::from_secs(1);

pub async fn run(
    i: Invitation,
    host: Card,
    events: Sender<Event>,
    stop: oneshot::Receiver<()>,
) -> Result<()> {
    let peer = i.card.host(&host.code())?;
    let cfg = tls::config(&i, &peer)?;
    let addr = SocketAddr::V6(peer.addr);
    let probe_socket = i.socket.try_clone()?;
    let path = Arc::new(PeerOnly {
        inner: TokioRuntime.wrap_udp_socket(i.socket)?,
        host: addr,
        seen: AtomicBool::new(false),
    });
    let endpoint = Endpoint::new_with_abstract_socket(
        Default::default(),
        None,
        path.clone(),
        Arc::new(TokioRuntime),
    )?;
    let ttl = peer
        .until
        .min(i.card.until)
        .saturating_sub(pair::now())
        .min(120);
    let task = async {
        notify(&events, "正在打洞，请让 Windows 端也点击连接。");
        let attempts = async {
            let start = Instant::now();
            let mut pulses = interval(Duration::from_millis(400));
            let mut status = interval(2 * SEC);
            probe_socket
                .send_to(PROBE, addr)
                .context("无法发出 IPv6 数据，请检查网卡和路由")?;
            loop {
                let connector = endpoint.connect_with(cfg.clone(), addr, "rdp6.invalid")?;
                let attempt = timeout(5 * SEC, connector);
                tokio::pin!(attempt);
                loop {
                    tokio::select! {
                        _=pulses.tick()=>{let _=probe_socket.send_to(PROBE,addr);}
                        _=status.tick()=>{
                            let hint=if path.seen.load(Ordering::Relaxed){"已收到探测包，正在核对 Windows 身份"}else{"等待 Windows 被控端响应"};
                            notify(&events,format!("{hint} · {} 秒",start.elapsed().as_secs()));
                        }
                        result=&mut attempt=>{
                            match result{
                                Ok(Ok(conn))=>return Ok::<Connection,anyhow::Error>(conn),
                                Err(_)|Ok(Err(quinn::ConnectionError::TimedOut))=>break,
                                Ok(Err(err))=>bail!("身份验证未通过，请检查两端时间和连接码。{err}"),
                            }
                        }
                    }
                }
            }
        };
        let conn = timeout(ttl * SEC, attempts)
            .await
            .context("连接超时。请确认双方都已连接，并检查公网 IPv6 与 UDP 通行情况。")??;
        // Only bind the TCP port after the host has acknowledged our authenticated stream.
        timeout(8 * SEC, async {
            let (mut send, mut recv) = conn.open_bi().await?;
            send.write_all(&[1]).await?;
            send.finish()?;
            let mut reply = [0];
            recv.read_exact(&mut reply).await?;
            ensure!(reply == [1], "对端未确认 RDP6 协议");
            Ok::<_, anyhow::Error>(())
        })
        .await
        .context("Windows 端确认超时")?
        .context("Windows 端未接受本次配对")?;
        let route = Route::new(*i.card.addr.ip(), *peer.addr.ip());
        process(conn, &events, route).await
    };
    let result = tokio::select! {
        biased;
        _=stop=>Ok(()),
        r=task=>r
    };
    endpoint.close(0u32.into(), b"closed");
    let _ = timeout(Duration::from_millis(500), endpoint.wait_idle()).await;
    result
}

async fn process(conn: Connection, events: &Sender<Event>, route: Route) -> Result<()> {
    // macOS configures 127.0.0.1 by default; Windows uses a different loopback alias.
    let (listener, relay, mut local) =
        udp::bind(&conn).await.context("无法创建本机远程桌面入口")?;
    let entry = listener.local_addr()?;
    // A full IPv4 UDP buffer avoids platform-specific truncation errors.
    // udp::Client applies the smaller desktop limit before forwarding.
    let mut buf = vec![0u8; u16::MAX as usize];
    events.send(Event::Ready(entry))?;
    let mut tasks = JoinSet::new();
    let mut stats = tokio::time::interval_at(Instant::now() + SEC, SEC);
    stats.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
    let mut monitor = Monitor::new(&conn, route);
    let mut exchange = conn.max_datagram_size().is_some();
    let mut idle = Instant::now();
    loop {
        tokio::select! {
            _=conn.closed()=>bail!("Windows 端已断开或网络超时。请双方重新配对。"),
            packet=conn.read_datagram(), if exchange=>match packet {
                Ok(b) if b.starts_with(b"R6U1")=>{
                    if let Some(socket)=local.as_ref(){
                        udp::receive(&relay,socket,&b).await;
                    }
                },
                Ok(b)=>monitor.receive(&b),
                Err(_)=>{exchange=false;local=None;relay.lock().unwrap().fail();},
            },
            datagram=async{local.as_ref().unwrap().recv_from(&mut buf).await},if local.is_some()=>match datagram{
                Ok((n,src))=>relay.lock().unwrap().send(&conn,src,&buf[..n]),
                Err(_)=>{local=None;relay.lock().unwrap().fail();},
            },
            _=stats.tick()=>{
                let mut d=monitor.tick(&conn,!tasks.is_empty());
                d.udp=relay.lock().unwrap().snapshot(std::time::Instant::now());
                let _=events.send(Event::Stats(d));
                if tasks.is_empty() && idle.elapsed()>=300*SEC{bail!("5 分钟内没有桌面连接，隧道已自动关闭。")}
            }
            result=listener.accept()=>{
                let(tcp,src)=result?;
                if tasks.len()>=3 || !src.ip().is_loopback(){drop(tcp);continue}
                tasks.spawn(forward(conn.clone(),tcp,events.clone(),relay.clone()));
            }
            Some(result)=tasks.join_next(),if !tasks.is_empty()=>{
                if tasks.is_empty(){
                    idle=Instant::now();
                    match result{
                        Ok(Ok(_))=>notify(events,"桌面已关闭，5 分钟内可点击「打开远程桌面」重新连接。"),
                        _=>notify(events,"隧道仍在，桌面服务连接中断。请检查 Windows 远程桌面和登录权限。")
                    }
                }
            }
        }
    }
}
async fn forward(
    conn: Connection,
    mut tcp: TcpStream,
    events: Sender<Event>,
    relay: udp::Shared,
) -> Result<()> {
    tcp.set_nodelay(true)?;
    let (mut tx, mut rx) = timeout(8 * SEC, async {
        let (mut tx, mut rx) = conn.open_bi().await?;
        tx.write_all(&[2]).await?;
        let mut ok = [0];
        rx.read_exact(&mut ok).await?;
        ensure!(ok == [1], "Windows 端的远程桌面服务没有响应");
        Ok::<_, anyhow::Error>((tx, rx))
    })
    .await??;
    let _lease = udp::begin(&relay, tx.id().index());
    notify(
        &events,
        "已连接 Windows 远程桌面，使用期间请保持 RDP6 运行。",
    );
    let (mut read, mut write) = tcp.split();
    let out = async {
        tokio::io::copy(&mut read, &mut tx).await?;
        tx.finish()?;
        Ok::<_, anyhow::Error>(())
    };
    let incoming = async {
        tokio::io::copy(&mut rx, &mut write).await?;
        write.shutdown().await?;
        Ok::<_, anyhow::Error>(())
    };
    tokio::pin!(out, incoming);
    tokio::select! {
        r=&mut out=>{r?;timeout(30*SEC,incoming).await??;}
        r=&mut incoming=>{r?;timeout(30*SEC,out).await??;}
    }
    Ok(())
}

pub fn spawn(i: Invitation, host: Card) -> (std::sync::mpsc::Receiver<Event>, oneshot::Sender<()>) {
    let (tx, rx) = std::sync::mpsc::channel();
    let (signal, stop) = oneshot::channel();
    std::thread::spawn(move || {
        let result = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .map_err(anyhow::Error::from)
            .and_then(|rt| rt.block_on(run(i, host, tx.clone(), stop)));
        let reason = match result {
            Ok(()) => "本次连接已结束。".into(),
            Err(e) => format!("{e}"),
        };
        let _ = tx.send(Event::End(reason));
    });
    (rx, signal)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::{Ipv6Addr, UdpSocket};
    #[test]
    fn probe_uses_advertised_port_and_cancel_releases_socket() {
        #[cfg(target_os = "macos")]
        let interface = Some(
            get_if_addrs::get_if_addrs()
                .unwrap()
                .into_iter()
                .find(|a| a.ip() == std::net::IpAddr::V6(Ipv6Addr::LOCALHOST))
                .and_then(|a| a.index)
                .expect("IPv6 loopback interface"),
        );
        #[cfg(not(target_os = "macos"))]
        let interface = None;
        let client = Invitation::new(Ipv6Addr::LOCALHOST, interface).unwrap();
        let announced = client.card.addr;
        let mut server = Invitation::new(Ipv6Addr::LOCALHOST, None).unwrap();
        server.card.side = b'H';
        server.socket.set_nonblocking(false).unwrap();
        server.socket.set_read_timeout(Some(3 * SEC)).unwrap();
        let (events, cancel) = spawn(client, server.card);
        let mut buf = [0u8; 1600];
        let mut found = false;
        for _ in 0..12 {
            let (len, peer) = server.socket.recv_from(&mut buf).unwrap();
            assert_eq!(peer.ip(), *announced.ip());
            assert_eq!(peer.port(), announced.port());
            if &buf[..len] == PROBE {
                found = true;
                break;
            }
        }
        assert!(found);
        cancel.send(()).unwrap();
        loop {
            match events.recv_timeout(3 * SEC).unwrap() {
                Event::Ready(_) => panic!("missing an authenticated host"),
                Event::End(_) => break,
                _ => {}
            }
        }
        UdpSocket::bind(announced).unwrap();
    }
}
