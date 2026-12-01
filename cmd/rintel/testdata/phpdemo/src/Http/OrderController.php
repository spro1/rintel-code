<?php

namespace App\Http {

    use App\Order\OrderService;
    use Symfony\Component\Routing\Attribute\Route;

    #[Route('/orders')]
    class OrderController
    {
        public function __construct(private readonly OrderService $orders)
        {
        }

        #[Route('/orders', methods: ['POST'])]
        public function store(array $request): array
        {
            $id = $this->orders->place($request['name'], $request['items']);
            return ['id' => $id];
        }
    }
}
