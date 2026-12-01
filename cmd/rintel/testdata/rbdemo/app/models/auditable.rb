# Mixed into models that keep an audit trail.
module Auditable
  def audit(event)
    log << event
  end

  def log
    @log ||= []
  end
end
