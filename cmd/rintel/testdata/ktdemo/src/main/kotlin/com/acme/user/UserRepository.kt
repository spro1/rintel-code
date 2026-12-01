package com.acme.user

interface UserRepository {
    fun find(id: Int): User?
    fun save(user: User)
}

class MemoryUserRepository : UserRepository {
    private val users = mutableMapOf<Int, User>()

    override fun find(id: Int): User? = users[id]

    override fun save(user: User) {
        users[user.id] = user
    }
}
