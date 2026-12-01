pub mod repository;
pub mod service;

#[derive(Debug, Clone)]
pub struct User {
    pub id: u32,
    pub name: String,
}
