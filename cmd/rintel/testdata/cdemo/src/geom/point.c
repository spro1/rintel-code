#include <math.h>
#include "point.h"

Point point_make(double x, double y) {
    Point p = {x, y};
    return p;
}

double point_dist(const Point *a, const Point *b) {
    double dx = a->x - b->x;
    double dy = a->y - b->y;
    return sqrt(dx * dx + dy * dy);
}
