require_relative "../models/user"
require_relative "../../lib/billing/tax"

class OrderService
  attr_reader :users

  def initialize(users)
    @users = users
    @count = 0
    @guest = User.new("guest", "guest@example.com")
  end

  def place(name, items)
    user = User.build(name)
    total = 0
    items.each do |item|
      next if item[:qty].zero?
      if item[:price] > 100 && item[:gift]
        total += discount item[:price]
      elsif item[:price] > 50
        total += item[:price]
      else
        total += item[:price] * 2
      end
    end
    case user.display_name
    when "Admin" then total = 0
    when "Guest", "Anon" then total += 5
    else total
    end
    begin
      user.save
      user.audit :placed
    rescue ArgumentError => e
      warn e.message
    ensure
      @count += 1
    end
    @guest.audit :visited
    Billing::Tax.apply(total)
  end

  private

  def discount(price)
    unless price.zero?
      price * 0.9
    end
  end

  def drain(queue)
    while queue.any?
      queue.pop
    end
    until queue.empty?
      break
    end
    self.discount(1)
  end
end

def format_total(total)
  Billing::Tax.round_cents(total)
end
