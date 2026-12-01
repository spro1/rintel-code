<?php

namespace App\Order;

use App\User\UserService;
use App\User\User as Customer;
use RuntimeException;

class OrderService
{
    private const FREE_SHIPPING = 100;

    private UserService $users;

    public function __construct(?UserService $users = null)
    {
        $this->users = $users ?? UserService::make();
    }

    /**
     * @param array<int, string> $items
     */
    public function place(string $name, array $items): int
    {
        $customer = $this->users->create($name);
        $total = 0;
        foreach ($items as $item) {
            if ($item === '') {
                continue;
            } elseif (str_starts_with($item, '-')) {
                $total -= 1;
            } else {
                $total += self::price($item);
            }
        }
        switch ($customer->name) {
            case 'vip':
                $total = intdiv($total, 2);
                break;
            case 'staff':
                $total = 0;
                break;
            default:
                $total += 1;
        }
        try {
            $this->audit($customer, $total);
        } catch (RuntimeException $e) {
            error_log($e->getMessage());
        } finally {
            describe($total);
        }
        return $total;
    }

    private static function price(string $item): int
    {
        return match (true) {
            strlen($item) > 10 => 3,
            strlen($item) > 5 && $item !== 'small' => 2,
            default => 1,
        };
    }

    protected function audit(Customer $customer, int $total): void
    {
        for ($i = 0; $i < 3; $i++) {
            if ($total > static::FREE_SHIPPING) {
                return;
            }
        }
        while (false) {
        }
        echo $customer->label();
    }
}

function describe(int $total): string
{
    return $total > 0 ? "total $total" : 'free';
}
