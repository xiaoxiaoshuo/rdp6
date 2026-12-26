//! AppKit controls stay on the main thread. Only the network worker owns the UDP socket after consent.
use objc2::{
    DefinedClass, MainThreadOnly, define_class, msg_send, rc::Retained, runtime::ProtocolObject,
    sel,
};
use objc2_app_kit::{
    NSApplication, NSApplicationActivationPolicy, NSApplicationDelegate, NSBackingStoreType, NSBox,
    NSBoxType, NSButton, NSColor, NSControl, NSFont, NSMenu, NSPasteboard, NSPasteboardTypeString,
    NSPopUpButton, NSTextField, NSView, NSWindow, NSWindowDelegate, NSWindowStyleMask,
};
use objc2_foundation::{
    MainThreadMarker, NSNotification, NSObject, NSObjectProtocol, NSPoint, NSRect, NSSize,
    NSString, NSTimer,
};
use rdp6_mac::{
    diagnostics::Dashboard,
    pair::{self, Adapter, Card, Invitation},
    rdp::ConnectionFile,
    tunnel::{self, Event},
};
use std::{
    cell::{OnceCell, RefCell},
    net::{Ipv6Addr, SocketAddr},
    sync::mpsc::{Receiver, TryRecvError},
};
use tokio::sync::oneshot;

const WIDTH: f64 = 748.;
const HEIGHT: f64 = 526.;
const CHANGE: isize = 1;
const REFRESH: isize = 2;
const COPY: isize = 3;
const PASTE: isize = 4;
const CONNECT: isize = 5;
const DISCONNECT: isize = 6;
const COPY_ENTRY: isize = 7;
const OPEN: isize = 8;
const COPY_STATS: isize = 9;

fn ns(s: &str) -> Retained<NSString> {
    NSString::from_str(s)
}
fn rect(x: f64, top: f64, w: f64, h: f64) -> NSRect {
    NSRect::new(NSPoint::new(x, HEIGHT - top - h), NSSize::new(w, h))
}
fn set(field: &NSTextField, value: &str) {
    if field.stringValue().to_string() != value {
        field.setStringValue(&ns(value));
    }
}
fn copy(value: &str) -> bool {
    if value.is_empty() {
        return false;
    }
    let board = NSPasteboard::generalPasteboard();
    board.clearContents();
    // SAFETY: exported immutable string constant supplied by the linked AppKit framework.
    board.setString_forType(&ns(value), unsafe { NSPasteboardTypeString })
}

type Text = Retained<NSTextField>;
type Button = Retained<NSButton>;
struct Controls {
    window: Retained<NSWindow>,
    pair_views: Vec<Retained<NSView>>,
    online_views: Vec<Retained<NSView>>,
    metrics: Vec<Text>,
    here: Text,
    there: Text,
    relation: Text,
    estimate: Text,
    range: Text,
    uptime: Text,
    advice: Text,
    detail: Text,
    copy_stats: Button,
    interfaces: Retained<NSPopUpButton>,
    refresh: Button,
    mine: Text,
    copy: Button,
    ttl: Text,
    theirs: Text,
    paste: Button,
    digits: Text,
    hint: Text,
    connect: Button,
    disconnect: Button,
    status: Text,
    stats: Text,
    entry: Text,
    copy_entry: Button,
    open: Button,
}

