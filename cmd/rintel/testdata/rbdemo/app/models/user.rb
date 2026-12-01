class User < ApplicationRecord
  include Auditable

  attr_accessor :name, :email

  def initialize(name, email)
    @name = name
    @email = email
  end

  def self.build(name)
    User.new(name, "#{name}@example.com")
  end

  def display_name
    name.capitalize
  end
end
