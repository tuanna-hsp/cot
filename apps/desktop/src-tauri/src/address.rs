//! Which servers the app connects to.

use std::net::{IpAddr, Ipv4Addr};
use tauri::Url;
use url::Host;

/// Turns what the user typed into a server's origin, such as
/// `devbox` -> `http://devbox/` or `localhost:7780` -> `http://localhost:7780/`.
pub fn parse(input: &str) -> Result<Url, String> {
    let input = input.trim();
    if input.is_empty() {
        return Err("Enter the address of your Cot server.".into());
    }
    let bad = || format!("{input} is not an address. Use one like http://localhost:7780 or https://cot.your-tailnet.ts.net.");
    let typed_scheme = input.contains("://");
    let mut url = if typed_scheme { Url::parse(input) } else { Url::parse(&format!("http://{input}")) }.map_err(|_| bad())?;
    if !matches!(url.scheme(), "http" | "https") || url.host().is_none() || !url.username().is_empty() || url.password().is_some() {
        return Err(bad());
    }
    if url.scheme() == "http" && !private(&url) {
        if typed_scheme {
            return Err(format!("{} is not on this computer or in a tailnet, so it needs https://.", url.host_str().unwrap_or_default()));
        }
        url.set_scheme("https").map_err(|_| bad())?;
    }
    url.set_path("/");
    url.set_query(None);
    url.set_fragment(None);
    Ok(url)
}

/// Whether the address is on the server's host, on any port.
pub fn same_host(server: &Url, url: &Url) -> bool {
    server.scheme() == url.scheme() && server.host() == url.host()
}

/// Whether traffic to the host stays on this machine or inside a tailnet.
fn private(url: &Url) -> bool {
    match url.host() {
        Some(Host::Ipv4(ip)) => private_ip(ip.into()),
        Some(Host::Ipv6(ip)) => private_ip(ip.into()),
        // Names without a dot are this machine's or the tailnet's (MagicDNS).
        Some(Host::Domain(d)) => {
            let d = d.trim_end_matches('.');
            d == "localhost" || d.ends_with(".localhost") || d.ends_with(".ts.net") || !d.contains('.')
        }
        None => false,
    }
}

fn private_ip(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => v4.is_loopback() || u32::from(v4) & 0xffc0_0000 == u32::from(Ipv4Addr::new(100, 64, 0, 0)),
        IpAddr::V6(v6) => v6.is_loopback() || v6.segments()[..3] == [0xfd7a, 0x115c, 0xa1e0],
    }
}

#[cfg(test)]
mod tests {
    use super::{parse, same_host};

    #[test]
    fn previews_are_on_the_servers_host() {
        let server = parse("http://localhost:7780").unwrap();
        for (url, want) in [("http://localhost:7801/a", true), ("https://localhost:7801/", false), ("http://localhost.evil.example/", false), ("http://127.0.0.1:7801/", false)] {
            assert_eq!(same_host(&server, &url.parse().unwrap()), want, "{url}");
        }
    }

    #[test]
    fn addresses() {
        for (input, want) in [
            ("localhost:7780", "http://localhost:7780/"),
            (" http://127.0.0.1:7780/sessions/x?y#z ", "http://127.0.0.1:7780/"),
            ("devbox", "http://devbox/"),
            ("cot.tail1234.ts.net", "http://cot.tail1234.ts.net/"),
            ("https://cot.tail1234.ts.net", "https://cot.tail1234.ts.net/"),
            ("100.101.102.103", "http://100.101.102.103/"),
            ("http://[fd7a:115c:a1e0::1]", "http://[fd7a:115c:a1e0::1]/"),
            ("cot.example.com", "https://cot.example.com/"),
        ] {
            assert_eq!(parse(input).map(|u| u.to_string()), Ok(want.to_string()), "{input}");
        }
        for input in ["", "file:///etc/passwd", "javascript:alert(1)", "http://cot.example.com", "http://192.168.1.2:7780", "http://100.128.0.1", "http://me:pw@localhost", "a b"] {
            assert!(parse(input).is_err(), "{input}");
        }
    }
}
