#[cfg(target_os = "macos")]
mod ui;

#[cfg(target_os = "macos")]
fn main() {
    ui::run(std::env::args_os().nth(1).as_deref() == Some(std::ffi::OsStr::new("--ui-smoke")));
}

#[cfg(not(target_os = "macos"))]
fn main() {
    eprintln!("RDP6 的图形界面需要 macOS。Windows 请运行 RDP6.exe。");
    std::process::exit(1);
}
