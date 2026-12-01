package com.acme.order

enum Size:
  case Small, Large

def describe(total: Int): String =
  if total == 0 then "empty"
  else
    var n = total
    while n > 10 do
      n = n / 10
    s"total $n"
