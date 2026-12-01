#include "shape.hpp"

namespace geo {

Circle::Circle(double r) : r_(r) {}

double Circle::area() const {
    return 3.14159 * r_ * r_;
}

std::string Shape::name() const {
    return "shape";
}

std::string Circle::name() const {
    return "circle";
}

double total_area(const std::vector<Shape*>& shapes) {
    double sum = 0;
    for (const Shape* s : shapes) {
        sum += s->area();
    }
    return sum;
}

}  // namespace geo
