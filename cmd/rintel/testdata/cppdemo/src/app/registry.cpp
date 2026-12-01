#include <stdexcept>
#include "registry.hpp"

namespace app {

Registry::Registry() : largest_(nullptr), count_(0) {}

void Registry::add(geo::Shape* s) {
    shapes_.push_back(s);
    this->count_++;
}

void Registry::add(geo::Shape* s, int times) {
    for (int i = 0; i < times; i++) add(s);
}

Registry* Registry::create() {
    return new Registry();
}

double Registry::report(int mode) const {
    try {
        switch (mode) {
        case 0:
            return geo::total_area(shapes_);
        case 1:
            return largest_ != nullptr ? largest_->area() : 0;
        default:
            break;
        }
        double big = 0;
        for (geo::Shape* s : shapes_) {
            if (s->area() > big && s->name() != "") big = s->area();
        }
        return big;
    } catch (const std::exception& e) {
        return -1;
    }
}

}  // namespace app
