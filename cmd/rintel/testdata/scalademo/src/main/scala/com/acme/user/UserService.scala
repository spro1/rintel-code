package com.acme.user

class UserService(repo: UserRepository) {
  def create(name: String): User = {
    val user = User(name.length, name)
    repo.save(user)
    user
  }

  def rename(id: Int, name: String): Option[User] =
    repo.find(id).map(u => u.copy(name = name))
}

object UserService {
  def inMemory(): UserService = new UserService(new MemoryUserRepository)
}
