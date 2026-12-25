//! Local hand-off to the installed Microsoft client. The file contains no credentials.
use anyhow::{Result, ensure};
use ring::rand::{SecureRandom, SystemRandom};
use std::{
    fs::{OpenOptions, remove_file},
    io::Write,
    net::{IpAddr, Ipv4Addr, SocketAddr},
    path::PathBuf,
};

pub struct ConnectionFile(PathBuf);

impl ConnectionFile {
    pub fn create(entry: SocketAddr) -> Result<Self> {
        ensure!(
            entry.ip() == IpAddr::V4(Ipv4Addr::LOCALHOST) && entry.port() >= 1024,
            "远程桌面入口必须是本机动态端口"
        );
        let mut random = [0u8; 16];
        SystemRandom::new()
            .fill(&mut random)
            .map_err(|_| anyhow::anyhow!("无法创建临时文件名"))?;
        let path =
            std::env::temp_dir().join(format!("RDP6-{:032x}.rdp", u128::from_be_bytes(random)));
        let mut options = OpenOptions::new();
        options.write(true).create_new(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            options.mode(0o600);
        }
        let mut out = options.open(&path)?;
        let file = Self(path);
        write!(
            out,
            "full address:s:{entry}\r\nprompt for credentials:i:1\r\n"
        )?;
        out.flush()?;
        Ok(file)
    }

    #[cfg(target_os = "macos")]
    pub fn open(&self) -> bool {
        use std::process::{Command, Stdio};
        // Pass a path directly, without a shell, to a named Microsoft RDP client.
        for (flag, name) in [
            ("-b", "com.microsoft.rdc.macos"),
            ("-a", "Microsoft Remote Desktop"),
            ("-a", "Windows App"),
        ] {
            if Command::new("/usr/bin/open")
                .args([flag, name])
                .arg(&self.0)
                .stdin(Stdio::null())
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .status()
                .is_ok_and(|status| status.success())
            {
                return true;
            }
        }
        false
    }
}

impl Drop for ConnectionFile {
    fn drop(&mut self) {
        let _ = remove_file(&self.0);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn local_file_lifecycle_and_contents() {
        let entry = "127.0.0.1:49953".parse().unwrap();
        let file = ConnectionFile::create(entry).unwrap();
        let path = file.0.clone();
        assert_eq!(
            std::fs::read_to_string(&path).unwrap(),
            "full address:s:127.0.0.1:49953\r\nprompt for credentials:i:1\r\n"
        );
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            assert_eq!(path.metadata().unwrap().permissions().mode() & 0o077, 0);
        }
        drop(file);
        assert!(!path.exists());
    }
    #[test]
    fn reject_nonlocal_or_reserved_ports() {
        for value in [
            "192.0.2.1:3389",
            "0.0.0.0:3389",
            "127.0.0.1:23",
            "[::]:3390",
            "127.0.0.1:0",
        ] {
            assert!(ConnectionFile::create(value.parse().unwrap()).is_err());
        }
    }
}
