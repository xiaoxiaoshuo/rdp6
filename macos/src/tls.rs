//! One connection, one peer key obtained out of band. No blanket certificate acceptance.
use crate::pair::{ALPN, Card, Invitation, UDP_ALPN};
use anyhow::Result;
use quinn::{ClientConfig, TransportConfig, crypto::rustls::QuicClientConfig};
use rustls::{
    DigitallySignedStruct, Error, SignatureScheme,
    client::danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier},
    pki_types::{CertificateDer, PrivatePkcs8KeyDer, ServerName, UnixTime},
};
use std::{sync::Arc, time::Duration};
use x509_parser::prelude::{ASN1Time, parse_x509_certificate};

// Keep the same ring provider as quinn and rcgen on Catalina.
#[allow(deprecated)]
fn provider() -> rustls::crypto::CryptoProvider {
    rustls::crypto::ring::default_provider()
}

#[derive(Debug)]
struct PinnedHost {
    public: [u8; 32],
    until: u32,
}

impl ServerCertVerifier for PinnedHost {
    fn verify_server_cert(
        &self,
        cert: &CertificateDer<'_>,
        chain: &[CertificateDer<'_>],
        _name: &ServerName<'_>,
        _ocsp: &[u8],
        now: UnixTime,
    ) -> Result<ServerCertVerified, Error> {
        let reject = || Error::General("被控端身份与连接码不符，或配对已过期".into());
        let (rest, x) = parse_x509_certificate(cert.as_ref()).map_err(|_| reject())?;
        let when = ASN1Time::from_timestamp(now.as_secs() as i64).map_err(|_| reject())?;
        let spki = x.public_key();
        if !chain.is_empty()
            || !rest.is_empty()
            || now.as_secs() >= self.until as u64
            || !x.validity().is_valid_at(when)
            || spki.algorithm.algorithm.to_id_string() != "1.3.101.112"
            || spki.subject_public_key.unused_bits != 0
            || spki.subject_public_key.data.as_ref() != self.public
        {
            return Err(reject());
        }
        Ok(ServerCertVerified::assertion())
    }
    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        vec![SignatureScheme::ED25519]
    }
    fn verify_tls12_signature(
        &self,
        _: &[u8],
        _: &CertificateDer<'_>,
        _: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, Error> {
        Err(Error::General("需要 TLS 1.3".into()))
    }
    fn verify_tls13_signature(
        &self,
        message: &[u8],
        cert: &CertificateDer<'_>,
        sig: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, Error> {
        rustls::crypto::verify_tls13_signature(
            message,
            cert,
            sig,
            &provider().signature_verification_algorithms,
        )
    }
}

pub fn config(i: &Invitation, host: &Card) -> Result<ClientConfig> {
    let mut tls = rustls::ClientConfig::builder_with_provider(Arc::new(provider()))
        .with_protocol_versions(&[&rustls::version::TLS13])?
        .dangerous()
        .with_custom_certificate_verifier(Arc::new(PinnedHost {
            public: host.public,
            until: host.until.min(i.card.until),
        }))
        .with_client_auth_cert(
            vec![CertificateDer::from(i.der.clone())],
            PrivatePkcs8KeyDer::from(i.key.serialize_der()).into(),
        )?;
    tls.alpn_protocols = if crate::udp::tcp_only() {
        vec![ALPN.to_vec()]
    } else {
        vec![UDP_ALPN.to_vec(), ALPN.to_vec()]
    };
    tls.resumption = rustls::client::Resumption::disabled();
    tls.enable_sni = false;
    let mut config = ClientConfig::new(Arc::new(QuicClientConfig::try_from(tls)?));
    let mut transport = TransportConfig::default();
    transport
        .keep_alive_interval(Some(Duration::from_secs(6)))
        .max_idle_timeout(Some(Duration::from_secs(25).try_into()?))
        .max_concurrent_bidi_streams(0u32.into())
        .max_concurrent_uni_streams(0u32.into())
        .datagram_receive_buffer_size(Some(128 * 1024))
        .datagram_send_buffer_size(64 * 1024)
        .initial_mtu(1200)
        .mtu_discovery_config(None);
    config.transport_config(Arc::new(transport));
    Ok(config)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::pair::now;
    use std::net::Ipv6Addr;
    #[test]
    fn pin_and_expiry() {
        let i = Invitation::new(Ipv6Addr::LOCALHOST, None).unwrap();
        let mut pin = PinnedHost {
            public: i.card.public,
            until: i.card.until,
        };
        let run = |p: &PinnedHost| {
            p.verify_server_cert(
                &CertificateDer::from(i.der.as_slice()),
                &[],
                &ServerName::try_from("rdp6.invalid").unwrap(),
                &[],
                UnixTime::now(),
            )
        };
        assert!(run(&pin).is_ok());
        pin.public[0] ^= 1;
        assert!(run(&pin).is_err());
        pin.public = i.card.public;
        pin.until = now() - 1;
        assert!(run(&pin).is_err());
    }
}