impl Controls {
    fn build(owner: &Delegate) -> Self {
        let mtm = owner.mtm();
        // SAFETY: the window is owned by the delegate and automatic release on close is disabled.
        let window = unsafe {
            let w = NSWindow::initWithContentRect_styleMask_backing_defer(
                NSWindow::alloc(mtm),
                rect(0., 0., WIDTH, HEIGHT),
                NSWindowStyleMask::Titled
                    | NSWindowStyleMask::Closable
                    | NSWindowStyleMask::Miniaturizable,
                NSBackingStoreType::Buffered,
                false,
            );
            w.setReleasedWhenClosed(false);
            w
        };
        window.setTitle(&ns("RDP6  ·  Mac 控制端"));
        window.setDelegate(Some(ProtocolObject::from_ref(owner)));
        let view = window.contentView().expect("AppKit content view");
        let label = |title: &str, frame: NSRect, size: f64, bold: bool| {
            let text = NSTextField::labelWithString(&ns(title), mtm);
            text.setFrame(frame);
            if bold {
                text.setFont(Some(&NSFont::boldSystemFontOfSize(size)));
            } else {
                text.setFont(Some(&NSFont::systemFontOfSize(size)));
            }
            view.addSubview(&text);
            text
        };
        let muted = |title: &str, frame: NSRect| {
            let t = label(title, frame, 12., false);
            t.setTextColor(Some(&NSColor::secondaryLabelColor()));
            t
        };
        let line = |top: f64| {
            let sep = NSBox::initWithFrame(NSBox::alloc(mtm), rect(28., top, 692., 5.));
            sep.setBoxType(NSBoxType::Separator);
            view.addSubview(&sep);
        };
        let field = |top: f64, width: f64, placeholder: &str, editable: bool| {
            let text = NSTextField::textFieldWithString(&ns(""), mtm);
            text.setFrame(rect(28., top, width, 25.));
            text.setFont(NSFont::userFixedPitchFontOfSize(11.).as_deref());
            text.setUsesSingleLineMode(true);
            text.setEditable(editable);
            text.setSelectable(true);
            text.setPlaceholderString(Some(&ns(placeholder)));
            view.addSubview(&text);
            text
        };
        let button = |tag: isize, title: &str, x: f64, top: f64, width: f64| {
            // SAFETY: clicked: is an action taking the sending NSControl. The delegate outlives its controls.
            let b = unsafe {
                NSButton::buttonWithTitle_target_action(
                    &ns(title),
                    Some(owner),
                    Some(sel!(clicked:)),
                    mtm,
                )
            };
            b.setTag(tag);
            b.setFrame(rect(x, top, width, 32.));
            view.addSubview(&b);
            b
        };

        // The two pages share the window, disconnect button and local RDP controls.
        let views_since = |start| {
            let items = view.subviews();
            (start..items.count())
                .map(|i| items.objectAtIndex(i))
                .collect::<Vec<_>>()
        };
        let initial = view.subviews().count();
        label(
            "连接 Windows 远程桌面",
            rect(26., 20., 480., 34.),
            23.,
            true,
        );
        muted("RDP6  v1.3.0 测试版  ·  IPv6", rect(527., 29., 198., 20.));
        muted(
            "请让 Windows 一侧打开 RDP6，选择「被控端」。两边都需要公网 IPv6。",
            rect(27., 57., 690., 21.),
        );
        label("本机网卡", rect(27., 94., 84., 23.), 13., true);
        let interfaces = NSPopUpButton::initWithFrame_pullsDown(
            NSPopUpButton::alloc(mtm),
            rect(107., 87., 489., 32.),
            false,
        );
        interfaces.setTag(CHANGE);
        // SAFETY: this target implements clicked: and is retained for the application's lifetime.
        unsafe {
            interfaces.setTarget(Some(owner));
            interfaces.setAction(Some(sel!(clicked:)));
        }
        view.addSubview(&interfaces);
        let refresh = button(REFRESH, "刷新并换码", 600., 87., 124.);

        line(128.);
        label(
            "1    把本机码私发给对方",
            rect(27., 146., 340., 21.),
            14.,
            true,
        );
        let ttl = muted("", rect(480., 147., 240., 21.));
        let mine = field(173., 564., "等待可用的 IPv6 地址", false);
        let copy = button(COPY, "复制本机码", 600., 170., 124.);
        label(
            "2    填入 Windows 被控端的连接码",
            rect(27., 216., 460., 21.),
            14.,
            true,
        );
        let theirs = field(243., 564., "粘贴 R6- 开头的完整连接码", true);
        let paste = button(PASTE, "粘贴对方码", 600., 240., 124.);
        label(
            "3    通话核对 8 位数字",
            rect(27., 286., 290., 21.),
            14.,
            true,
        );
        let digits = label("----  ----", rect(27., 310., 212., 36.), 26., true);
        digits.setTextColor(Some(&NSColor::systemBlueColor()));
        let hint = muted("数字一致后，两边都点击连接。", rect(242., 319., 311., 22.));
        let connect = button(CONNECT, "数字一致，连接", 558., 309., 166.);
        let pair_views = views_since(initial);
        let online_start = view.subviews().count();

        label("连接诊断", rect(26., 10., 130., 34.), 23., true);
        let uptime = muted("", rect(159., 19., 341., 20.));
        muted("RDP6  v1.3.0 测试版  ·  IPv6", rect(527., 19., 198., 20.));
        let here = label("", rect(27., 46., 210., 22.), 13., true);
        let there = label("", rect(243., 46., 210., 22.), 13., true);
        let relation = label("", rect(463., 46., 79., 22.), 13., true);
        relation.setTextColor(Some(&NSColor::systemBlueColor()));
        let estimate = label("", rect(544., 46., 181., 22.), 13., true);
        let source = ns(
            "按 IPv6 离线估算。同城范围取自区县间距，跨城约为两地中心直线距离，省级范围误差较大。\nIP Geolocation by DB-IP (https://db-ip.com) · GeoNames · ip2region",
        );
        for item in [&here, &there, &relation, &estimate] {
            item.setToolTip(Some(&source));
        }
        let mut metrics = Vec::with_capacity(12);
        let column = |i: usize| 27. + 175. * i as f64;
        for (i, name) in ["往返延迟", "稳定基线", "近 10 秒波动", "主机输出帧率"]
            .iter()
            .enumerate()
        {
            muted(name, rect(column(i), 76., 166., 20.));
            let value = label("—", rect(column(i), 96., 166., 31.), 21., true);
            if i == 0 {
                value.setTextColor(Some(&NSColor::systemBlueColor()))
            }
            metrics.push(value);
        }
        line(127.);
        for (i, name) in [
            "上行",
            "下行",
            "已发送",
            "已接收",
            "画面丢包",
            "操作丢包",
            "主机编码",
            "高于基线",
        ]
        .iter()
        .enumerate()
        {
            let x = column(i % 4);
            let top = 140. + 29. * (i / 4) as f64;
            muted(name, rect(x, top, 56., 22.));
            metrics.push(label("—", rect(x + 56., top - 1., 116., 23.), 13., true));
        }
        let range = muted("", rect(27., 201., 692., 22.));
        line(231.);
        let advice = label("正在采样", rect(27., 244., 686., 25.), 16., true);
        let detail = label("", rect(27., 272., 686., 23.), 13., false);
        let copy_stats = button(COPY_STATS, "复制诊断", 22., 309., 130.);
        muted(
            "含运营商和估距，不含地区名、地址或连接码",
            rect(163., 319., 363., 21.),
        );
        let online_views = views_since(online_start);
        for widget in &online_views {
            widget.setHidden(true);
        }
        let disconnect = button(DISCONNECT, "断开连接", 558., 309., 166.);
        disconnect.setHidden(true);
        line(363.);
        let status = label("", rect(27., 379., 692., 39.), 13., true);
        status.setMaximumNumberOfLines(2);
        let stats = muted("", rect(27., 415., 690., 20.));
        let entry = field(448., 327., "连接后显示本机入口", false);
        entry.setFont(NSFont::userFixedPitchFontOfSize(14.).as_deref());
        let copy_entry = button(COPY_ENTRY, "复制入口", 363., 445., 138.);
        let open = button(OPEN, "打开远程桌面", 505., 445., 219.);
        muted(
            "若没有自动打开，请在微软远程桌面中添加电脑，PC 名称填写上方的完整本机入口。",
            rect(27., 487., 700., 21.),
        );
        window.center();
        Self {
            window,
            pair_views,
            online_views,
            metrics,
            here,
            there,
            relation,
            estimate,
            range,
            uptime,
            advice,
            detail,
            copy_stats,
            interfaces,
            refresh,
            mine,
            copy,
            ttl,
            theirs,
            paste,
            digits,
            hint,
            connect,
            disconnect,
            status,
            stats,
            entry,
            copy_entry,
            open,
        }
    }

