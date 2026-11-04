//! Match units, fractions, and the i64 nanosecond limit of Go time.ParseDuration's nonnegative configuration subset.
use super::ConfigError;
use std::time::Duration;

/// Go Duration is signed 64-bit nanoseconds; configuration subsequently rejects zero and negative values.
const MAX_NANOS: u64 = i64::MAX as u64;

pub fn parse_go_duration(input: &str) -> Result<Duration, ConfigError> {
    let invalid = || ConfigError("invalid Go duration".into());
    let mut rest = input.strip_prefix('+').unwrap_or(input);
    if rest == "0" {
        return Ok(Duration::ZERO);
    }
    if rest.is_empty() {
        return Err(invalid());
    }
    let mut total = 0_u64;
    while !rest.is_empty() {
        let end = rest
            .find(|c: char| !c.is_ascii_digit() && c != '.')
            .ok_or_else(invalid)?;
        let number = &rest[..end];
        rest = &rest[end..];
        let unit_end = rest
            .find(|c: char| c.is_ascii_digit() || c == '.')
            .unwrap_or(rest.len());
        let unit = unit_nanos(&rest[..unit_end]).ok_or_else(invalid)?;
        rest = &rest[unit_end..];
        let component = component_nanos(number, unit).ok_or_else(invalid)?;
        total = total
            .checked_add(component)
            .filter(|n| *n <= MAX_NANOS)
            .ok_or_else(invalid)?;
    }
    Ok(Duration::from_nanos(total))
}

fn component_nanos(number: &str, unit: u64) -> Option<u64> {
    let (whole, fractional) = number.split_once('.').unwrap_or((number, ""));
    if whole.is_empty() && fractional.is_empty() {
        return None;
    }
    if !whole
        .bytes()
        .chain(fractional.bytes())
        .all(|b| b.is_ascii_digit())
    {
        return None;
    }
    let integer = if whole.is_empty() {
        0
    } else {
        whole.parse::<u64>().ok()?
    };
    let integer = integer
        .checked_mul(unit)?
        .checked_add(fraction_nanos(fractional, unit))?;
    (integer <= MAX_NANOS).then_some(integer)
}

fn fraction_nanos(digits: &str, unit: u64) -> u64 {
    // Go leadingFraction stops increasing scale at the signed boundary so long fractions cannot change the parsed significant prefix.
    let (mut value, mut scale) = (0_u64, 1_f64);
    for digit in digits.bytes() {
        if value > MAX_NANOS / 10 {
            break;
        }
        let Some(next) = value
            .checked_mul(10)
            .and_then(|v| v.checked_add(u64::from(digit - b'0')))
        else {
            break;
        };
        if next > (1_u64 << 63) {
            break;
        }
        value = next;
        scale *= 10.0;
    }
    ((value as f64) * (unit as f64 / scale)) as u64
}

fn unit_nanos(unit: &str) -> Option<u64> {
    // Units come from Go time unitMap; do not accept humantime's day/year extensions or whitespace.
    match unit {
        "ns" => Some(1),
        "us" | "µs" | "μs" => Some(1_000),
        "ms" => Some(1_000_000),
        "s" => Some(1_000_000_000),
        "m" => Some(60_000_000_000),
        "h" => Some(3_600_000_000_000),
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn go_duration_acceptance_and_overflow_boundaries() {
        for (value, nanos) in [
            (".5s", 500_000_000),
            ("+1s", 1_000_000_000),
            ("1μs", 1_000),
            ("1µs", 1_000),
            ("1h2m3.5s", 3_723_500_000_000),
            ("1.s", 1_000_000_000),
            ("0.0000000009s", 0),
            ("0.s", 0),
            ("9223372036854775807ns", MAX_NANOS),
        ] {
            assert_eq!(
                parse_go_duration(value).unwrap().as_nanos(),
                u128::from(nanos),
                "{value}"
            );
        }
        for value in [
            "1day",
            "1year",
            "1 s",
            "1s ",
            "-1s",
            "1",
            "1..2s",
            "1e3s",
            "9223372036854775808ns",
        ] {
            assert!(parse_go_duration(value).is_err(), "{value}");
        }
    }
}
