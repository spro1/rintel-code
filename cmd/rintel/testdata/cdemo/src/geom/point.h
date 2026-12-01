#ifndef GEOM_POINT_H
#define GEOM_POINT_H

/* A point in the plane. */
typedef struct Point {
    double x;
    double y;
} Point;

Point point_make(double x, double y);
double point_dist(const Point *a, const Point *b);

#endif
