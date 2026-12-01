module Billing
  # Tax rules, as module functions.
  module Tax
    RATE = 0.1

    def self.apply(amount)
      amount + amount * RATE
    end

    module_function

    def round_cents(amount)
      (amount * 100).round / 100.0
    end
  end
end
