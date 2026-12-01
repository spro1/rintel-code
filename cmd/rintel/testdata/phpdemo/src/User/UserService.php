<?php

namespace App\User;

use InvalidArgumentException;

class UserService
{
    private int $nextId = 1;

    public function __construct(private UserRepository $repo)
    {
    }

    public function create(string $name): User
    {
        if ($name === '') {
            throw new InvalidArgumentException('empty name');
        }
        $user = new User($this->nextId++, normalize($name));
        return $this->repo->save($user);
    }

    public static function make(): static
    {
        return new static(new MemoryUserRepository());
    }
}

function normalize(string $name): string
{
    return trim(ucfirst($name));
}
