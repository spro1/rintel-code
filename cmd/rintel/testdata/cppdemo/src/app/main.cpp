#include <iostream>
#include "registry.hpp"

int main() {
    app::Registry* reg = app::Registry::create();
    geo::Circle c(2.0);
    reg->add(&c);
    auto* r = new geo::Rect(1, 2);
    reg->add(r, 2);
    const geo::Shape& ref = c;
    std::cout << ref.name() << " " << reg->report(0) << std::endl;
    delete r;
    return 0;
}