    fn raw_peer(&self) -> String {
        match self.theirs.currentEditor() {
            Some(editor) => editor.string().to_string(),
            None => self.theirs.stringValue().to_string(),
        }
    }

    fn page(&self, online: bool) {
        for widget in &self.pair_views {
            widget.setHidden(online);
        }
        for widget in &self.online_views {
            widget.setHidden(!online);
        }
        self.copy_stats.setEnabled(false);
        if online {
            for field in &self.metrics {
                set(field, "—");
            }
            set(&self.here, "正在离线识别网络…");
            for text in [&self.there, &self.relation, &self.estimate, &self.range] {
                set(text, "");
            }
            set(&self.uptime, "已连接  00:00:00");
            self.uptime.setToolTip(None);
            set(&self.advice, "正在采样");
            self.advice.setTextColor(Some(&NSColor::systemBlueColor()));
            set(&self.detail, "每秒更新一次。样本不足的项目显示为横线。");
        }
    }

    fn show_data(&self, d: &Dashboard) {
        set(
            &self.uptime,
            &format!("已连接  {}   ·   {}", d.elapsed_text(), d.udp.mode),
        );
        self.uptime.setToolTip(Some(&ns(&format!(
            "{}\n双向收发仅表示观察到 UDP 流量。实际传输由微软远程桌面协商。",
            d.udp.summary()
        ))));
        set(&self.here, &format!("本机  {}", d.route.here.caption()));
        set(&self.there, &format!("对端  {}", d.route.there.caption()));
        set(&self.relation, d.route.relation());
        set(
            &self.estimate,
            &format!("估距  {}", d.route.distance(&d.band)),
        );
        let mut values = d.values();
        let interval = if d.band.count >= 10 {
            format!(
                "{:.1}–{:.1} ms",
                d.band.low.as_secs_f64() * 1000.,
                d.band.high.as_secs_f64() * 1000.
            )
        } else {
            "—".into()
        };
        set(
            &self.range,
            &format!(
                "最低  {}      低延迟区间  {interval}      近 60 秒有效样本  {}      地区及距离均为离线粗估",
                values[1], d.band.count
            ),
        );
        values[1] = d.band.label();
        values[11] = d.above_baseline();
        for (field, value) in self.metrics.iter().zip(values) {
            set(field, &value);
        }
        set(&self.stats, &d.graphics_text());
        self.copy_stats.setEnabled(true);
        let (title, detail, warn) = d.advice();
        set(&self.advice, title);
        let color = if warn {
            NSColor::systemOrangeColor()
        } else {
            NSColor::systemBlueColor()
        };
        self.advice.setTextColor(Some(&color));
        set(&self.detail, detail);
    }

