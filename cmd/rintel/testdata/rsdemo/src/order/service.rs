use crate::order::pricing;
use crate::order::pricing::price;
use crate::user::service::UserService;

#[derive(Debug)]
pub enum OrderError {
    EmptyName,
    TooBig(u32),
}

pub struct OrderService {
    users: UserService,
    placed: u32,
}

impl OrderService {
    pub fn new(users: UserService) -> Self {
        OrderService { users, placed: 0 }
    }

    #[get("/orders")]
    pub fn place(&mut self, name: &str, items: &[String]) -> Result<String, OrderError> {
        if name.is_empty() || items.is_empty() {
            return Err(OrderError::EmptyName);
        }
        let user = self.users.create(name);
        let mut total = 0;
        for item in items {
            if item.trim().is_empty() {
                continue;
            }
            total += price(item);
        }
        self.placed += 1;
        match total {
            0 => Ok(pricing::describe(total)),
            1..=100 => Ok(user.name),
            _ => Err(OrderError::TooBig(total)),
        }
    }

    pub fn reset(&mut self) -> Self {
        Self::new(UserService::new(Box::new(crate::user::repository::MemoryUserRepository::new())))
    }
}
