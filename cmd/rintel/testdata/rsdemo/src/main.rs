mod order;
mod user;

use crate::order::service::OrderService;
use crate::user::repository::MemoryUserRepository;
use crate::user::service::UserService;

fn main() {
    let repo = MemoryUserRepository::new();
    let users = UserService::new(Box::new(repo));
    let mut orders = OrderService::new(users);
    match orders.place("ann", &["book".to_string()]) {
        Ok(text) => println!("{}", text),
        Err(e) => eprintln!("failed: {:?}", e),
    }
}
