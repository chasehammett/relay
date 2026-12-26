use std::cmp::Ordering;

#[derive(Debug, PartialEq)]
pub struct Version {
    pub major: u64,
    pub minor: u64,
    pub patch: u64,
    pub pre: Vec<String>,
}

/// Parses MAJOR.MINOR.PATCH with an optional -prerelease and +build.
pub fn parse(s: &str) -> Result<Version, String> {
    let no_build = s.split('+').next().unwrap();
    let (core, pre) = match no_build.split_once('-') {
        Some((c, p)) => (c, Some(p)),
        None => (no_build, None),
    };
    let parts: Vec<&str> = core.split('.').collect();
    if parts.len() != 3 {
        return Err(format!("invalid version: {s}"));
    }
    let n = |p: &str| p.parse::<u64>().map_err(|_| format!("invalid number in {s}"));
    let pre = match pre {
        None => vec![],
        Some(p) => {
            let ids: Vec<String> = p.split('.').map(String::from).collect();
            if ids.iter().any(|i| i.is_empty()) {
                return Err(format!("empty prerelease identifier in {s}"));
            }
            ids
        }
    };
    Ok(Version { major: n(parts[0])?, minor: n(parts[1])?, patch: n(parts[2])?, pre })
}

fn cmp_id(a: &str, b: &str) -> Ordering {
    match (a.parse::<u64>(), b.parse::<u64>()) {
        (Ok(x), Ok(y)) => x.cmp(&y),
        (Ok(_), Err(_)) => Ordering::Less,
        (Err(_), Ok(_)) => Ordering::Greater,
        _ => a.cmp(b),
    }
}

/// Compares two versions by SemVer 2.0 precedence.
pub fn compare(a: &str, b: &str) -> Result<Ordering, String> {
    let (x, y) = (parse(a)?, parse(b)?);
    let core = (x.major, x.minor, x.patch).cmp(&(y.major, y.minor, y.patch));
    if core != Ordering::Equal {
        return Ok(core);
    }
    Ok(match (x.pre.is_empty(), y.pre.is_empty()) {
        (true, true) => Ordering::Equal,
        (true, false) => Ordering::Greater,
        (false, true) => Ordering::Less,
        _ => {
            for (p, q) in x.pre.iter().zip(y.pre.iter()) {
                let o = cmp_id(p, q);
                if o != Ordering::Equal {
                    return Ok(o);
                }
            }
            x.pre.len().cmp(&y.pre.len())
        }
    })
}
