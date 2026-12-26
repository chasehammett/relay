use semver_lite::compare;
use std::cmp::Ordering::*;

#[test]
fn prerelease_is_lower_than_release() {
    assert_eq!(compare("1.0.0-alpha", "1.0.0"), Ok(Less));
    assert_eq!(compare("1.0.0", "1.0.0-rc.1"), Ok(Greater));
}

#[test]
fn spec_example_order() {
    let order = ["1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0"];
    for w in order.windows(2) {
        assert_eq!(compare(w[0], w[1]), Ok(Less), "{} < {}", w[0], w[1]);
    }
}
