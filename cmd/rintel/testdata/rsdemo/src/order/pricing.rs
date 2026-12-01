pub fn price(item: &str) -> u32 {
    item.len() as u32 * 10
}

pub fn describe(total: u32) -> String {
    if total == 0 { "empty".to_string() } else { format!("total {}", total) }
}
