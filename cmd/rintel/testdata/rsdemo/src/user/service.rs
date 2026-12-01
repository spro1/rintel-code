use super::repository::UserRepository;
use super::User;

pub struct UserService {
    repo: Box<dyn UserRepository>,
    next_id: u32,
}

impl UserService {
    pub fn new(repo: Box<dyn UserRepository>) -> Self {
        Self { repo, next_id: 1 }
    }

    pub fn create(&mut self, name: &str) -> User {
        let user = User { id: self.next_id, name: name.to_string() };
        self.next_id += 1;
        self.repo.save(user.clone());
        user
    }

    pub fn rename(&mut self, id: u32, name: &str) -> Option<User> {
        let mut user = self.repo.find(id)?;
        user.name = name.to_string();
        self.repo.save(user.clone());
        Some(user)
    }
}