    fn pairing(&self, active: bool) {
        self.page(false);
        self.interfaces.setEnabled(active);
        self.refresh.setEnabled(active);
        self.theirs.setEnabled(active);
        self.paste.setEnabled(active);
        self.connect.setHidden(!active);
        self.connect.setEnabled(false);
        self.disconnect.setHidden(active);
        self.disconnect.setEnabled(!active);
        self.copy.setEnabled(false);
        self.open.setEnabled(false);
        self.copy_entry.setEnabled(false);
        set(&self.entry, "");
        set(&self.stats, "");
    }
}

#[derive(Default)]
struct Model {
    adapters: Vec<Adapter>,
    invitation: Option<Invitation>,
    verified: Option<Card>,
    events: Option<Receiver<Event>>,
    cancel: Option<oneshot::Sender<()>>,
    entry: Option<SocketAddr>,
    file: Option<ConnectionFile>,
    dashboard: Option<Dashboard>,
}

impl Model {
    fn refresh(&mut self, ui: &Controls) {
        if self.events.is_some() {
            return;
        }
        ui.interfaces.removeAllItems();
        self.adapters = pair::adapters().unwrap_or_default();
        for a in &self.adapters {
            ui.interfaces.addItemWithTitle(&ns(&a.label));
        }
        if self.adapters.is_empty() {
            ui.interfaces.addItemWithTitle(&ns("未找到可用的公网 IPv6"));
        }
        ui.interfaces.selectItemAtIndex(0);
        self.generate(ui);
    }

