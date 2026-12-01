#include <stdio.h>
#include "shape.h"

static int clamp(int v, int lo, int hi) {
    return v < lo ? lo : v > hi ? hi : v;
}

double shape_perimeter(const struct Shape *s) {
    double total = 0;
    for (int i = 1; i < s->n; i++) {
        total += point_dist(&s->pts[i - 1], &s->pts[i]);
    }
    return total;
}

/* Writes a description of s into buf; returns the length or -1. */
int shape_describe(const struct Shape *s, char *buf, int cap) {
    int len = 0;
    if (s == NULL || cap <= 0)
        goto fail;
    switch (s->kind) {
    case KIND_OPEN:
        len = snprintf(buf, cap, "open %s", s->name);
        break;
    case KIND_CLOSED:
        len = snprintf(buf, cap, "closed %s %.1f", s->name, shape_perimeter(s));
        break;
    default:
        len = 0;
    }
    while (len > 0 && buf[len - 1] == ' ')
        len--;
    return clamp(len, 0, cap - 1);
fail:
    return -1;
}

double shape_area(const struct Shape *s) {
    /* a call through a function-pointer field: no static target */
    return s->area ? s->area(s) : 0;
}
