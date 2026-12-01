package com.acme.user

case class User(id: Int, name: String)

object User {
  def anonymous(id: Int): User = User(id, "anonymous")
}