    fn generate(&mut self, ui: &Controls) {
        if self.events.is_some() {
            return;
        }
        self.clear(ui);
        let Some(adapter) = self
            .adapters
            .get(ui.interfaces.indexOfSelectedItem() as usize)
        else {
            set(
                &ui.status,
                "未找到公网 IPv6。请检查宽带和路由器的 IPv6 设置，再点「刷新并换码」。",
            );
            return;
        };
        match Invitation::new(adapter.ip, adapter.id) {
            Ok(invite) => {
                set(&ui.mine, &invite.card.code());
                self.invitation = Some(invite);
                self.validate(ui);
                set(&ui.status, "等待配对。请通过可信的私聊渠道交换连接码。");
            }
            Err(error) => set(&ui.status, &error.to_string()),
        }
    }

    fn clear(&mut self, ui: &Controls) {
        self.file = None;
        self.entry = None;
        self.verified = None;
        self.invitation = None;
        self.cancel = None;
        self.events = None;
        self.dashboard = None;
        // End in-progress field editing before switching pages or replacing codes.
        ui.window.makeFirstResponder(None);
        ui.pairing(true);
        for field in [&ui.mine, &ui.theirs, &ui.ttl] {
            set(field, "");
        }
        set(&ui.digits, "----  ----");
        set(&ui.hint, "数字一致后，两边都点击连接。");
    }

    fn validate(&mut self, ui: &Controls) {
        let Some(local) = &self.invitation else {
            return;
        };
        let seconds = local.card.until.saturating_sub(pair::now());
        if seconds == 0 {
            self.invitation = None;
            self.verified = None;
            set(&ui.mine, "");
            set(&ui.ttl, "已过期");
            set(&ui.hint, "请点「刷新并换码」重新配对。");
            set(&ui.digits, "----  ----");
            set(&ui.status, "本机码已过期，请重新生成并交换新码。");
            ui.copy.setEnabled(false);
            ui.connect.setEnabled(false);
            return;
        }
        ui.copy.setEnabled(true);
        set(
            &ui.ttl,
            &format!("本机码有效期剩余  {:02}:{:02}", seconds / 60, seconds % 60),
        );
        let raw = ui.raw_peer();
        match local.card.host(&raw) {
            Ok(host) => {
                set(&ui.digits, &local.card.digits(&host));
                set(&ui.hint, "通话核对一致后，请双方点击连接。");
                self.verified = Some(host);
            }
            Err(error) => {
                let message = error.to_string();
                set(&ui.digits, "----  ----");
                set(
                    &ui.hint,
                    if raw.trim().is_empty() {
                        "请先填写 Windows 被控端的连接码。"
                    } else {
                        &message
                    },
                );
                self.verified = None;
            }
        }
        ui.connect.setEnabled(self.verified.is_some());
    }

