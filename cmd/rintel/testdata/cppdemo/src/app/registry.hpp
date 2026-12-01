#pragma once
#include <vector>
#include "../geo/shape.hpp"

namespace app {

class Registry {
public:
    Registry();
    void add(geo::Shape* s);
    void add(geo::Shape* s, int times);
    double report(int mode) const;
    static Registry* create();

private:
    std::vector<geo::Shape*> shapes_;
    geo::Circle* largest_;
    int count_;
};

}  // namespace app
