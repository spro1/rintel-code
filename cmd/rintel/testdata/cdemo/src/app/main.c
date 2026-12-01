#include <stdio.h>
#include "shape.h"

static double box_area(const struct Shape *s) {
    return point_dist(&s->pts[0], &s->pts[1]) * point_dist(&s->pts[1], &s->pts[2]);
}

int main(void) {
    Point pts[3];
    pts[0] = point_make(0, 0);
    pts[1] = point_make(3, 0);
    pts[2] = point_make(3, 4);
    struct Shape s = {"box", pts, 3, KIND_CLOSED, box_area};
    char buf[64];
    shape_describe(&s, buf, sizeof buf);
    printf("%s %.1f\n", buf, shape_area(&s));
    return 0;
}