    fn connect(&mut self, ui: &Controls) {
        if self.events.is_some() {
            return;
        }
        // Re-parse at click time. A paste or edit between timer ticks must never
        // silently change the key the user just compared over the phone.
        let previous = self.verified.clone();
        self.validate(ui);
        if self.verified.is_none() || self.verified != previous {
            set(&ui.status, "连接码已变更，请再次核对双方显示的数字。");
            return;
        }
        let (Some(local), Some(host)) = (self.invitation.take(), self.verified.take()) else {
            return;
        };
        ui.window.makeFirstResponder(None);
        ui.pairing(false);
        set(&ui.ttl, "本次配对码已使用");
        set(&ui.hint, "等待 Windows 被控端确认授权。");
        set(&ui.status, "正在建立加密连接…");
        let (events, cancel) = tunnel::spawn(local, host);
        self.events = Some(events);
        self.cancel = Some(cancel);
    }

    fn stop(&mut self) {
        if let Some(cancel) = self.cancel.take() {
            let _ = cancel.send(());
        }
        self.file = None;
        self.entry = None;
        self.dashboard = None;
    }

    fn open(&mut self, ui: &Controls) {
        let Some(addr) = self.entry else { return };
        if self.file.is_none() {
            self.file = ConnectionFile::create(addr).ok();
        }
        if self.file.as_ref().is_some_and(ConnectionFile::open) {
            set(
                &ui.status,
                "已请求打开微软远程桌面。请在微软应用中登录 Windows。",
            );
        } else {
            set(
                &ui.status,
                "隧道已连接。请复制下方入口，在已安装的微软远程桌面中手动添加电脑。",
            );
        }
    }

    fn clicked(&mut self, ui: &Controls, tag: isize) {
        match tag {
            CHANGE => self.generate(ui),
            REFRESH => self.refresh(ui),
            COPY => {
                self.validate(ui);
                if let Some(i) = &self.invitation {
                    set(
                        &ui.status,
                        if copy(&i.card.code()) {
                            "已复制本机码，请私发给对方。"
                        } else {
                            "请选中本机码后按 ⌘C 复制。"
                        },
                    );
                }
            }
            PASTE if self.events.is_none() => {
                // SAFETY: exported AppKit string constant. Clipboard is read only on this button.
                let pasted = NSPasteboard::generalPasteboard()
                    .stringForType(unsafe { NSPasteboardTypeString });
                let raw = pasted.map(|s| s.to_string()).unwrap_or_default();
                let code: String = raw
                    .chars()
                    .filter(|c| !c.is_whitespace())
                    .take(513)
                    .collect();
                if !code.starts_with("R6-") || code.len() > 512 {
                    set(
                        &ui.status,
                        "剪贴板中没有可用的 R6- 连接码。请重新复制对方的码。",
                    );
                    return;
                }
                ui.window.makeFirstResponder(None);
                set(&ui.theirs, &code);
                self.validate(ui);
                set(
                    &ui.status,
                    if self.verified.is_some() {
                        "请用电话等独立渠道核对数字，数字不一致时请停止。"
                    } else {
                        "请检查上方的连接码提示。"
                    },
                );
            }
            CONNECT => self.connect(ui),
            DISCONNECT => {
                self.stop();
                ui.disconnect.setEnabled(false);
                ui.copy_stats.setEnabled(false);
                ui.open.setEnabled(false);
                ui.copy_entry.setEnabled(false);
                set(&ui.status, "正在断开连接…");
            }
            COPY_STATS => {
                if let Some(d) = &self.dashboard {
                    set(
                        &ui.status,
                        if copy(&d.summary()) {
                            "已复制统计和建议，未包含地址、连接码或账户。"
                        } else {
                            "无法复制诊断，请重试。"
                        },
                    );
                }
            }
            COPY_ENTRY => {
                if let Some(addr) = self.entry {
                    set(
                        &ui.status,
                        if copy(&addr.to_string()) {
                            "本机入口已复制，请将它填入微软远程桌面中的 PC 名称。"
                        } else {
                            "请选择本机入口后按 ⌘C 复制。"
                        },
                    );
                }
            }
            OPEN => self.open(ui),
            _ => {}
        }
    }

