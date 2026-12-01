package com.acme.user

import org.springframework.stereotype.Service

@Service
class UserService(private val repo: UserRepository) {
    fun create(name: String): User {
        val user = User(name.length, name)
        repo.save(user)
        return user
    }

    fun rename(id: Int, name: String): User? {
        val user = repo.find(id) ?: return null
        val renamed = user.copy(name = name)
        repo.save(renamed)
        return renamed
    }
}
