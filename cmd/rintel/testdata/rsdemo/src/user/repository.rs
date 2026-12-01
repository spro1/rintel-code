use std::collections::HashMap;

use super::User;

pub trait UserRepository {
    fn find(&self, id: u32) -> Option<User>;
    fn save(&mut self, user: User);
}

pub struct MemoryUserRepository {
    users: HashMap<u32, User>,
}

impl MemoryUserRepository {
    pub fn new() -> Self {
        Self { users: HashMap::new() }
    }
}

impl UserRepository for MemoryUserRepository {
    fn find(&self, id: u32) -> Option<User> {
        self.users.get(&id).cloned()
    }

    fn save(&mut self, user: User) {
        self.users.insert(user.id, user);
    }
}
