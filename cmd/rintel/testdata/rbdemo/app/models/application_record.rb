# Base class of every model.
class ApplicationRecord
  attr_reader :id

  def save
    @id ||= 1
    true
  end
end
