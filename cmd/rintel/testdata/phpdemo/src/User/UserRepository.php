<?php

namespace App\User;

interface UserRepository
{
    public function save(User $user): User;

    public function find(int $id): ?User;
}

class MemoryUserRepository implements UserRepository
{
    /** @var array<int, User> */
    private array $users = [];

    public function save(User $user): User
    {
        $this->users[$user->id] = $user;
        return $user;
    }

    public function find(int $id): ?User
    {
        return $this->users[$id] ?? null;
    }
}
