package com.acme.user

import scala.collection.mutable

trait UserRepository {
  def find(id: Int): Option[User]
  def save(user: User): Unit
}

trait Auditing {
  def audit(message: String): Unit = println(message)
}

class MemoryUserRepository extends UserRepository with Auditing {
  private val users = mutable.Map.empty[Int, User]

  override def find(id: Int): Option[User] = users.get(id)

  override def save(user: User): Unit = {
    users(user.id) = user
    audit("saved " + user.name)
  }
}
