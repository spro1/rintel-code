#ifndef APP_SHAPE_H
#define APP_SHAPE_H

#include "../geom/point.h"

enum Kind { KIND_OPEN, KIND_CLOSED, KIND_EMPTY };

struct Shape {
    const char *name;
    Point *pts;
    int n;
    enum Kind kind;
    double (*area)(const struct Shape *s);
};

double shape_perimeter(const struct Shape *s);
int shape_describe(const struct Shape *s, char *buf, int cap);
double shape_area(const struct Shape *s);

#endif