    fn tick(&mut self, ui: &Controls) {
        if self.events.is_none() {
            self.validate(ui);
            return;
        }
        while let Some(events) = &self.events {
            let event = match events.try_recv() {
                Ok(event) => event,
                Err(TryRecvError::Empty) => break,
                Err(TryRecvError::Disconnected) => Event::End("网络任务已停止。".into()),
            };
            if self.cancel.is_none() && !matches!(&event, Event::End(_)) {
                continue;
            }
            match event {
                Event::Status(msg) => set(&ui.status, &msg),
                Event::Ready(addr) => {
                    self.entry = Some(addr);
                    ui.page(true);
                    set(&ui.hint, "双方身份已验证。");
                    set(&ui.entry, &addr.to_string());
                    ui.copy_entry.setEnabled(true);
                    ui.open.setEnabled(true);
                    self.open(ui);
                }
                Event::Stats(d) => {
                    ui.show_data(&d);
                    self.dashboard = Some(d);
                }
                Event::End(reason) => {
                    self.clear(ui);
                    set(&ui.status, &reason);
                    set(
                        &ui.stats,
                        "要重新连接，请点「刷新并换码」，与 Windows 被控端交换新码。",
                    );
                    break;
                }
            }
        }
    }
}

struct State {
    ui: OnceCell<Controls>,
    model: RefCell<Model>,
    smoke: bool,
}

// The smoke test deliberately uses only ephemeral loopback identities. It never
// reads the clipboard, launches another application, or contacts the Internet.
fn smoke_setup(ui: &Controls, model: &mut Model) {
    let local = Invitation::new(Ipv6Addr::LOCALHOST, None).unwrap();
    let mut host = Invitation::new(Ipv6Addr::LOCALHOST, None).unwrap();
    host.card.side = b'H';
    ui.interfaces
        .addItemWithTitle(&ns("lo0     ::1     ·     本机测试"));
    ui.interfaces.selectItemAtIndex(0);
    ui.pairing(false);
    ui.page(true);
    assert!(ui.theirs.isHidden() && !ui.estimate.isHidden() && !ui.disconnect.isHidden());
    assert_eq!(ui.metrics.len(), 12);
    for item in [&ui.here, &ui.there, &ui.relation, &ui.estimate, &ui.range] {
        assert!(!item.isHidden() && !item.isEditable());
    }
    ui.pairing(true);
    assert!(ui.estimate.isHidden() && !ui.theirs.isHidden());
    set(&ui.mine, &local.card.code());
    set(&ui.theirs, &host.card.code());
    let expected = local.card.digits(&host.card);
    model.invitation = Some(local);
    model.validate(ui);
    assert_eq!(ui.digits.stringValue().to_string(), expected);
    assert!(ui.connect.isEnabled() && !ui.open.isEnabled());
    set(&ui.status, "本机测试使用临时示例码，未连接任何远程电脑。");
}

