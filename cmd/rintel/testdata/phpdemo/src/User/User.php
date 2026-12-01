<?php

declare(strict_types=1);

namespace App\User;

final class User
{
    public function __construct(
        public readonly int $id,
        public string $name,
    ) {
    }

    public function label(): string
    {
        return sprintf('#%d %s', $this->id, $this->name);
    }
}
