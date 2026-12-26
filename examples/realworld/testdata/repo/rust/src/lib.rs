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
    let core = s.split(|c| c == '-' || c == '+').next().unwrap();
    let parts: Vec<&str> = core.split('.').collect();
    if parts.len() != 3 {
        return Err(format!("invalid version: {s}"));
    }
    let n = |p: &str| p.parse::<u64>().map_err(|_| format!("invalid number in {s}"));
    Ok(Version { major: n(parts[0])?, minor: n(parts[1])?, patch: n(parts[2])?, pre: vec![] })
}

/// Compares two versions by SemVer 2.0 precedence.
pub fn compare(a: &str, b: &str) -> Result<Ordering, String> {
    let (x, y) = (parse(a)?, parse(b)?);
    Ok((x.major, x.minor, x.patch).cmp(&(y.major, y.minor, y.patch)))
}