define_class!(
    // SAFETY: NSObject has no special subclass requirements. All ivars are main-thread-only.
    #[unsafe(super = NSObject)]
    #[thread_kind = MainThreadOnly]
    #[ivars = State]
    struct Delegate;

    unsafe impl NSObjectProtocol for Delegate {}

    unsafe impl NSApplicationDelegate for Delegate {
        #[unsafe(method(applicationDidFinishLaunching:))]
        fn launched(&self,_:&NSNotification) {
            let app=NSApplication::sharedApplication(self.mtm());
            let ui=self.ivars().ui.get_or_init(||Controls::build(self));
            {
                let mut model=self.ivars().model.borrow_mut();
                if self.ivars().smoke {smoke_setup(ui,&mut model);}
                else {model.refresh(ui);}
            }
            ui.window.makeKeyAndOrderFront(None);
            #[allow(deprecated)]
            app.activateIgnoringOtherApps(true);
            // SAFETY: poll: has the signature required by NSTimer. The run loop retains the timer.
            let _timer=unsafe{NSTimer::scheduledTimerWithTimeInterval_target_selector_userInfo_repeats(
                0.25,self,sel!(poll:),None,true
            )};
        }

        #[unsafe(method(applicationWillTerminate:))]
        fn terminating(&self,_:&NSNotification) {
            if let Ok(mut state)=self.ivars().model.try_borrow_mut(){state.stop();}
        }
    }

    unsafe impl NSWindowDelegate for Delegate {
        #[unsafe(method(windowWillClose:))]
        fn closing(&self,_:&NSNotification) {
            if let Ok(mut state)=self.ivars().model.try_borrow_mut(){state.stop();}
            NSApplication::sharedApplication(self.mtm()).terminate(None);
        }
    }

    impl Delegate {
        #[unsafe(method(clicked:))]
        fn clicked(&self,sender:&NSControl) {
            if self.ivars().smoke{return}
            if let (Some(ui),Ok(mut model))=(self.ivars().ui.get(),self.ivars().model.try_borrow_mut()) {
                model.clicked(ui,sender.tag());
            }
        }
        #[unsafe(method(poll:))]
        fn tick(&self,_:&NSTimer) {
            let Some(ui)=self.ivars().ui.get() else {return};
            if self.ivars().smoke {
                assert!(ui.window.isVisible());
                println!("RDP6 UI OK: native AppKit window, local pairing and confirmation state");
                if let Some(path)=std::env::var_os("RDP6_UI_PREVIEW"){
                    let content=ui.window.contentView().unwrap();
                    let pdf=content.dataWithPDFInsideRect(content.bounds());
                    std::fs::write(path,pdf.to_vec()).unwrap();
                }
                NSApplication::sharedApplication(self.mtm()).terminate(None);
                return;
            }
            if let Ok(mut model)=self.ivars().model.try_borrow_mut(){model.tick(ui);}
        }
    }
);

fn menu(app: &NSApplication, mtm: MainThreadMarker) {
    let bar = NSMenu::new(mtm);
    // SAFETY: standard menu actions take one sender. AppKit finds the first responder.
    unsafe {
        for (title, entries) in [
            ("RDP6", vec![("退出 RDP6", sel!(terminate:), "q")]),
            (
                "编辑",
                vec![
                    ("剪切", sel!(cut:), "x"),
                    ("复制", sel!(copy:), "c"),
                    ("粘贴", sel!(paste:), "v"),
                    ("全选", sel!(selectAll:), "a"),
                ],
            ),
        ] {
            let item = bar.addItemWithTitle_action_keyEquivalent(&ns(title), None, &ns(""));
            let sub = NSMenu::initWithTitle(NSMenu::alloc(mtm), &ns(title));
            for (label, action, key) in entries {
                sub.addItemWithTitle_action_keyEquivalent(&ns(label), Some(action), &ns(key));
            }
            item.setSubmenu(Some(&sub));
        }
    }
    app.setMainMenu(Some(&bar));
}

pub fn run(smoke: bool) {
    let mtm = MainThreadMarker::new().expect("AppKit requires the main thread");
    let app = NSApplication::sharedApplication(mtm);
    let allocated = Delegate::alloc(mtm).set_ivars(State {
        ui: OnceCell::new(),
        model: RefCell::new(Model::default()),
        smoke,
    });
    // SAFETY: initialize the allocated NSObject subclass before exposing it to AppKit.
    let delegate: Retained<Delegate> = unsafe { msg_send![super(allocated), init] };
    app.setDelegate(Some(ProtocolObject::from_ref(&*delegate)));
    app.setActivationPolicy(NSApplicationActivationPolicy::Regular);
    menu(&app, mtm);
    app.run();
}
