use semver_lite::compare;
use std::cmp::Ordering::*;

#[test]
fn build_metadata_is_ignored() {
    assert_eq!(compare("1.0.0+build.5", "1.0.0+other"), Ok(Equal));
    assert_eq!(compare("1.0.0-rc.1+a", "1.0.0-rc.1"), Ok(Equal));
}

#[test]
fn numeric_identifiers_compare_as_numbers() {
    assert_eq!(compare("1.0.0-2", "1.0.0-10"), Ok(Less));
    assert_eq!(compare("1.0.0-alpha.9", "1.0.0-alpha.10"), Ok(Less));
}

#[test]
fn numbers_rank_below_words() {
    assert_eq!(compare("1.0.0-1", "1.0.0-a"), Ok(Less));
}

#[test]
fn invalid_versions_are_errors() {
    assert!(compare("1.0", "1.0.0").is_err());
    assert!(compare("1.0.0-", "1.0.0").is_err());
    assert!(compare("1.0.0-alpha..1", "1.0.0").is_err());
}
