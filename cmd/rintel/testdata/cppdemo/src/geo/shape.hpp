#pragma once
#include <string>
#include <vector>

namespace geo {

// The base of every shape.
class Shape {
public:
    virtual ~Shape() {}
    virtual double area() const = 0;
    virtual std::string name() const;
};

class Circle : public Shape {
public:
    explicit Circle(double r);
    double area() const override;
    std::string name() const override;

private:
    double r_;
};

class Rect : public Shape {
public:
    Rect(double w, double h) : w_(w), h_(h) {}
    double area() const override { return w_ * h_; }

private:
    double w_;
    double h_;
};

double total_area(const std::vector<Shape*>& shapes);

}  // namespace geo
