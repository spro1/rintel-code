package com.acme.order

import com.acme.user.UserService

class OrderService(private val users: UserService) {
    fun place(name: String, items: List<String>): String {
        val user = users.create(name)
        var total = 0
        for (item in items) {
            if (item.isBlank()) continue
            total += price(item)
        }
        return when {
            total > 100 -> "big order for ${user.name}"
            total > 0 -> "order for ${user.name}"
            else -> describe(total)
        }
    }

    private fun price(item: String): Int = item.length * 10

    companion object {
        fun create(users: UserService): OrderService = OrderService(users)
    }
}

fun describe(total: Int): String = if (total == 0) "empty" else total.label()

fun Int.label(): String = "total $this"
