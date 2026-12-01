package com.acme.order

import com.acme.user.{User, UserService}

class OrderService(val users: UserService) {
  var placed: Int = 0

  def place(name: String, items: List[String]): String = {
    val user = users.create(name)
    var total = 0
    for (item <- items) {
      if (item.isEmpty) println("skip") else total += price(item)
    }
    placed += 1
    try {
      total match {
        case t if t > 100 => s"big order for ${user.name}"
        case 0 => describe(total)
        case _ => s"order for ${user.name}"
      }
    } catch {
      case e: IllegalStateException => "failed"
    } finally {
      println("done")
    }
  }

  private def price(item: String): Int = item.length * 10

  def label: String = "orders: " + placed
}

object OrderService {
  def apply(users: UserService): OrderService = new OrderService(users)

  def guest(): User = User.anonymous(0)

  def report(service: OrderService): String = service.label
}
